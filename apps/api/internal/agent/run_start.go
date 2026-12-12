package agent

import (
	"context"
	"errors"
	"fmt"

	"agentflow-platform/apps/api/internal/domain"
)

// Only public Run entry points own channels. Resumed stages write to the
// current stream and return their error to the same caller.
func streamRunEvents(run func(chan<- domain.RunEvent) error) (<-chan domain.RunEvent, <-chan error) {
	events, errs := make(chan domain.RunEvent), make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		if err := run(events); err != nil {
			errs <- err
		}
	}()
	return events, errs
}

func (r *Runtime) restoreRecoverableRun(ctx context.Context, run domain.Run) (domain.Run, error) {
	resumed, err := r.transitionRun(run, domain.RunRunning, domain.EventRunResumed, "", nil)
	if err != nil {
		return resumed, err
	}
	if _, err := r.checkpoints.RestoreRun(ctx, resumed); err != nil {
		return resumed, fmt.Errorf("restore durable checkpoints: %w", err)
	}
	return resumed, nil
}

// A consumed follow-up is already running durably, but has no worker yet. If
// Stop wins startup, this rejected starter must acknowledge its cancellation.
func (r *Runtime) startRun(run domain.Run) (domain.Run, error) {
	current, err := r.transitionRun(run, domain.RunRunning, domain.EventRunStarted, "", nil)
	if !errors.Is(err, ErrRunStateChanged) || current.Status != domain.RunCanceling {
		return current, err
	}
	settled, settleErr := r.FailRun(run.ID, context.Canceled)
	if settleErr != nil {
		return current, errors.Join(err, settleErr)
	}
	return settled, err
}
