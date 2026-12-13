package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/store"
)

func (r *Runtime) ResumeRecoverableCollaboration(ctx context.Context, runID string) (<-chan domain.RunEvent, <-chan error) {
	return streamRunEvents(func(events chan<- domain.RunEvent) error {
		return r.resumeRecoverableCollaboration(ctx, runID, events)
	})
}

func (r *Runtime) resumeRecoverableCollaboration(ctx context.Context, runID string, events chan<- domain.RunEvent) error {
	run, ok, err := r.store.GetRun(strings.TrimSpace(runID))
	if err != nil {
		return rejectRecovery(err)
	}
	if !ok {
		return rejectRecovery(store.ErrNotFound("run"))
	}
	if run.Status != domain.RunFailedRecoverable {
		return rejectRecovery(errors.New("run is not recoverable"))
	}
	executionCtx, releaseCancellation := r.bindRunCancellation(ctx, run.ID)
	defer releaseCancellation()
	restored, err := r.restoreRuntime(run)
	if err != nil {
		return rejectRecovery(err)
	}
	if restored.mode != ChatModeMultiAgent {
		return rejectRecovery(fmt.Errorf("run %s uses %q mode, not %q", run.ID, restored.mode, ChatModeMultiAgent))
	}
	if err := r.checkpoints.ValidateResume(executionCtx, run); err != nil {
		return rejectRecovery(fmt.Errorf("restore durable checkpoints: %w", err))
	}
	steps, err := r.store.ListCollaborationSteps(run.ID)
	if err != nil {
		return rejectRecovery(err)
	}
	planner, found := latestCompletedCollaborationStep(steps, "planner")
	if !found {
		return rejectRecovery(errors.New("completed planner step not found"))
	}
	router, found := latestCompletedCollaborationStep(steps, "router")
	task, err := r.taskWithClarifications(run.ID, planner.Input)
	if err != nil {
		return rejectRecovery(err)
	}
	if !found {
		return rejectRecovery(errors.New("completed router step not found; recover from the plan approval boundary"))
	}
	workerAgent, found := findAgentByID(restored.candidateAgents, router.AgentID)
	if !found {
		return rejectRecovery(errors.New("frozen routed worker not found"))
	}
	reason, err := r.persistedSelectionReason(run.ID, router)
	if err != nil {
		return rejectRecovery(err)
	}
	run, err = r.restoreRecoverableRun(executionCtx, run)
	if err != nil {
		return err
	}
	events <- liveRunEvent(run)
	prepared := PreparedCollaborationRun{WorkerAgent: workerAgent, Run: run}
	return r.runCollaborationTail(executionCtx, events, prepared, restored.catalog, task, planner.Output, reason, steps)
}

func (r *Runtime) persistedSelectionReason(runID string, router domain.CollaborationStep) (string, error) {
	events, err := r.store.ListRunEvents(runID)
	if err != nil {
		return "", err
	}
	for i := len(events) - 1; i >= 0; i-- {
		item := events[i]
		if item.Type == domain.EventAgentSelectionDecided && item.StageID == router.ID && item.Payload["selected_agent_id"] == router.AgentID {
			reason, _ := item.Payload["reason"].(string)
			return reason, nil
		}
	}
	// Older records without typed selection evidence retain the frozen worker,
	// but cannot supply a reason. Do not parse display text or reroute.
	return "", nil
}
