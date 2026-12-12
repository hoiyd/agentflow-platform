package contextassembly

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"

	"agentflow-platform/apps/api/internal/contextbudget"
	"agentflow-platform/apps/api/internal/domain"
	eventpkg "agentflow-platform/apps/api/internal/event"
)

const messageOverheadTokens = 4

func newManifest(ctx context.Context, model string, config domain.ContextAssemblyConfig, inputBudget int, selectedTokens int, entries []domain.ContextManifestEntry, hash string, compaction *domain.ContextCompaction) domain.ContextManifest {
	scope := eventpkg.ScopeFromContext(ctx)
	session, _ := sessionFromContext(ctx)
	excluded := 0
	for _, entry := range entries {
		if !entry.Selected {
			excluded += entry.EstimatedTokens
		}
	}
	manifest := domain.ContextManifest{
		AgentID: session.AgentID,
		ID:      newID("ctx"), ModelCallID: newID("call"), RunID: scope.RunID, StageID: scope.StageID,
		TurnID: scope.TurnID, Model: model, AssemblerVersion: config.AssemblerVersion,
		ContextWindowTokens: config.ContextWindowTokens, OutputReserveTokens: config.OutputReserveTokens,
		SafetyMarginTokens: config.SafetyMarginTokens, InputBudgetTokens: inputBudget,
		EstimatedInputTokens: selectedTokens, ExcludedTokens: excluded,
		PrefixHash: hash, Entries: entries, CreatedAt: time.Now().UTC(),
	}
	if compaction != nil {
		manifest.CompactionID = compaction.ID
		manifest.CompactionGeneration = compaction.Generation
	}
	return manifest
}

func compactText(value string, maxTokens int) string {
	marker := fmt.Sprintf("\n...[tool result compacted; original_bytes=%d]...\n", len(value))
	return contextbudget.HeadTail(value, marker, math.MaxInt, maxTokens)
}

func publishManifest(ctx context.Context, sink eventpkg.Sink, manifest domain.ContextManifest) error {
	if sink == nil {
		return nil
	}
	payload, err := eventpkg.Payload(eventpkg.ContextAssembledPayload{Manifest: manifest})
	if err != nil {
		return err
	}
	scope := eventpkg.ScopeFromContext(ctx)
	return sink.Publish(ctx, domain.RunEvent{
		Type: domain.EventContextAssembled, RunID: scope.RunID, ConversationID: scope.ConversationID,
		StageID: scope.StageID, TurnID: scope.TurnID, Payload: payload, Timestamp: manifest.CreatedAt,
	})
}

func prefixHash(messages []Message, tools []Tool) string {
	hasher := sha256.New()
	for _, message := range messages {
		if message.Source == SourceSystem || message.Role == "system" {
			encoded, _ := json.Marshal(message)
			_, _ = hasher.Write(encoded)
		}
	}
	for _, tool := range tools {
		encoded, _ := json.Marshal(tool.Definition)
		_, _ = hasher.Write(encoded)
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func estimateMessageTokens(message Message) int {
	tokens := messageOverheadTokens + EstimateTokens(message.Role) + EstimateTokens(message.Content) + EstimateTokens(message.Refusal) + EstimateTokens(message.ToolCallID)
	if len(message.ToolCalls) > 0 {
		encoded, _ := json.Marshal(message.ToolCalls)
		tokens += EstimateTokens(string(encoded))
	}
	if message.ReasoningContent != nil {
		tokens += EstimateTokens(*message.ReasoningContent)
	}
	return tokens
}

func messageContentBytes(message Message) int {
	bytes := len(message.Content) + len(message.Refusal)
	if message.ReasoningContent != nil {
		bytes += len(*message.ReasoningContent)
	}
	return bytes
}

func EstimateTokens(value string) int {
	return contextbudget.EstimateTokens(value)
}

func appendCandidateEntries(entries []domain.ContextManifestEntry, items []candidate) []domain.ContextManifestEntry {
	for _, item := range items {
		entries = append(entries, item.entry)
	}
	return entries
}

func cloneMessages(messages []Message) []Message {
	items := make([]Message, len(messages))
	copy(items, messages)
	for index := range items {
		items[index].ToolCalls = slices.Clone(items[index].ToolCalls)
		if items[index].ReasoningContent != nil {
			value := *items[index].ReasoningContent
			items[index].ReasoningContent = &value
		}
	}
	return items
}

func newID(prefix string) string {
	var random [8]byte
	if _, err := rand.Read(random[:]); err == nil {
		return prefix + "_" + hex.EncodeToString(random[:])
	}
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}
