package store

import (
	"context"
	"database/sql"

	"agentflow-platform/apps/api/internal/domain"
)

// Match Run transition lock order: event sequence, authenticated Inbox, Run row.
func lockInterruptRun(ctx context.Context, tx *sql.Tx, owner, workspace, run string) (string, error) {
	if err := lockInterruptEvents(ctx, tx, run); err != nil {
		return "", err
	}
	var conversation string
	if err := tx.QueryRowContext(ctx, `SELECT conversation_id FROM runs WHERE id=$1 AND workspace_id=$2`, run, workspace).Scan(&conversation); err != nil {
		return "", ErrNotFound("run")
	}
	return lockInterruptInboxRun(ctx, tx, owner, workspace, conversation, run)
}

func lockRunForSuspension(ctx context.Context, tx *sql.Tx, run, conversation string, owner, workspace *string) (string, error) {
	if err := lockInterruptEvents(ctx, tx, run); err != nil {
		return "", err
	}
	if err := tx.QueryRowContext(ctx, `SELECT w.owner_user_id,r.workspace_id FROM runs r JOIN workspaces w ON w.id=r.workspace_id WHERE r.id=$1 AND r.conversation_id=$2`, run, conversation).Scan(owner, workspace); err != nil {
		return "", err
	}
	return lockInterruptInboxRun(ctx, tx, *owner, *workspace, conversation, run)
}

func lockInterruptEvents(ctx context.Context, tx *sql.Tx, run string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, run)
	return err
}

func lockInterruptInboxRun(ctx context.Context, tx *sql.Tx, owner, workspace, conversation, run string) (string, error) {
	if err := lockInbox(ctx, tx, owner, workspace, conversation); err != nil {
		return "", err
	}
	var status string
	err := tx.QueryRowContext(ctx, `SELECT status FROM runs WHERE id=$1 FOR UPDATE`, run).Scan(&status)
	return status, err
}

func reopenInterruptedStage(ctx context.Context, tx *sql.Tx, stageID, runID string) (bool, error) {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM collaboration_steps WHERE id=$1 AND run_id=$2 FOR UPDATE`, stageID, runID).Scan(&status); err != nil || status != "failed" {
		return false, err
	}
	_, err := tx.ExecContext(ctx, `UPDATE collaboration_steps SET status='running',error='',updated_at=NOW() WHERE id=$1`, stageID)
	return err == nil, err
}

func appendInterruptEvent(ctx context.Context, tx *sql.Tx, item domain.RunEvent, data []byte, events *[]domain.RunEvent) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO run_events(id,run_id,conversation_id,stage_id,turn_id,type,schema_version,sequence,payload,timestamp) VALUES($1,$2,$3,NULLIF($4,''),$5,$6,1,(SELECT COALESCE(MAX(sequence),0)+1 FROM run_events WHERE run_id=$2),$7,$8) RETURNING sequence`, item.ID, item.RunID, item.ConversationID, item.StageID, item.TurnID, item.Type, data, item.Timestamp).Scan(&item.Sequence)
	if err == nil {
		*events = append(*events, item)
	}
	return err
}
