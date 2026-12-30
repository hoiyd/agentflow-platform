package httpapi

import (
	"context"
	"errors"
	"testing"

	"agentflow-platform/apps/api/app/runcommands"
	"agentflow-platform/apps/api/internal/agent"
	"agentflow-platform/apps/api/internal/concurrency"
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/testsupport/fixturestore"
	"agentflow-platform/apps/api/internal/verification"
)

func TestRunCommandHistory(t *testing.T) {
	backend, workspace, storage := newBoundaryHTTPStore(t)
	commands := runcommands.Commands{
		Store: backend, Capacity: concurrency.NewRunController(concurrency.RunOptions{MaxConcurrent: 1}),
		Runtime: newRuntimeForTest(agent.RuntimeOptions{
			Store: storage, Autonomous: agent.AutonomousLimits{MaxIterations: 1},
		}, newHTTPFixtureClientForTest()),
	}
	scope := runcommands.Scope{Workspace: domain.NewWorkspaceScope(""), Owner: "super"}
	conv, err := storage.CreateConversation("history")
	if err != nil {
		t.Fatal(err)
	}
	workspace.listMessagesErr = errors.New("history unavailable")
	req := domain.ChatRequest{ConversationID: conv.ID, Message: "single task"}
	var done domain.ChatChunk
	observer := runcommands.Observer{Done: func(chunk domain.ChatChunk) { done = chunk }}
	if err := commands.Start(t.Context(), scope, req, nil, nil, observer); !errors.Is(err, workspace.listMessagesErr) {
		t.Fatalf("Single lost history error: %v", err)
	}
	req.Mode, req.Message = "autonomous", "loop task"
	if err := commands.Start(t.Context(), scope, req, nil, nil, observer); err != nil || done.Status != "completed" {
		t.Fatalf("Loop depended on Single history: status=%s err=%v", done.Status, err)
	}
	commands.Store = storage
	scope.Workspace = domain.NewWorkspaceScope("42")
	var refusal *runcommands.Error
	if err := commands.Start(t.Context(), scope, req, nil, nil, observer); !errors.As(err, &refusal) || refusal.Reason != runcommands.Missing {
		t.Fatalf("foreign conversation was not hidden: %v", err)
	}
	messages, err := storage.ListMessages(conv.ID)
	if err != nil || len(messages) != 3 || messages[0].Content != "single task" || messages[1].Content != req.Message || messages[2].Role != "assistant" {
		t.Fatalf("unexpected persisted messages: %+v err=%v", messages, err)
	}
}

