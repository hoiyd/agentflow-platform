package store

import (
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/rag/eligibility"
	"errors"
	"fmt"
	"strings"
)

func (s *PostgresStore) ListDocumentContextChunks(search domain.DocumentContextSearch) ([]domain.RetrievedDocumentChunk, error) {
	predicate, err := eligibility.Compile(search.MetadataFilter)
	if err != nil {
		return nil, err
	}
	search.WorkspaceID = NormalizeWorkspaceID(search.WorkspaceID)
	documentID := strings.TrimSpace(search.DocumentID)
	if documentID == "" {
		return nil, errors.New("document context search document ID is required")
	}

	args := []any{documentID}
	conditions := []string{"d.id = $1"}
	args = append(args, search.WorkspaceID)
	conditions = append(conditions, fmt.Sprintf("d.workspace_id = $%d", len(args)))
	conditions = append(conditions, predicate.SQL(&args))

	contextConditions := make([]string, 0, 2)
	if parentID := strings.TrimSpace(search.ParentID); parentID != "" {
		args = append(args, parentID)
		contextConditions = append(contextConditions, fmt.Sprintf("c.parent_id = $%d", len(args)))
	}
	if search.NeighborWindow > 0 {
		args = append(args, search.ChunkIndex-search.NeighborWindow, search.ChunkIndex+search.NeighborWindow)
		contextConditions = append(contextConditions, fmt.Sprintf("c.chunk_index BETWEEN $%d AND $%d", len(args)-1, len(args)))
	}
	if len(contextConditions) == 0 {
		return []domain.RetrievedDocumentChunk{}, nil
	}
	conditions = append(conditions, "("+strings.Join(contextConditions, " OR ")+")")
	args = append(args, search.ChunkIndex)
	centerPlaceholder := len(args)

	query := `
		SELECT ` + retrievedDocumentChunkColumns + `,
			0::double precision AS similarity,
			0::double precision AS recency_boost,
			0::double precision AS score
		FROM document_chunks c
		JOIN documents d ON d.id = c.document_id
		WHERE ` + strings.Join(conditions, " AND ") + `
		ORDER BY ABS(c.chunk_index - $` + fmt.Sprint(centerPlaceholder) + `), c.chunk_index, c.id`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	return collectRows(rows, scanRetrievedDocumentChunk)
}
