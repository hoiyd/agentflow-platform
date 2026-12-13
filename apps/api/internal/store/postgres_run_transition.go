package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

// Transition and repair both lock the event stream before the Run row.
func lockRunForTransition(tx *sql.Tx, id string) (domain.Run, error) {
	if err := lockRunEvents(context.Background(), tx, id); err != nil {
		return domain.Run{}, err
	}
	run, err := scanRun(tx.QueryRow(`SELECT `+runColumns+` FROM runs WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Run{}, ErrNotFound("run")
	}
	return run, err
}

func appendTransitionEvent(tx *sql.Tx, event domain.RunEvent) error {
	payload, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}
	return appendRunEvent(context.Background(), tx, &event, payload)
}

func (s *PostgresStore) TransitionRun(request domain.RunTransition) (domain.RunTransitionResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.RunTransitionResult{}, err
	}
	defer tx.Rollback()
	run, err := lockRunForTransition(tx, request.RunID)
	if err != nil {
		return domain.RunTransitionResult{}, err
	}
	var cursor int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sequence),0) FROM run_events WHERE run_id=$1`, run.ID).Scan(&cursor); err != nil {
		return domain.RunTransitionResult{}, err
	}
	result, err := PrepareRunTransition(run, request, cursor, time.Now().UTC())
	if err != nil || !result.Applied {
		return result, err
	}
	for _, event := range result.Events {
		if err := appendTransitionEvent(tx, event); err != nil {
			return domain.RunTransitionResult{}, err
		}
	}
	next := result.Run
	if _, err := tx.Exec(`UPDATE runs SET status=$2,error=$3,started_at=$4,execution_started_at=$5,
		active_runtime_ms=$6,heartbeat_at=$7,completed_at=$8,updated_at=$9 WHERE id=$1`,
		next.ID, next.Status, next.Error, next.StartedAt, next.ExecutionStartedAt, next.ActiveRuntimeMS, next.HeartbeatAt, next.CompletedAt, next.UpdatedAt); err != nil {
		return domain.RunTransitionResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.RunTransitionResult{}, err
	}
	return result, nil
}
