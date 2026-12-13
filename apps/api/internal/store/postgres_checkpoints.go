package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

const stageCheckpointColumns = `id, provider, run_id, conversation_id, stage_id, status, input_hash,
	output_hash, runtime_snapshot_hash, tool_definitions_hash, event_cursor, error, created_at, updated_at`
const stageCheckpointByID = `SELECT ` + stageCheckpointColumns + ` FROM stage_checkpoints WHERE run_id=$1 AND stage_id=$2`

const toolEffectColumns = `idempotency_key, version, run_id, stage_id, turn_id, tool_call_id, tool_name,
	definition_revision, request_hash, status, result, error, created_at, updated_at`

func (s *PostgresStore) SaveStageCheckpoint(checkpoint domain.StageCheckpoint) (domain.StageCheckpoint, error) {
	if err := ValidateStageCheckpoint(checkpoint); err != nil {
		return domain.StageCheckpoint{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return domain.StageCheckpoint{}, err
	}
	defer tx.Rollback()
	if err := lockRunEvents(context.Background(), tx, checkpoint.RunID); err != nil {
		return domain.StageCheckpoint{}, err
	}
	existing, found, err := optionalRow(scanStageCheckpoint(tx.QueryRow(stageCheckpointByID+` FOR UPDATE`, checkpoint.RunID, checkpoint.StageID)))
	if err != nil {
		return domain.StageCheckpoint{}, err
	}
	now := time.Now().UTC()
	if found {
		if err := ValidateCheckpointUpdate(existing, checkpoint); err != nil {
			return domain.StageCheckpoint{}, err
		}
		checkpoint.ID = existing.ID
		checkpoint.CreatedAt = existing.CreatedAt
	} else {
		if checkpoint.ID == "" {
			checkpoint.ID = NewID("checkpoint")
		}
		checkpoint.CreatedAt = now
	}
	checkpoint.UpdatedAt = now
	stored, err := scanStageCheckpoint(tx.QueryRow(`
		INSERT INTO stage_checkpoints (`+stageCheckpointColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (run_id, stage_id) DO UPDATE SET
			status=EXCLUDED.status, output_hash=EXCLUDED.output_hash,
			event_cursor=EXCLUDED.event_cursor, error=EXCLUDED.error,
			updated_at=EXCLUDED.updated_at
		RETURNING `+stageCheckpointColumns,
		checkpoint.ID, checkpoint.Provider, checkpoint.RunID, checkpoint.ConversationID,
		checkpoint.StageID, string(checkpoint.Status), checkpoint.InputHash,
		checkpoint.OutputHash, checkpoint.RuntimeSnapshotHash, checkpoint.ToolDefinitionsHash,
		checkpoint.EventCursor, checkpoint.Error, checkpoint.CreatedAt, checkpoint.UpdatedAt))
	if err != nil {
		return domain.StageCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.StageCheckpoint{}, err
	}
	return stored, nil
}

func (s *PostgresStore) GetStageCheckpoint(runID string, stageID string) (domain.StageCheckpoint, bool, error) {
	return optionalRow(scanStageCheckpoint(s.db.QueryRow(stageCheckpointByID, runID, stageID)))
}

func (s *PostgresStore) ListStageCheckpoints(runID string) ([]domain.StageCheckpoint, error) {
	return queryRows(s.db, scanStageCheckpoint, `
		SELECT `+stageCheckpointColumns+`
		FROM stage_checkpoints WHERE run_id=$1 ORDER BY event_cursor, stage_id`, runID)
}

func (s *PostgresStore) BeginToolEffect(effect domain.ToolEffectRecord) (domain.ToolEffectRecord, bool, error) {
	if err := ValidateToolEffect(effect); err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, effect.IdempotencyKey); err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	existing, found, err := getToolEffect(tx, effect.IdempotencyKey, true)
	if err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	if found {
		if existing.RequestHash != effect.RequestHash || existing.ToolName != effect.ToolName || existing.RunID != effect.RunID {
			return domain.ToolEffectRecord{}, false, errors.New("idempotency key was already used for a different tool request")
		}
		return existing, false, nil
	}
	now := time.Now().UTC()
	effect.Status = domain.ToolEffectExecuting
	effect.Version = 1
	effect.CreatedAt = now
	effect.UpdatedAt = now
	stored, err := scanToolEffect(tx.QueryRow(`
		INSERT INTO tool_effects (`+toolEffectColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULL,$11,$12,$13)
		RETURNING `+toolEffectColumns,
		effect.IdempotencyKey, effect.Version, effect.RunID, effect.StageID, effect.TurnID,
		effect.ToolCallID, effect.ToolName, effect.DefinitionRevision, effect.RequestHash,
		string(effect.Status), effect.Error, effect.CreatedAt, effect.UpdatedAt))
	if err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ToolEffectRecord{}, false, err
	}
	return stored, true, nil
}

func (s *PostgresStore) CompleteToolEffect(idempotencyKey string, result []byte) (domain.ToolEffectRecord, error) {
	return s.updateToolEffect(idempotencyKey, func(existing domain.ToolEffectRecord) (domain.ToolEffectStatus, []byte, string, error) {
		if existing.Status == domain.ToolEffectCommitted {
			if !bytes.Equal(existing.Result, result) {
				return "", nil, "", errors.New("committed tool effect result differs")
			}
			return existing.Status, existing.Result, existing.Error, nil
		}
		if existing.Status != domain.ToolEffectExecuting {
			return "", nil, "", errors.New("tool effect is not executing")
		}
		return domain.ToolEffectCommitted, append([]byte(nil), result...), "", nil
	})
}

func (s *PostgresStore) MarkToolEffectNeedsReconciliation(idempotencyKey string, errorMessage string) (domain.ToolEffectRecord, error) {
	return s.updateToolEffect(idempotencyKey, func(existing domain.ToolEffectRecord) (domain.ToolEffectStatus, []byte, string, error) {
		if existing.Status != domain.ToolEffectExecuting && existing.Status != domain.ToolEffectPrepared && existing.Status != domain.ToolEffectNeedsReconciliation {
			return "", nil, "", errors.New("tool effect cannot accept a late execution failure")
		}
		return domain.ToolEffectNeedsReconciliation, existing.Result, strings.TrimSpace(errorMessage), nil
	})
}

func (s *PostgresStore) ListToolEffects(runID string) ([]domain.ToolEffectRecord, error) {
	return queryRows(s.db, scanToolEffect, `
		SELECT `+toolEffectColumns+`
		FROM tool_effects WHERE run_id=$1 ORDER BY created_at, idempotency_key`, runID)
}

func (s *PostgresStore) CommitToolEffectReconciliation(mutation domain.ToolEffectReconciliation) (domain.ToolEffectRecord, domain.RunEvent, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	defer tx.Rollback()
	if err := lockRunEvents(context.Background(), tx, mutation.Event.RunID); err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	var previous domain.RunEvent
	err = tx.QueryRow(`SELECT payload FROM run_events WHERE id=$1`, mutation.Event.ID).Scan(jsonColumn{&previous.Payload})
	duplicate := err == nil
	if duplicate {
		if err := ValidateReconciliationDuplicate(previous, mutation); err != nil {
			return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	current, found, err := getToolEffect(tx, mutation.IdempotencyKey, !duplicate)
	if err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	if !found {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, ErrNotFound("tool effect")
	}
	if duplicate {
		if err := tx.Commit(); err != nil {
			return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
		}
		return current, domain.RunEvent{}, false, nil
	}
	prepared, err := PrepareToolEffectReconciliation(current, mutation)
	if err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	// Claims and failed checks must retain pre-publication evidence for the next
	// recovery attempt. Terminal settlement alone replaces or clears the result.
	if len(prepared.Result) == 0 && (prepared.NextStatus == domain.ToolEffectReconciling || prepared.NextStatus == domain.ToolEffectNeedsReconciliation) {
		prepared.Result = current.Result
	}
	now := time.Now().UTC()
	prepared.Event.Timestamp = now
	createdEvent, payload, err := preparePostgresRunEvent(prepared.Event, now)
	if err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	stored, err := scanToolEffect(tx.QueryRow(`
		UPDATE tool_effects SET version=$1, status=$2, result=$3, error=$4, updated_at=$5
		WHERE idempotency_key=$6 AND version=$7
		RETURNING `+toolEffectColumns,
		current.Version+1, string(prepared.NextStatus), prepared.Result, strings.TrimSpace(prepared.Error), now,
		current.IdempotencyKey, current.Version))
	if err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	if err = appendRunEvent(context.Background(), tx, &createdEvent, payload); err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ToolEffectRecord{}, domain.RunEvent{}, false, err
	}
	return stored, createdEvent, true, nil
}

func (s *PostgresStore) updateToolEffect(idempotencyKey string, mutate func(domain.ToolEffectRecord) (domain.ToolEffectStatus, []byte, string, error)) (domain.ToolEffectRecord, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return domain.ToolEffectRecord{}, err
	}
	defer tx.Rollback()
	existing, found, err := getToolEffect(tx, idempotencyKey, true)
	if err != nil {
		return domain.ToolEffectRecord{}, err
	}
	if !found {
		return domain.ToolEffectRecord{}, ErrNotFound("tool effect")
	}
	status, result, message, err := mutate(existing)
	if err != nil {
		return domain.ToolEffectRecord{}, err
	}
	stored, err := scanToolEffect(tx.QueryRow(`
		UPDATE tool_effects SET version=$1, status=$2, result=$3, error=$4, updated_at=$5
		WHERE idempotency_key=$6
		RETURNING `+toolEffectColumns,
		existing.Version+1, string(status), result, message, time.Now().UTC(), idempotencyKey))
	if err != nil {
		return domain.ToolEffectRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ToolEffectRecord{}, err
	}
	return stored, nil
}

func getToolEffect(tx *sql.Tx, idempotencyKey string, lock bool) (domain.ToolEffectRecord, bool, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	return optionalRow(scanToolEffect(tx.QueryRow(`SELECT `+toolEffectColumns+`
		FROM tool_effects WHERE idempotency_key=$1`+suffix, idempotencyKey)))
}

func scanStageCheckpoint(row scanner) (domain.StageCheckpoint, error) {
	var item domain.StageCheckpoint
	err := row.Scan(&item.ID, &item.Provider, &item.RunID, &item.ConversationID,
		&item.StageID, &item.Status, &item.InputHash, &item.OutputHash,
		&item.RuntimeSnapshotHash, &item.ToolDefinitionsHash, &item.EventCursor,
		&item.Error, &item.CreatedAt, &item.UpdatedAt)
	return item, err
}

func scanToolEffect(row scanner) (domain.ToolEffectRecord, error) {
	var item domain.ToolEffectRecord
	var result []byte
	err := row.Scan(&item.IdempotencyKey, &item.Version, &item.RunID, &item.StageID, &item.TurnID,
		&item.ToolCallID, &item.ToolName, &item.DefinitionRevision, &item.RequestHash, &item.Status, &result,
		&item.Error, &item.CreatedAt, &item.UpdatedAt)
	item.Result = append([]byte(nil), result...)
	return item, err
}
