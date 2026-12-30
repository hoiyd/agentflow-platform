package runcompletion

import (
	"log"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	memorypkg "agentflow-platform/apps/api/internal/memory"
)

// A done chunk can also report a rejected verification or a canceled Run.
func SyncMemoryTurn(memories memorypkg.TurnSyncer, message *domain.Message, result domain.ChatChunk) {
	if result.Status != string(domain.RunCompleted) || message == nil || memories == nil {
		return
	}
	idempotencyKey := ""
	if messageID := strings.TrimSpace(message.ID); messageID != "" {
		idempotencyKey = "message:" + messageID
	}
	if err := memories.SyncTurn(memorypkg.TurnSyncRequest{
		RunID: result.RunID, IdempotencyKey: idempotencyKey, Message: *message,
	}); err != nil {
		log.Printf("memory_turn_sync_rejected run_id=%s message_id=%s error=%q", result.RunID, message.ID, err.Error())
	}
}
