package projection

import (
	"testing"

	"agentflow-platform/apps/api/internal/domain"
)

func TestRetiredModeDoesNotOfferExecution(t *testing.T) {
	for _, status := range []domain.RunStatus{domain.RunWaitingForUser, domain.RunFailedRecoverable} {
		replay := domain.RunReplay{Run: domain.Run{Mode: domain.RetiredMultiAgentMode, Status: status}}
		if summary := BuildRecoverySummary(replay); summary != nil {
			t.Fatalf("retired run offers recovery: %+v", summary)
		}
		replay.ToolEffects = []domain.ToolEffectSummary{{Status: domain.ToolEffectNeedsReconciliation}}
		summary := BuildRecoverySummary(replay)
		if summary == nil || len(summary.Actions) != 1 || summary.Actions[0].Kind != "reconcile_tool_effect" {
			t.Fatalf("retired run lost reconciliation: %+v", summary)
		}
	}
}

func TestBuildRecoverySummaryKeepsNormalRunsQuiet(t *testing.T) {
	for _, status := range []domain.RunStatus{domain.RunQueued, domain.RunRunning, domain.RunCompleted} {
		replay := domain.RunReplay{Run: domain.Run{ID: "run-1", Status: status}}
		if status == domain.RunCompleted {
			replay.TaskStateRevisions = []domain.TaskStateRevision{{Version: 1, State: domain.TaskState{Blockers: []domain.TaskBlocker{{ID: "later-blocker", Description: "belongs to later work", Status: domain.TaskBlockerOpen}}}}}
		}
		if summary := BuildRecoverySummary(replay); summary != nil {
			t.Fatalf("status %s produced recovery summary: %#v", status, summary)
		}
	}
}

func TestBuildRecoverySummaryBlocksResumeForUncertainToolEffect(t *testing.T) {
	replay := domain.RunReplay{
		Run:         domain.Run{ID: "run-1", ConversationID: "conversation-1", Status: domain.RunFailedRecoverable, Error: "worker interrupted"},
		ToolEffects: []domain.ToolEffectSummary{{IdempotencyKey: "effect-1", ToolName: "external_writer", Status: domain.ToolEffectNeedsReconciliation}},
		TaskStateRevisions: []domain.TaskStateRevision{{Version: 2, State: domain.TaskState{
			ArtifactRefs: []string{"artifact://report"},
			Tasks:        []domain.TaskItem{{ID: "task-1", ArtifactRefs: []string{"artifact://report", "artifact://log"}}},
		}}},
	}
	summary := BuildRecoverySummary(replay)
	if summary == nil || summary.Reason != domain.RecoveryToolEffectUncertain {
		t.Fatalf("unexpected summary: %#v", summary)
	}
	if len(summary.Evidence) != 2 || summary.Evidence[1].Kind != "tool_effect" {
		t.Fatalf("unexpected evidence: %#v", summary.Evidence)
	}
	if len(summary.ArtifactRefs) != 2 {
		t.Fatalf("artifact refs should be deduplicated: %#v", summary.ArtifactRefs)
	}
	assertRecoveryAction(t, summary.Actions, "reconcile_tool_effect", true, "")
	assertRecoveryAction(t, summary.Actions, "resume_run", false, "Resolve uncertain tool effects before resuming")
}

