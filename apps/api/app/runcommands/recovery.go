package runcommands

import (
	"context"
	"errors"
	"strings"

	"agentflow-platform/apps/api/app/runcompletion"
	"agentflow-platform/apps/api/internal/agent"
	"agentflow-platform/apps/api/internal/agent/turn"
	"agentflow-platform/apps/api/internal/approval"
	"agentflow-platform/apps/api/internal/checkpoint"
	"agentflow-platform/apps/api/internal/clarification"
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/rag/eligibility"
	"agentflow-platform/apps/api/internal/redaction"
	"agentflow-platform/apps/api/internal/store"
	"agentflow-platform/apps/api/internal/verification"
)

var ErrRetiredMode = errors.New("multi_agent mode is retired; start a new run")

func (c Commands) Resume(ctx context.Context, scope Scope, id, input string, observer Observer) error {
	if err := redaction.ValidateValue(input); err != nil {
		return commandError(Invalid, err)
	}
	if scope.Owner == "" {
		return commandError(Invalid, errors.New("authorized owner is required"))
	}
	scoped := c.Store.ForWorkspace(scope.Workspace)
	run, found, err := scoped.GetRun(id)
	if err != nil {
		return err
	}
	if !found {
		return commandError(Missing, store.ErrNotFound("run"))
	}
	if run.IsRetiredMultiAgent() {
		return commandError(Conflict, ErrRetiredMode)
	}
	if err := verification.ValidateExecution(run.CompletionContract); err != nil {
		return commandError(Conflict, err)
	}
	if err := c.rejectUnboundToolApproval(ctx, scope, run); err != nil {
		return err
	}
	if _, err := c.resumeRoute(ctx, scope, run); err != nil {
		return err
	}
	effects, err := scoped.ListToolEffects(id)
	if err != nil {
		return err
	}
	for _, effect := range effects {
		if domain.ToolEffectRequiresReconciliation(effect.Status) {
			return commandError(Conflict, errors.New("run has unresolved tool effects; reconcile them before resuming"))
		}
	}
	release, err := c.acquireRunConversation(ctx, run.ConversationID)
	if err != nil {
		return err
	}
	defer func() { release(); c.afterRelease(ctx, scope, run.ConversationID) }()
	// A queued command must route using current durable state, not its first read.
	run, found, err = scoped.GetRun(id)
	if err != nil {
		return err
	}
	if !found {
		return commandError(Missing, store.ErrNotFound("run"))
	}
	if err := c.rejectUnboundToolApproval(ctx, scope, run); err != nil {
		return err
	}
	questionID, err := c.resumeRoute(ctx, scope, run)
	if err != nil {
		return err
	}
	if questionID != "" {
		return c.resumeClarification(ctx, scope, scoped, run, questionID, observer)
	}
	if observer.Run != nil {
		observer.Run(run)
	}
	ctx = context.WithoutCancel(ctx)
	events, errs := c.Runtime.ResumeRecoverableAutonomous(ctx, id, strings.TrimSpace(input))
	answer, err := consume(events, errs, observer)
	if err != nil {
		if turn.IsWaiting(err) {
			return c.paused(scoped, id, observer)
		}
		reason, failRun := ResumeFailurePolicy(err)
		return c.fail(scoped, id, commandError(reason, err), failRun, observer)
	}
	run, found, err = scoped.GetRun(id)
	if err != nil {
		_, _ = c.Runtime.FailRun(id, err)
		return err
	}
	if !found {
		return commandError(Missing, store.ErrNotFound("run"))
	}
	if run.Status == domain.RunWaitingForUser || run.Status == domain.RunCanceled {
		terminal(observer, run)
		return nil
	}
	return c.complete(ctx, scoped, runcompletion.Request{WorkspaceID: run.WorkspaceID, RunID: id, ConversationID: run.ConversationID, Assistant: answer}, observer)
}

func (c Commands) rejectUnboundToolApproval(ctx context.Context, scope Scope, run domain.Run) error {
	if c.ToolApprovals == nil {
		return nil
	}
	items, err := c.ToolApprovals.ListToolApprovals(ctx, scope.Owner, scope.Workspace.ID(), run.ID)
	if err != nil {
		return err
	}
	if len(items) > 0 && c.Clarifications != nil {
		questions, err := c.Clarifications.ListClarifications(ctx, scope.Owner, scope.Workspace.ID(), run.ID)
		if err != nil {
			return err
		}
		if len(questions) > 0 && questions[len(questions)-1].CreatedAt.After(items[len(items)-1].CreatedAt) {
			return nil
		}
	}
	for _, item := range items {
		if item.Status == "pending" || item.Status == "approved" || item.Status == "expired" || (run.Status == domain.RunFailedRecoverable && (item.Status == "claimed" || item.Status == "consumed")) {
			return commandError(Conflict, approval.ErrConflict)
		}
	}
	return nil
}

func (c Commands) resumeRoute(ctx context.Context, scope Scope, run domain.Run) (string, error) {
	if run.Status != domain.RunWaitingForUser && run.Status != domain.RunFailedRecoverable {
		return "", commandError(Conflict, errors.New("run is not resumable in its current state"))
	}
	if c.Clarifications != nil {
		items, err := c.Clarifications.ListClarifications(ctx, scope.Owner, scope.Workspace.ID(), run.ID)
		if err != nil {
			return "", err
		}
		if len(items) > 0 {
			latest := items[len(items)-1]
			switch latest.Status {
			case "pending", "expired":
				return "", commandError(Conflict, clarification.ErrConflict)
			case "answered":
				if run.Status != domain.RunWaitingForUser {
					return "", commandError(Conflict, clarification.ErrConflict)
				}
				return latest.ID, nil
			case "applied":
				if run.Status == domain.RunFailedRecoverable {
					return latest.ID, nil
				}
			}
		}
	}
	if run.RuntimeSnapshot == nil {
		return "", commandError(Conflict, agent.ErrRuntimeSnapshotUnavailable)
	}
	if run.RuntimeSnapshot.Mode != agent.ChatModeAutonomous {
		return "", commandError(Conflict, errors.New("run mode does not support ordinary resume; use its bound continuation"))
	}
	if run.Status == domain.RunWaitingForUser {
		return "", commandError(Conflict, errors.New("legacy unbound human-input resume is retired; start a new conversation"))
	}
	return "", nil
}

func ResumeFailurePolicy(err error) (Reason, bool) {
	var rejected *agent.PreExecutionRejection
	if errors.As(err, &rejected) || errors.Is(err, agent.ErrRunStateChanged) {
		return Conflict, false
	}
	if errors.Is(err, eligibility.ErrInvalid) || errors.Is(err, eligibility.ErrSourceUnavailable) || errors.Is(err, agent.ErrRuntimeSnapshotResumeUnsupported) || errors.Is(err, agent.ErrRuntimeSnapshotUnavailable) || errors.Is(err, agent.ErrRuntimeExecutorUnsupported) || errors.Is(err, checkpoint.ErrNeedsReconciliation) || errors.Is(err, checkpoint.ErrCheckpointStale) {
		return Conflict, true
	}
	return "", true
}
