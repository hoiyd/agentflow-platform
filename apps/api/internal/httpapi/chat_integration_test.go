package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

type disconnectRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
	once    sync.Once
}

func (r *disconnectRecorder) Flush() { r.once.Do(func() { close(r.flushed) }) }

func TestChatRoutesRejectRetiredModeBeforeWriting(t *testing.T) {
	dependencies := completeHandlerDependencies(t)
	fullStore := fullStoreForTest(t, dependencies)
	handler, err := NewHandler(dependencies)
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	routes := handler.Routes()

	direct := performJSONRequest(t, routes, http.MethodPost, "/api/chat", `{"message":"Summarize the run status.","mode":"single"}`)
	if direct.Code != http.StatusOK || !strings.Contains(direct.Body.String(), "event: done") || !strings.Contains(direct.Body.String(), "event: model.delta") {
		t.Fatalf("unexpected direct chat response: status=%d body=%s", direct.Code, direct.Body.String())
	}
	runs, err := fullStore.ListRunsByWorkspace(domain.DefaultWorkspaceID)
	if err != nil || len(runs) != 1 || runs[0].Status != domain.RunCompleted {
		t.Fatalf("direct run lifecycle: runs=%#v err=%v", runs, err)
	}

	multi := performJSONRequest(t, routes, http.MethodPost, "/api/chat", `{"message":"Create a reviewed diagnostic plan.","mode":"multi_agent"}`)
	if multi.Code != http.StatusBadRequest || !strings.Contains(multi.Body.String(), "multi_agent") {
		t.Fatalf("retired chat: %d %s", multi.Code, multi.Body.String())
	}
	conversations, err := fullStore.ListConversationsByWorkspace(domain.DefaultWorkspaceID)
	if err != nil || len(conversations) != 1 {
		t.Fatalf("retired request created a conversation: %v %v", conversations, err)
	}
	snapshot := testRuntimeSnapshot()
	snapshot.Mode = "multi_agent"
	old, err := fullStore.CreateRunWithContract(runs[0].AgentID, runs[0].ConversationID, snapshot, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []domain.RunStatus{domain.RunWaitingForUser, domain.RunFailedRecoverable} {
		if _, err := fullStore.UpdateRunStatus(old.ID, status, ""); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/continue", "/resume"} {
			response := performJSONRequest(t, routes, http.MethodPost, "/api/runs/"+old.ID+path, "{}")
			if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "retired") {
				t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
			}
		}
		current, ok, err := fullStore.GetRun(old.ID)
		if err != nil || !ok || current.Status != status {
			t.Fatalf("retired run changed: %s %v", current.Status, err)
		}
	}
}

func TestChatRouteExecutesBoundedAutonomousLifecycle(t *testing.T) {
	dependencies := completeHandlerDependencies(t)
	fullStore := fullStoreForTest(t, dependencies)
	handler, err := NewHandler(dependencies)
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}

	response := performJSONRequest(t, handler.Routes(), http.MethodPost, "/api/chat", `{"message":"Produce a concise bounded result.","mode":"autonomous"}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "event: run.progress") || !strings.Contains(response.Body.String(), `"mode":"autonomous"`) || !strings.Contains(response.Body.String(), "event: done") {
		t.Fatalf("unexpected autonomous response: status=%d body=%s", response.Code, response.Body.String())
	}
	runs, err := fullStore.ListRunsByWorkspace(domain.DefaultWorkspaceID)
	if err != nil || len(runs) != 1 || runs[0].Status != domain.RunCompleted {
		t.Fatalf("autonomous run lifecycle: runs=%#v err=%v", runs, err)
	}
}

func TestChatRunCompletesAfterRequestDisconnect(t *testing.T) {
	dependencies := completeHandlerDependencies(t)
	fullStore := fullStoreForTest(t, dependencies)
	handler, err := NewHandler(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/chat", bytes.NewBufferString(`{"message":"Finish after disconnect.","mode":"single"}`))
	request.Header.Set("Content-Type", "application/json")
	ctx, cancel := context.WithCancel(request.Context())
	request = request.WithContext(ctx)
	recorder := &disconnectRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		handler.Routes().ServeHTTP(recorder, request)
		close(done)
	}()

	select {
	case <-recorder.flushed:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("chat stream did not start")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("detached run did not finish")
	}

	runs, err := fullStore.ListRunsByWorkspace(domain.DefaultWorkspaceID)
	if err != nil || len(runs) != 1 || runs[0].Status != domain.RunCompleted {
		t.Fatalf("run continuity failed: runs=%#v err=%v", runs, err)
	}
	messages, err := fullStore.ListMessages(runs[0].ConversationID)
	if err != nil || len(messages) != 2 || messages[1].Role != "assistant" || messages[1].Content == "" {
		t.Fatalf("assistant response was not persisted: messages=%#v err=%v", messages, err)
	}
}

func performJSONRequest(t *testing.T, handler http.Handler, method string, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recorder, request)
	return recorder
}

func findRunWithStatus(runs []domain.Run, status domain.RunStatus) domain.Run {
	for _, run := range runs {
		if run.Status == status {
			return run
		}
	}
	return domain.Run{}
}
