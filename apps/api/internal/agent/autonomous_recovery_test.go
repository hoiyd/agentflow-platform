package agent

import (
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/testsupport/fixturestore"
	"context"
	"strings"
	"testing"
	"time"
)

func TestResumeRecoverableAutonomousContinuesFromSavedSteps(t *testing.T) {
	fixtureStore := fixturestore.New()

	conversation, err := fixtureStore.CreateConversation("Recovery resume test")
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	runtime := newRuntimeForTest(RuntimeOptions{Store: fixtureStore, RouterMode: RouterModeQuery, Autonomous: AutonomousLimits{
		MaxIterations: 2, MaxRuntime: time.Minute, MaxOutputChars: 60000, MaxToolCalls: 20,
	}}, newHTTPFixtureClientForTest())
	prepared, err := runtime.PrepareAutonomousRunWithContract(context.Background(), "", conversation.ID, nil)
	if err != nil {
		t.Fatalf("prepare autonomous run: %v", err)
	}
	if _, err := fixtureStore.CreateCollaborationStep(domain.CollaborationStep{
		RunID:          prepared.Run.ID,
		ConversationID: conversation.ID,
		Role:           "observe",
		AgentID:        prepared.WorkerAgent.ID,
		Status:         domain.CollaborationStepCompleted,
		Iteration:      1,
		Input:          "User task: Write a concise update.\n\nCurrent state: none",
		Output:         "Observed project context.",
	}); err != nil {
		t.Fatalf("create observe step: %v", err)
	}
	if _, err := fixtureStore.UpdateRunStatus(prepared.Run.ID, domain.RunFailedRecoverable, "heartbeat expired"); err != nil {
		t.Fatalf("mark recoverable: %v", err)
	}

	events, errs := runtime.ResumeRecoverableAutonomous(context.Background(), prepared.Run.ID, "Continue after restart")
	for range events {
	}
	if err := <-errs; err != nil {
		t.Fatalf("resume recoverable autonomous: %v", err)
	}
	updated, ok, err := fixtureStore.GetRun(prepared.Run.ID)
	if err != nil || !ok {
		t.Fatalf("get run after resume: %v", err)
	}
	if updated.Status == domain.RunFailedRecoverable {
		t.Fatalf("expected run to leave failed_recoverable")
	}
	steps, err := fixtureStore.ListCollaborationSteps(prepared.Run.ID)
	if err != nil {
		t.Fatalf("list steps: %v", err)
	}
	foundRecoveryStep := false
	for _, step := range steps {
		if step.Role == "recovery" && step.Output == "Continue after restart" {
			foundRecoveryStep = true
		}
	}
	if !foundRecoveryStep {
		t.Fatal("expected recovery collaboration step")
	}
}

func TestRecoverableStateIgnoresRecoveryStepForNextIteration(t *testing.T) {
	now := time.Now().UTC()
	state := rebuildRecoverableAutonomousState([]domain.CollaborationStep{
		{
			Role:      "observe",
			Status:    domain.CollaborationStepCompleted,
			Iteration: 1,
			Output:    "Observed context.",
			CreatedAt: now,
		},
	}, domain.CollaborationStep{
		Role:      "recovery",
		Status:    domain.CollaborationStepCompleted,
		Iteration: 2,
		Output:    "Resume after crash.",
		CreatedAt: now.Add(time.Second),
	})

	if state.NextIter != 2 {
		t.Fatalf("expected next iteration 2, got %d", state.NextIter)
	}
	if !strings.Contains(state.State, "Observed context.") {
		t.Fatalf("expected recovered state to include completed step output, got %q", state.State)
	}
}

func TestAutonomousResumePreservesDistinctHistoryRules(t *testing.T) {
	steps := []domain.CollaborationStep{
		{Role: "act", Status: domain.CollaborationStepCompleted, Iteration: 1, Output: "saved action"},
		{Role: "review", Status: domain.CollaborationStepFailed, Iteration: 2, Output: "partial review"},
		{Role: "recovery", Status: domain.CollaborationStepCompleted, Iteration: 5, Output: "old note"},
	}
	human := rebuildAutonomousState(steps, domain.CollaborationStep{Role: "human_input", Iteration: 2, Output: " answer "})
	if human.NextIter != 6 || human.LastAct != "saved action" || human.LastReview != "partial review" ||
		human.OutputChars != len(" answer saved actionpartial reviewold note") || human.State != "Human input received:\nanswer\n\nreview output:\npartial review" {
		t.Fatalf("clarification continuation changed: %+v", human)
	}
	crash := rebuildRecoverableAutonomousState(steps, domain.CollaborationStep{Role: "recovery", Iteration: 6, Output: " note "})
	if crash.NextIter != 2 || crash.LastAct != "saved action" || crash.LastReview != "" ||
		crash.OutputChars != len(" note saved action") || crash.State != "Recoverable run resumed from saved steps.\n\nRecovery note:\nnote\n\nPrevious act output:\nsaved action" {
		t.Fatalf("crash continuation changed: %+v", crash)
	}
}
