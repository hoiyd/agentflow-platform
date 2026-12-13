package agent

import (
	"context"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/event"
	"agentflow-platform/apps/api/internal/failure"
	memorypkg "agentflow-platform/apps/api/internal/memory"
	"agentflow-platform/apps/api/internal/rag"
	"agentflow-platform/apps/api/internal/rag/eligibility"
)

type retrievalQuerySource string

const (
	retrievalQuerySourceUserInput          retrievalQuerySource = "user_input"
	retrievalQuerySourceBoundedSubquestion retrievalQuerySource = "bounded_subquestion"
)

type retrievalQuery struct {
	Text    string
	Source  retrievalQuerySource
	StageID string
}

func userInputRetrievalQuery(text string) retrievalQuery {
	return retrievalQuery{Text: text, Source: retrievalQuerySourceUserInput}
}

func (q retrievalQuery) normalize() (retrievalQuery, string) {
	q.Text = strings.TrimSpace(q.Text)
	q.StageID = strings.TrimSpace(q.StageID)
	if q.Text == "" {
		return q, "empty_query"
	}
	switch q.Source {
	case retrievalQuerySourceUserInput, retrievalQuerySourceBoundedSubquestion:
		return q, ""
	case "":
		return q, "query_source_required"
	default:
		return q, "unsupported_query_source"
	}
}

