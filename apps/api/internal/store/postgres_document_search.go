package store

import (
	"errors"
	"fmt"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/rag/eligibility"
)

const chunkRecencyBoost = `(0.03 / (1 + GREATEST(EXTRACT(EPOCH FROM (now() - c.created_at)) / 86400, 0) / 30))`

func documentSearchLimit(limit int) int {
	if limit <= 0 {
		return 5
	}
	return min(limit, 20)
}

func (s *PostgresStore) SearchDocumentChunks(search domain.DocumentSearch) ([]domain.RetrievedDocumentChunk, error) {
	predicate, err := eligibility.Compile(search.MetadataFilter)
	if err != nil {
		return nil, err
	}
	if len(search.Embedding) != 1536 {
		return nil, fmt.Errorf("document search embedding dimensions must be 1536, got %d", len(search.Embedding))
	}
	args := []any{vectorLiteral(search.Embedding), documentSearchLimit(search.Limit), NormalizeWorkspaceID(search.WorkspaceID)}
	conditions := []string{"d.workspace_id = $3"}
	if strings.TrimSpace(search.EmbeddingProvider) != "" {
		args = append(args, search.EmbeddingProvider)
		conditions = append(conditions, fmt.Sprintf("e.provider = $%d", len(args)))
	}
	if strings.TrimSpace(search.EmbeddingModel) != "" {
		args = append(args, search.EmbeddingModel)
		conditions = append(conditions, fmt.Sprintf("e.model = $%d", len(args)))
	}
	conditions = append(conditions, predicate.SQL(&args))
	if search.MinSimilarity > 0 {
		args = append(args, search.MinSimilarity)
		conditions = append(conditions, fmt.Sprintf("(1 - (e.embedding <=> $1::vector)) >= $%d", len(args)))
	}
	query := `
		SELECT ` + retrievedDocumentChunkColumns + `,
			1 - (e.embedding <=> $1::vector) AS similarity,
			` + chunkRecencyBoost + ` AS recency_boost,
			(1 - (e.embedding <=> $1::vector)) + ` + chunkRecencyBoost + ` AS score
		FROM document_chunks c
		JOIN documents d ON d.id = c.document_id
		JOIN document_chunk_embeddings e ON e.chunk_id = c.id
		WHERE ` + strings.Join(conditions, " AND ") + `
		ORDER BY score DESC
		LIMIT $2`
	return queryRows(s.db, scanRetrievedDocumentChunk, query, args...)
}

func (s *PostgresStore) SearchDocumentChunksLexical(search domain.DocumentSearch) ([]domain.RetrievedDocumentChunk, error) {
	predicate, err := eligibility.Compile(search.MetadataFilter)
	if err != nil {
		return nil, err
	}
	queryText := strings.TrimSpace(search.Query)
	if queryText == "" {
		return nil, errors.New("document lexical search query is required")
	}
	args := []any{queryText, strings.Join(search.LexicalTerms, " | "), documentSearchLimit(search.Limit), NormalizeWorkspaceID(search.WorkspaceID)}
	lexicalMatch := `(
		POSITION(lower($1) IN lower(c.content)) > 0 OR
		POSITION(lower($1) IN lower(d.title)) > 0 OR
		POSITION(lower($1) IN lower(COALESCE(d.source_uri, ''))) > 0 OR
		($2 <> '' AND (c.lexical_vector @@ to_tsquery('simple', $2) OR d.lexical_vector @@ to_tsquery('simple', $2)))
	)`
	scope := predicate.SQL(&args)

	lexicalScore := `LEAST(1.0, (
		CASE WHEN POSITION(lower($1) IN lower(c.content)) > 0 OR POSITION(lower($1) IN lower(d.title)) > 0 OR POSITION(lower($1) IN lower(COALESCE(d.source_uri, ''))) > 0 THEN 1.0 ELSE 0.0 END +
		CASE WHEN $2 <> '' THEN 4.0 * (ts_rank_cd(c.lexical_vector, to_tsquery('simple', $2)) + ts_rank_cd(d.lexical_vector, to_tsquery('simple', $2))) ELSE 0.0 END
	))`
	query := `
		SELECT ` + retrievedDocumentChunkColumns + `,
			0::double precision AS similarity,
			` + chunkRecencyBoost + ` AS recency_boost,
			` + lexicalScore + ` + ` + chunkRecencyBoost + ` AS score
		FROM document_chunks c
		JOIN documents d ON d.id = c.document_id
		WHERE ` + lexicalMatch + ` AND d.workspace_id = $4 AND ` + scope + `
		ORDER BY ` + lexicalScore + ` DESC, c.created_at DESC
		LIMIT $3`
	return queryRows(s.db, func(row scanner) (domain.RetrievedDocumentChunk, error) {
		item, err := scanRetrievedDocumentChunk(row)
		item.LexicalScore = max(0, item.Score-item.RecencyBoost)
		return item, err
	}, query, args...)
}
