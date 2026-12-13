package checkpoint

import (
	"context"
	"errors"
	"fmt"

	"agentflow-platform/apps/api/internal/domain"
)

type stageRestore struct {
	checkpoint      domain.StageCheckpoint
	terminal        *domain.RunEvent
	committedEffect bool
	uncertainEffect bool
}

// ValidateResume makes the same decisions as RestoreRun without recording facts
// or changing checkpoints. Runtime accepts execution before applying the plan.
func (p *InternalProvider) ValidateResume(_ context.Context, run domain.Run) error {
	_, err := p.planRestore(run)
	return err
}

func (p *InternalProvider) planRestore(run domain.Run) ([]stageRestore, error) {
	if p == nil || p.store == nil {
		return nil, errors.New("checkpoint provider is unavailable")
	}
	snapshotHash, toolHash, err := RuntimeHashes(run.RuntimeSnapshot)
	if err != nil {
		return nil, err
	}
	checkpoints, err := p.store.ListStageCheckpoints(run.ID)
	if err != nil {
		return nil, err
	}
	effects, err := p.store.ListToolEffects(run.ID)
	if err != nil {
		return nil, err
	}
	events, err := p.store.ListRunEvents(run.ID)
	if err != nil {
		return nil, err
	}
	// One checkpoint per Stage. Match only the first terminal after its cursor.
	plan := make([]stageRestore, len(checkpoints))
	byStage := make(map[string]*stageRestore, len(plan))
	for i, item := range checkpoints {
		plan[i].checkpoint = item
		byStage[item.StageID] = &plan[i]
	}
	for i := range events {
		event := &events[i]
		action := byStage[event.StageID]
		if action == nil || action.terminal != nil || !isStageTerminal(event.Type) || event.Sequence <= action.checkpoint.EventCursor {
			continue
		}
		if status := action.checkpoint.Status; status == domain.CheckpointPrepared || status == domain.CheckpointExecuting {
			action.terminal = event
		}
	}
	for _, effect := range effects {
		action := byStage[effect.StageID]
		if action == nil || effect.Status == domain.ToolEffectCompensated {
			continue
		}
		if effect.Status == domain.ToolEffectCommitted {
			action.committedEffect = true
		} else {
			action.uncertainEffect = true
		}
	}
	for _, action := range plan {
		item := action.checkpoint
		if item.Provider != InternalStateProvider || item.RuntimeSnapshotHash != snapshotHash || item.ToolDefinitionsHash != toolHash {
			return nil, fmt.Errorf("%w: stage %s", ErrCheckpointStale, item.StageID)
		}
		if err := action.validateEffects(); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (a stageRestore) validateEffects() error {
	id, status := a.checkpoint.StageID, a.checkpoint.Status
	if a.terminal != nil && a.terminal.Type == domain.EventStageCompleted {
		if a.uncertainEffect {
			return fmt.Errorf("%w: stage %s completed with an uncertain tool effect", ErrNeedsReconciliation, id)
		}
		return nil
	}
	if status != domain.CheckpointCommitted && a.committedEffect {
		return fmt.Errorf("%w: unfinished stage %s has a committed external effect; automatic stage recreation is unsafe", ErrNeedsReconciliation, id)
	}
	switch status {
	case domain.CheckpointCommitted, domain.CheckpointCompensated:
	case domain.CheckpointPrepared, domain.CheckpointExecuting, domain.CheckpointNeedsReconciliation:
		if a.uncertainEffect {
			return fmt.Errorf("%w: stage %s has an uncertain tool effect", ErrNeedsReconciliation, id)
		}
	default:
		return fmt.Errorf("unknown checkpoint status %q", status)
	}
	return nil
}