func TestBuildRecoverySummaryExplainsCommittedEffectInUnfinishedStage(t *testing.T) {
	for _, status := range []domain.StageCheckpointStatus{domain.CheckpointExecuting, domain.CheckpointNeedsReconciliation, domain.CheckpointCommitted} {
		t.Run(string(status), func(t *testing.T) {
			replay := domain.RunReplay{
				Run:              domain.Run{ID: "run-1", Status: domain.RunFailedRecoverable},
				StageCheckpoints: []domain.StageCheckpoint{{StageID: "stage-1", Status: status}},
				ToolEffects:      []domain.ToolEffectSummary{{StageID: "stage-1", IdempotencyKey: "write-1", ToolName: "writer", Status: domain.ToolEffectCommitted}},
			}
			summary := BuildRecoverySummary(replay)
			if status == domain.CheckpointCommitted {
				assertRecoveryAction(t, summary.Actions, "resume_run", true, "")
				return
			}
			if summary.Title != "Unfinished stage has a committed effect" || summary.Reason != domain.RecoveryRunRecoverable {
				t.Fatalf("committed effect mislabeled: %#v", summary)
			}
			assertRecoveryAction(t, summary.Actions, "resume_run", false, "Review the unfinished stage and its committed external effects before resuming")
			if hasRecoveryAction(summary.Actions, "reconcile_tool_effect") {
				t.Fatal("a confirmed write must not offer uncertain-effect reconciliation")
			}
			if len(summary.Evidence) != 1 || summary.Evidence[0].Status != string(domain.ToolEffectCommitted) {
				t.Fatalf("missing committed effect evidence: %#v", summary.Evidence)
			}
			// A durable terminal event may precede the checkpoint's commit write.
			replay.RunEvents = []domain.RunEvent{{StageID: "stage-1", Sequence: 1, Type: domain.EventStageCompleted}}
			if status == domain.CheckpointExecuting {
				assertRecoveryAction(t, BuildRecoverySummary(replay).Actions, "resume_run", true, "")
			}
		})
	}
}

func TestBuildRecoverySummaryExplainsVerificationTaskAndTerminalStates(t *testing.T) {
	tests := []struct {
		name   string
		replay domain.RunReplay
		reason domain.RecoveryReason
	}{
		{name: "verification without evidence", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunWaitingForUser, VerificationStatus: domain.VerificationBlocked}}, reason: domain.RecoveryVerificationBlocked},
		{name: "open task blocker", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunWaitingForUser}, TaskStateRevisions: []domain.TaskStateRevision{{Version: 1, State: domain.TaskState{Blockers: []domain.TaskBlocker{{ID: "blocker-1", Description: "Missing approval", Status: domain.TaskBlockerOpen}}}}}}, reason: domain.RecoveryTaskBlocked},
		{name: "waiting", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunWaitingForUser}}, reason: domain.RecoveryInputRequired},
		{name: "budget exhausted", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunFailed}, RunEvents: []domain.RunEvent{{ID: "budget-1", Type: domain.EventBudgetExceeded, Sequence: 4, Payload: map[string]any{"resource": "total_tokens", "limit": 100, "used": 90, "requested": 20}}}}, reason: domain.RecoveryBudgetExhausted},
		{name: "failed", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunFailed}}, reason: domain.RecoveryRunFailed},
		{name: "canceled", replay: domain.RunReplay{Run: domain.Run{Status: domain.RunCanceled}}, reason: domain.RecoveryRunCanceled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			summary := BuildRecoverySummary(test.replay)
			if summary == nil || summary.Reason != test.reason {
				t.Fatalf("unexpected summary: %#v", summary)
			}
			if test.reason == domain.RecoveryRunFailed || test.reason == domain.RecoveryRunCanceled {
				if hasRecoveryAction(summary.Actions, "resume_run") {
					t.Fatalf("terminal run exposed resume: %#v", summary.Actions)
				}
			}
		})
	}

	verification := BuildRecoverySummary(tests[0].replay)
	assertRecoveryAction(t, verification.Actions, "review_verification", false, "No verification evidence was recorded")
	blocked := BuildRecoverySummary(tests[1].replay)
	assertRecoveryAction(t, blocked.Actions, "review_task_state", true, "")
	budget := BuildRecoverySummary(tests[3].replay)
	if len(budget.Evidence) != 1 || budget.Evidence[0].Kind != "budget" || budget.Evidence[0].ID != "budget-1" {
		t.Fatalf("unexpected budget evidence: %#v", budget.Evidence)
	}
}

func assertRecoveryAction(t *testing.T, actions []domain.RecoveryAction, kind string, enabled bool, reason string) {
	t.Helper()
	for _, action := range actions {
		if action.Kind == kind {
			if action.Enabled != enabled || action.UnavailableReason != reason {
				t.Fatalf("action %s: %#v", kind, action)
			}
			return
		}
	}
	t.Fatalf("missing action %s in %#v", kind, actions)
}

func hasRecoveryAction(actions []domain.RecoveryAction, kind string) bool {
	for _, action := range actions {
		if action.Kind == kind {
			return true
		}
	}
	return false
}
