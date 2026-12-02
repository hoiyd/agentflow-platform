package runtimehost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

type SampleRun struct {
	ConversationID string
	RunID          string
	CommandError   error
}

func (h *Host) SubmitSample(ctx context.Context, title, message, mode string) (SampleRun, error) {
	conversation, err := h.Storage.CreateConversationInWorkspace(h.Workspace, title)
	if err != nil {
		return SampleRun{}, err
	}
	sample := SampleRun{ConversationID: conversation.ID}
	sample.CommandError = h.Request(ctx, http.MethodPost, "/api/chat", domain.ChatRequest{
		AgentID: h.AgentID, ConversationID: conversation.ID, Message: message, Mode: mode,
	}, nil)
	// The observer can fail after the isolated command has durably accepted its Run.
	runs, err := h.Storage.ListRunsByWorkspace(h.Workspace)
	if err != nil {
		return sample, err
	}
	for _, run := range runs {
		if run.ConversationID == conversation.ID {
			sample.RunID = run.ID
			break
		}
	}
	return sample, nil
}

func (h *Host) CancelAndWait(ctx context.Context, id string) (domain.Run, error) {
	if err := h.Request(ctx, http.MethodPost, "/api/runs/"+id+"/cancel", nil, nil); err != nil {
		return domain.Run{}, err
	}
	return h.Wait(ctx, id)
}

func (h *Host) Wait(ctx context.Context, id string) (domain.Run, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		run, found, err := h.Storage.GetRun(id)
		if err != nil {
			return run, err
		}
		if !found {
			return run, fmt.Errorf("evaluation Run not found")
		}
		switch run.Status {
		case domain.RunCompleted, domain.RunFailed, domain.RunFailedRecoverable, domain.RunCanceled, domain.RunWaitingForUser:
			// Uncertain usage intentionally stays reserved; callers stop suite admission.
			return run, nil
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (h *Host) Request(ctx context.Context, method, path string, input, output any) error {
	b, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, h.api.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("X-Workspace-ID", h.Workspace)
	req.Header.Set("Content-Type", "application/json")
	response, err := h.api.Client().Do(req)
	if err != nil {
		return fmt.Errorf("evaluation HTTP command interrupted")
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		return fmt.Errorf("evaluation HTTP %s %s status=%d", method, path, response.StatusCode)
	}
	if output != nil {
		return json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(output)
	}
	_, err = io.Copy(io.Discard, response.Body)
	return err
}