func TestRunCommandMemorySync(t *testing.T) {
	for _, tc := range []struct {
		name, mode, constraint string
		reject                 domain.VerificationFailureAction
		want                   domain.RunStatus
		wantSync               bool
	}{
		{name: "single waits", mode: "single", reject: domain.VerificationWaitForUser, want: domain.RunWaitingForUser},
		{name: "loop fails", mode: "autonomous", reject: domain.VerificationFailRun, want: domain.RunFailed},
		{name: "loop stopped", mode: "autonomous", want: domain.RunCanceled},
		{name: "plan only", mode: "single", constraint: domain.ExecutionPlanOnly, want: domain.RunCompleted},
		{name: "loop completed", mode: "autonomous", want: domain.RunCompleted, wantSync: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := fixturestore.New()
			runtime := newRuntimeForTest(agent.RuntimeOptions{
				Store: storage, Autonomous: agent.AutonomousLimits{MaxIterations: 1},
			}, newHTTPFixtureClientForTest())
			memory := &recordingMemoryOperations{}
			commands := runcommands.Commands{
				Store: storage, Runtime: runtime, Memory: memory,
				Capacity:     concurrency.NewRunController(concurrency.RunOptions{MaxConcurrent: 1}),
				Verification: verification.NewEngine(storage, verification.NewRegistry(verification.Options{})),
			}
			req := domain.ChatRequest{Mode: tc.mode, ExecutionConstraint: tc.constraint, Message: "Remember that the release report is due on Monday."}
			if tc.reject != "" {
				req.CompletionContract = &domain.CompletionContract{
					Policy: domain.VerificationPolicy{Mode: domain.VerificationAllMustPass, MaxAttempts: 1, OnExhausted: tc.reject},
					Verifiers: []domain.VerifierSpec{{ID: "report", Type: domain.VerifierTextConstraints, Required: true,
						Config: map[string]any{"required_phrases": []string{"missing-report-marker"}}}},
				}
			}
			var done domain.ChatChunk
			observer := runcommands.Observer{Done: func(chunk domain.ChatChunk) { done = chunk }}
			if tc.want == domain.RunCanceled {
				observer.Run = func(run domain.Run) {
					if _, err := runtime.CancelRun(run.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			scope := runcommands.Scope{Workspace: domain.NewWorkspaceScope(""), Owner: "super"}
			if err := commands.Start(t.Context(), scope, req, nil, nil, observer); err != nil {
				t.Fatal(err)
			}
			run, found, err := storage.GetRun(done.RunID)
			if err != nil || !found || run.Status != tc.want || done.Status != string(tc.want) {
				t.Fatalf("run=%s done=%s want=%s err=%v", run.Status, done.Status, tc.want, err)
			}
			if !tc.wantSync {
				if len(memory.jobs) != 0 {
					t.Errorf("unexpected memory sync for %s", done.Status)
				}
				return
			}
			messages, err := storage.ListMessages(run.ConversationID)
			if err != nil || len(messages) == 0 || len(memory.jobs) != 1 {
				t.Fatalf("messages=%d jobs=%d err=%v", len(messages), len(memory.jobs), err)
			}
			job := memory.jobs[0]
			if job.RunID != run.ID || job.Message.ID != messages[0].ID || job.Message.Content != req.Message {
				t.Fatalf("wrong memory source: %+v", job)
			}
		})
	}
}

// Exercise the non-HTTP entry with the real Runtime/Store: observer disconnect
// must not drop request metadata, completion, memory sync or writer release.
func TestRunCommandDetachesOnlyAfterAdmission(t *testing.T) {
	storage := fixturestore.New()
	controller := concurrency.NewRunController(concurrency.RunOptions{MaxConcurrent: 1})
	runtime := newRuntimeForTest(agent.RuntimeOptions{Store: storage}, newHTTPFixtureClientForTest())
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "request-metadata"))
	defer cancel()
	probe := preparationContextProbe{AgentRuntimeOperations: runtime, check: func(ctx context.Context) {
		if ctx.Err() != nil || ctx.Value(key{}) != "request-metadata" {
			t.Fatalf("admitted context lost lifetime/metadata: %v", ctx.Err())
		}
	}}
	done, released := false, false
	memory := &recordingMemoryOperations{onSync: func() {
		if !done {
			t.Fatal("memory sync preceded terminal output")
		}
	}}
	commands := runcommands.Commands{Store: storage, Runtime: probe, Capacity: controller, Memory: memory,
		AfterRelease: func(ctx context.Context, scope runcommands.Scope, conversation string) {
			if !done || ctx.Err() != nil || scope.Owner != "super" {
				t.Fatal("invalid release boundary")
			}
			reservation, err := controller.Reserve()
			if err != nil {
				t.Fatalf("capacity leaked: %v", err)
			}
			nextRelease, err := reservation.Start(ctx, conversation)
			if err != nil {
				t.Fatalf("writer leaked: %v", err)
			}
			nextRelease()
			released = true
		},
	}
	err := commands.Start(ctx, runcommands.Scope{Workspace: domain.NewWorkspaceScope(""), Owner: "super"}, domain.ChatRequest{Message: "Summarize the execution status."}, nil, nil, runcommands.Observer{
		Conversation: func(string) { cancel() },
		Done: func(chunk domain.ChatChunk) {
			if chunk.Status != "completed" {
				t.Fatalf("unexpected terminal output: %+v", chunk)
			}
			done = true
		},
	})
	if err != nil || !done || !released || len(memory.jobs) != 1 {
		t.Fatalf("incomplete admitted execution: err=%v done=%v released=%v memory=%d", err, done, released, len(memory.jobs))
	}
	conversations, _ := storage.ListConversations()
	messages, err := storage.ListMessages(conversations[0].ID)
	if err != nil || len(messages) != 2 || messages[1].Role != "assistant" {
		t.Fatalf("answer not durable: %+v %v", messages, err)
	}
}

