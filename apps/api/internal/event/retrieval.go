package event

import (
	"strings"

	"agentflow-platform/apps/api/internal/domain"
)

// Runtime traces carry citation provenance. Chat traces instead carry
// recency and memory origin, and have a shorter truncation marker.
type RetrievalView int

const (
	RuntimeRetrieval RetrievalView = iota
	ChatRetrieval
)

func (view RetrievalView) AddTo(payload map[string]any, memories []domain.RetrievedMemory, chunks []domain.RetrievedDocumentChunk) {
	if len(memories) > 0 {
		payload["retrieved_memories"] = view.Memories(memories)
	}
	if len(chunks) > 0 {
		payload["retrieved_chunks"] = view.Chunks(chunks)
	}
}

func (view RetrievalView) Memories(memories []domain.RetrievedMemory) []map[string]any {
	items := make([]map[string]any, len(memories))
	for i, match := range memories {
		memory := match.Memory
		item := map[string]any{
			"id": memory.ID, "kind": memory.Kind, "content": view.preview(memory.Content, 1200),
			"metadata": memory.Metadata, "similarity": match.Similarity, "score": match.Score,
		}
		if view == ChatRetrieval {
			item["recency_boost"] = match.RecencyBoost
			item["conversation_id"], item["run_id"] = memory.ConversationID, memory.RunID
		}
		items[i] = item
	}
	return items
}

func (view RetrievalView) Chunks(chunks []domain.RetrievedDocumentChunk) []map[string]any {
	items := make([]map[string]any, len(chunks))
	for i, match := range chunks {
		chunk := match.Chunk
		item := map[string]any{
			"document_id": match.Document.ID, "document_title": match.Document.Title, "document_version": chunk.DocumentVersion,
			"chunk_id": chunk.ID, "parent_id": chunk.ParentID, "section_path": chunk.SectionPath,
			"start_offset": chunk.StartOffset, "end_offset": chunk.EndOffset, "content_hash": chunk.ContentHash,
			"chunk_index": chunk.ChunkIndex, "content": view.preview(chunk.Content, 1600), "metadata": chunk.Metadata,
			"similarity": match.Similarity, "score": match.Score, "vector_rank": match.VectorRank,
			"lexical_rank": match.LexicalRank, "lexical_score": match.LexicalScore,
			"rrf_score": match.RRFScore, "fusion_rank": match.FusionRank,
			"rerank_rank": match.RerankRank, "rerank_score": match.RerankScore,
		}
		if view == ChatRetrieval {
			item["recency_boost"] = match.RecencyBoost
		} else {
			item["source_id"], item["context_role"] = match.SourceID, match.ContextRole
			item["confidence"], item["filter_reason"] = match.Confidence, match.FilterReason
			item["matched_chunk_id"], item["matched_chunk_ids"] = match.MatchedChunkID, match.MatchedChunkIDs
			item["source_chunk_ids"], item["merged_chunk_count"] = match.SourceChunkIDs, match.MergedChunkCount
		}
		items[i] = item
	}
	return items
}

func (view RetrievalView) preview(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	if view == ChatRetrieval {
		return text[:limit] + "..."
	}
	return text[:limit] + "...[truncated]"
}