func (r *Runtime) retrieveContext(ctx context.Context, runID string, query retrievalQuery, memoryEnabled bool, retrievalEnabled bool, metadata map[string]any) ([]domain.RetrievedMemory, []domain.RetrievedDocumentChunk) {
	conversationID := ""
	workspaceID := ""
	if run, ok, _ := r.store.GetRun(runID); ok {
		conversationID = run.ConversationID
		workspaceID = run.WorkspaceID
	}
	query, skipReason := query.normalize()
	queryPayload := map[string]any{
		"query":        truncateRuntimeText(query.Text, 1200),
		"query_source": string(query.Source),
	}
	r.publishRetrievalEvent(ctx, domain.EventRetrievalStarted, runID, conversationID, query.StageID, queryPayload)
	embeddingQuery := rag.EmbeddingQuery(query.Text)
	payload := map[string]any{}
	for key, value := range metadata {
		payload[key] = value
	}
	payload["workspace_id"] = workspaceID
	var filter *domain.MetadataFilter
	if retrievalEnabled {
		snapshot, snapshotErr := r.snapshotForRun(runID)
		if snapshotErr == nil {
			filter, snapshotErr = eligibility.FrozenFilter(snapshot)
			if snapshot.KnowledgeScope != nil {
				payload["knowledge_scope"] = snapshot.KnowledgeScope
			}
		}
		if snapshotErr != nil {
			payload["rag_error"] = snapshotErr.Error()
			r.publishRetrievalEvent(ctx, domain.EventRetrievalFailed, runID, conversationID, query.StageID, failure.Merge(payload, snapshotErr))
			return nil, nil
		}
	}
	payload["query"] = truncateRuntimeText(query.Text, 1200)
	payload["query_source"] = string(query.Source)
	payload["embedding_query_chars"] = len(embeddingQuery)
	payload["embedding_query_original_chars"] = len(query.Text)
	payload["embedding_query_truncated"] = len(embeddingQuery) < len(query.Text)
	if skipReason != "" {
		payload["query_skipped"] = true
		payload["query_skip_reason"] = skipReason
		payload["memory_count"] = 0
		payload["chunk_count"] = 0
		payload["matched_chunk_count"] = 0
		r.publishRetrievalEvent(ctx, domain.EventRetrievalCompleted, runID, conversationID, query.StageID, payload)
		return nil, nil
	}
	if !memoryEnabled && !retrievalEnabled {
		payload["memory_count"] = 0
		payload["chunk_count"] = 0
		r.publishRetrievalEvent(ctx, domain.EventRetrievalCompleted, runID, conversationID, query.StageID, payload)
		return nil, nil
	}
	client, err := r.embeddingClientForRun(runID)
	if err != nil {
		payload["error"] = err.Error()
		r.publishRetrievalEvent(ctx, domain.EventRetrievalFailed, runID, conversationID, query.StageID, failure.Merge(payload, err))
		return nil, nil
	}
	embedding, err := rag.EmbedQuery(ctx, query.Text, func(ctx context.Context, query string) (rag.Embedding, error) {
		result, embedErr := client.EmbedText(ctx, query)
		return rag.Embedding{
			Vector:     result.Vector,
			Provider:   result.Provider,
			Model:      result.Model,
			Dimensions: result.Dimensions,
			Estimated:  result.Estimated,
		}, embedErr
	})
	if err != nil {
		payload["error"] = err.Error()
		r.publishRetrievalEvent(ctx, domain.EventRetrievalFailed, runID, conversationID, query.StageID, failure.Merge(payload, err))
		return nil, nil
	}
	payload["embedding_provider"] = embedding.Provider
	payload["embedding_model"] = embedding.Model
	payload["embedding_dimensions"] = embedding.Dimensions
	payload["embedding_estimated"] = embedding.Estimated
	var memories []domain.RetrievedMemory
	if memoryEnabled {
		var recallErr error
		if r.memoryRecall == nil {
			recallErr = memorypkg.ErrProviderNotInitialized
		} else {
			memories, recallErr = r.memoryRecall.RecallForContext(ctx, domain.MemorySearch{
				WorkspaceID:       workspaceID,
				Query:             query.Text,
				Embedding:         embedding.Vector,
				EmbeddingProvider: embedding.Provider,
				EmbeddingModel:    embedding.Model,
				Limit:             5,
			})
		}
		if recallErr != nil {
			payload["memory_error"] = recallErr.Error()
			memories = nil
			memoryPayload := map[string]any{
				"workspace_id": workspaceID,
				"query":        truncateRuntimeText(query.Text, 1200),
				"query_source": string(query.Source),
				"error":        recallErr.Error(),
			}
			_ = r.runEventSink().Publish(ctx, domain.RunEvent{
				Type:           domain.EventMemoryRecallFailed,
				RunID:          runID,
				ConversationID: conversationID,
				StageID:        query.StageID,
				Payload:        failure.Merge(memoryPayload, recallErr),
			})
		} else if len(memories) == 0 {
			payload["memory_no_match"] = true
		}
	}
	var chunks []domain.RetrievedDocumentChunk
	var matchedChunks []domain.RetrievedDocumentChunk
	if retrievalEnabled {
		if r.knowledgeRetriever == nil {
			payload["rag_error"] = "knowledge retriever is not configured"
		} else {
			knowledgeContextMaxTokens := r.contextAssemblyConfig.KnowledgeMaxTokens
			if snapshot, snapshotErr := r.snapshotForRun(runID); snapshotErr == nil {
				knowledgeContextMaxTokens = snapshot.ContextAssembly.KnowledgeMaxTokens
			}
			response, searchErr := r.knowledgeRetriever.Search(ctx, domain.DocumentSearch{
				WorkspaceID:               workspaceID,
				MetadataFilter:            filter,
				Query:                     query.Text,
				Limit:                     5,
				KnowledgeContextMaxTokens: knowledgeContextMaxTokens,
			}, 5, embedding)
			if searchErr != nil {
				payload["rag_error"] = searchErr.Error()
			} else {
				matchedChunks = response.Items
				if response.ContextItems != nil {
					chunks = response.ContextItems
				} else {
					chunks = response.Items
				}
				payload["fusion"] = response.Fusion
				payload["reranker"] = response.Reranker
				payload["relevance_gate"] = response.RelevanceGate
				payload["relevance_decisions"] = response.RelevanceDecisions
				runEvents, sourceErr := r.store.ListRunEvents(runID)
				if sourceErr != nil {
					payload["rag_error"] = sourceErr.Error()
					chunks = nil
				} else {
					var sources []domain.RAGCitation
					chunks, sources = rag.AssignRunCitationSources(chunks, rag.RunCitationReservations(runEvents))
					payload["citation_sources"] = sources
				}
				payload["knowledge_security"] = response.Security
				if response.ContextSelection.Version != "" {
					payload["context_selection"] = response.ContextSelection
				}
				payload["rag_no_match"] = response.NoMatch
				if response.Reason != "" {
					payload["rag_no_match_reason"] = response.Reason
				}
			}
		}
	}
	payload["memory_count"] = len(memories)
	payload["chunk_count"] = len(chunks)
	payload["matched_chunk_count"] = len(matchedChunks)
	event.RuntimeRetrieval.AddTo(payload, memories, chunks)
	if len(matchedChunks) > 0 {
		payload["matched_chunks"] = event.RuntimeRetrieval.Chunks(matchedChunks)
	}
	r.publishRetrievalEvent(ctx, domain.EventRetrievalCompleted, runID, conversationID, query.StageID, payload)
	return memories, chunks
}

func (r *Runtime) publishRetrievalEvent(ctx context.Context, eventType domain.RunEventType, runID, conversationID, stageID string, payload map[string]any) {
	_ = r.runEventSink().Publish(ctx, domain.RunEvent{
		Type: eventType, RunID: runID, ConversationID: conversationID, StageID: stageID, Payload: payload,
	})
}

func truncateRuntimeText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit] + "...[truncated]"
}