type preparationContextProbe struct {
	AgentRuntimeOperations
	check func(context.Context)
}

func (p preparationContextProbe) PrepareChatRunWithContract(ctx context.Context, agentID, conversation string, contract *domain.CompletionContract) (agent.PreparedRun, error) {
	p.check(ctx)
	return p.AgentRuntimeOperations.PrepareChatRunWithContract(ctx, agentID, conversation, contract)
}

// Headless callers must get the same pre-admission safeguards as HTTP, without
// transport-side credential checks or an observer. Rejection must not mutate state.
func TestHeadlessRecoveryRejectsWithoutWriting(t *testing.T) {
	for _, name := range []string{"owner", "resume credential", "missing", "lookup failure", "waiting input", "queued cancellation", "changed after admission"} {
		t.Run(name, func(t *testing.T) {
			backend, workspace, storage := newBoundaryHTTPStore(t)
			conversation, _ := storage.CreateConversation("headless refusal")
			run, err := storage.CreateRunWithContract("agent_planner", conversation.ID, testRuntimeSnapshot(), nil)
			if err != nil {
				t.Fatal(err)
			}
			status := domain.RunFailedRecoverable
			if name == "waiting input" {
				status = domain.RunWaitingForUser
			}
			_, err = storage.UpdateRunStatus(run.ID, status, "")
			if err != nil {
				t.Fatal(err)
			}
			controller := concurrency.NewRunController(concurrency.RunOptions{MaxConcurrent: 1, QueueSize: 1})
			commands := runcommands.Commands{Store: backend, Runtime: newRuntimeForTest(agent.RuntimeOptions{Store: storage}, nil), Capacity: controller}
			scope := runcommands.Scope{Workspace: domain.NewWorkspaceScope(""), Owner: "super"}
			ctx := context.Background()
			id, input := run.ID, "resume"
			reason := runcommands.Invalid
			observer := runcommands.Observer{}
			wantStatus := status
			switch name {
			case "owner":
				scope.Owner = ""
			case "resume credential":
				input = "Bearer headless-secret"
			case "missing":
				id = "missing"
				reason = runcommands.Missing
			case "lookup failure":
				workspace.getRunErr = errors.New("lookup unavailable")
				reason = ""
			case "waiting input":
				input = ""
				reason = runcommands.Conflict
			case "queued cancellation":
				reservation, err := controller.Reserve()
				if err != nil {
					t.Fatal(err)
				}
				release, err := reservation.Start(ctx, conversation.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			case "changed after admission":
				reason = runcommands.Conflict
				wantStatus = domain.RunCompleted
				observer.Run = func(domain.Run) {
					if _, err := storage.UpdateRunStatus(run.ID, wantStatus, ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			err = commands.Resume(ctx, scope, id, input, observer)
			if err == nil {
				t.Fatal("invalid command accepted")
			}
			if name == "queued cancellation" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation lost: %v", err)
				}
			} else if reason != "" {
				var refusal *runcommands.Error
				if !errors.As(err, &refusal) || refusal.Reason != reason {
					t.Fatalf("wrong refusal: %v", err)
				}
			}
			current, found, err := storage.GetRun(run.ID)
			if err != nil || !found || current.Status != wantStatus {
				t.Fatalf("rejection changed Run: %+v %v", current, err)
			}
			messages, err := storage.ListMessages(conversation.ID)
			if err != nil || len(messages) != 0 {
				t.Fatalf("rejection wrote messages: %+v %v", messages, err)
			}
			reservation, err := controller.Reserve()
			if err != nil {
				t.Fatalf("capacity leaked: %v", err)
			}
			reservation.Cancel()
		})
	}
}
