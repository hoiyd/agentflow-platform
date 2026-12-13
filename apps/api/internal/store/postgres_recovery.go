package store

import (
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/redaction"
)

func (s *PostgresStore) RepairInterruptedRun(request domain.InterruptedRunRepair) (domain.InterruptedRunRepairResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	defer tx.Rollback()
	run, err := lockRunForTransition(tx, request.RunID)
	if err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	if run.Status != request.ExpectedStatus || (run.Status != domain.RunRunning && run.Status != domain.RunCanceling) || (run.HeartbeatAt != nil && !run.HeartbeatAt.Before(request.StaleBefore)) {
		return domain.InterruptedRunRepairResult{Run: run}, nil
	}

	var cursor int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sequence), 0) FROM run_events WHERE run_id = $1`, request.RunID).Scan(&cursor); err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	if cursor != request.ExpectedEventCursor {
		return domain.InterruptedRunRepairResult{Run: run}, nil
	}

	now := time.Now().UTC()
	errorMessage, _ := redaction.Text(strings.TrimSpace(request.ErrorMessage))
	appended := make([]domain.RunEvent, 0, len(request.TerminalEvents))
	for _, item := range request.TerminalEvents {
		cursor++
		item.RunID = request.RunID
		prepared, err := PrepareRunEvent(item, cursor, now)
		if err != nil {
			return domain.InterruptedRunRepairResult{}, err
		}
		prepared.Payload, _ = redaction.Map(prepared.Payload)
		if err := appendTransitionEvent(tx, prepared); err != nil {
			return domain.InterruptedRunRepairResult{}, err
		}
		appended = append(appended, prepared)
	}
	if _, err := tx.Exec(`
		UPDATE collaboration_steps
		SET status=$1, error=$2, updated_at=$3
		WHERE run_id=$4 AND status=$5`,
		string(domain.CollaborationStepFailed), errorMessage, now,
		request.RunID, string(domain.CollaborationStepRunning)); err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	if _, err := tx.Exec(`
		UPDATE tool_effects
		SET status=$1, version=version+1, error=$2, updated_at=$3
		WHERE run_id=$4 AND status=$5`,
		string(domain.ToolEffectNeedsReconciliation), errorMessage, now,
		request.RunID, string(domain.ToolEffectExecuting)); err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}

	status := domain.RunFailedRecoverable
	if run.Status == domain.RunCanceling {
		status = domain.RunCanceled
	}
	run, err = scanRun(tx.QueryRow(`
		UPDATE runs
		SET status = $1,
			error = $2,
			active_runtime_ms = active_runtime_ms + CASE
				WHEN execution_started_at IS NOT NULL
				THEN GREATEST(0, FLOOR(EXTRACT(EPOCH FROM ($3 - execution_started_at)) * 1000)::bigint)
				ELSE 0
			END,
			execution_started_at = NULL,
			completed_at = $3,
			updated_at = $3
		WHERE id = $4
		RETURNING `+runColumns,
		string(status), errorMessage, now, request.RunID))
	if err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.InterruptedRunRepairResult{}, err
	}
	return domain.InterruptedRunRepairResult{Run: run, AppendedEvents: appended, Applied: true}, nil
}
