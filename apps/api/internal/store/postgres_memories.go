package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

func (s *PostgresStore) CreateMemoryCandidate(candidate domain.MemoryCandidate) (domain.MemoryCandidate, bool, error) {
	var err error
	candidate, err = NormalizeMemoryCandidate(candidate)
	if err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	tx, err := s.beginMemoryWrite()
	if err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	defer tx.Rollback()
	var withdrawn bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_changes WHERE source_message_id=$1 AND workspace_id=$2)`, candidate.SourceMessageID, candidate.WorkspaceID).Scan(&withdrawn); err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	if withdrawn {
		candidate = SuppressMemoryCandidate(candidate)
	}
	result, err := tx.Exec(`
		INSERT INTO memory_candidates (
			id, conversation_id, run_id, source_message_id, source_role, kind, content,
			status, extraction_reason, policy_reason, confidence, created_at, workspace_id
		) VALUES ($1,NULLIF($2,''),NULLIF($3,''),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (id) DO NOTHING`,
		candidate.ID, candidate.ConversationID, candidate.RunID, candidate.SourceMessageID,
		candidate.SourceRole, candidate.Kind, candidate.Content, string(candidate.Status),
		candidate.ExtractionReason, candidate.PolicyReason, candidate.Confidence, candidate.CreatedAt, candidate.WorkspaceID)
	if err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	if rows == 1 {
		return candidate, true, tx.Commit()
	}
	existing, err := scanMemoryCandidate(tx.QueryRow(`
		SELECT id,conversation_id,run_id,source_message_id,source_role,kind,content,status,
			extraction_reason,policy_reason,confidence,created_at,workspace_id
		FROM memory_candidates WHERE id=$1`, candidate.ID))
	if err != nil {
		return domain.MemoryCandidate{}, false, err
	}
	if existing.WorkspaceID != candidate.WorkspaceID {
		return domain.MemoryCandidate{}, false, ErrMemoryConflict
	}
	return existing, false, tx.Commit()
}

func (s *PostgresStore) ListMemoryCandidates(conversationID string) ([]domain.MemoryCandidate, error) {
	query := `SELECT id,conversation_id,run_id,source_message_id,source_role,kind,content,status,
		extraction_reason,policy_reason,confidence,created_at,workspace_id FROM memory_candidates`
	args := []any{}
	if strings.TrimSpace(conversationID) != "" {
		query += " WHERE conversation_id=$1"
		args = append(args, conversationID)
	}
	query += " ORDER BY created_at,id"
	return queryRows(s.db, scanMemoryCandidate, query, args...)
}

func (s *PostgresStore) CreateMemory(memory domain.Memory, embedding domain.MemoryEmbedding) (domain.Memory, error) {
	return s.createMemory(memory, embedding, false)
}

// CreateCuratedMemory may reuse a scope-identical active record without changing its provenance.
func (s *PostgresStore) CreateCuratedMemory(memory domain.Memory, embedding domain.MemoryEmbedding) (domain.Memory, error) {
	return s.createMemory(memory, embedding, true)
}

func (s *PostgresStore) createMemory(memory domain.Memory, embedding domain.MemoryEmbedding, curated bool) (domain.Memory, error) {
	now := time.Now().UTC()
	memory.WorkspaceID = NormalizeWorkspaceID(memory.WorkspaceID)
	memory.ID = strings.TrimSpace(memory.ID)
	if memory.ID == "" {
		memory.ID = NewID("mem")
	}
	memory.Kind = strings.TrimSpace(memory.Kind)
	if memory.Kind == "" {
		return domain.Memory{}, errors.New("memory kind is required")
	}
	memory.Content = strings.TrimSpace(memory.Content)
	if memory.Content == "" {
		return domain.Memory{}, errors.New("memory content is required")
	}
	if memory.Metadata == nil {
		memory.Metadata = map[string]any{}
	}
	if memory.CreatedAt.IsZero() {
		memory.CreatedAt = now
	}
	memory.UpdatedAt = now
	memory.Version, memory.DeletedAt = 1, nil
	embedding.MemoryID = memory.ID
	if embedding.Provider == "" {
		embedding.Provider = "local"
	}
	if embedding.Model == "" {
		embedding.Model = "local_hash"
	}
	if embedding.Dimensions == 0 {
		embedding.Dimensions = len(embedding.Embedding)
	}
	if embedding.CreatedAt.IsZero() {
		embedding.CreatedAt = now
	}
	if len(embedding.Embedding) != 1536 {
		return domain.Memory{}, fmt.Errorf("memory embedding dimensions must be 1536, got %d", len(embedding.Embedding))
	}
	metadataJSON, err := json.Marshal(memory.Metadata)
	if err != nil {
		return domain.Memory{}, err
	}

	tx, err := s.beginMemoryWrite()
	if err != nil {
		return domain.Memory{}, err
	}
	defer tx.Rollback()
	if memory.SourceMessageID != "" {
		var withdrawn bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_changes WHERE source_message_id=$1 AND workspace_id=$2)`, memory.SourceMessageID, memory.WorkspaceID).Scan(&withdrawn); err != nil {
			return domain.Memory{}, err
		}
		if withdrawn {
			return domain.Memory{}, ErrMemoryConflict
		}
	}
	existing, err := scanMemory(tx.QueryRow(`SELECT `+memoryColumns+` FROM memories m WHERE id=$1`, memory.ID))
	if err == nil {
		if !SameMemoryCreate(existing, memory) {
			return domain.Memory{}, ErrMemoryConflict
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.Memory{}, err
	}

	if curated {
		existing, err = scanMemory(tx.QueryRow(`SELECT `+memoryColumns+` FROM memories m
			WHERE workspace_id=$1 AND user_id IS NOT DISTINCT FROM $2 AND project_id IS NOT DISTINCT FROM $3
			  AND kind=$4 AND content COLLATE "C"=$5 AND deleted_at IS NULL
			ORDER BY created_at,id LIMIT 1`, memory.WorkspaceID, nullString(memory.UserID), nullString(memory.ProjectID), memory.Kind, memory.Content))
		if err == nil {
			return existing, tx.Commit()
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.Memory{}, err
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO memories (id, workspace_id, user_id, project_id, conversation_id, run_id, source_message_id, kind, content, metadata, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		memory.ID, nullString(memory.WorkspaceID), nullString(memory.UserID), nullString(memory.ProjectID), nullString(memory.ConversationID), nullString(memory.RunID), nullString(memory.SourceMessageID), memory.Kind, memory.Content, metadataJSON, memory.CreatedAt, memory.UpdatedAt); err != nil {
		return domain.Memory{}, err
	}

	if _, err := tx.Exec(`
		INSERT INTO memory_embeddings (memory_id, provider, model, dimensions, embedding, created_at)
		VALUES ($1, $2, $3, $4, $5::vector, $6)`,
		embedding.MemoryID, embedding.Provider, embedding.Model, embedding.Dimensions, vectorLiteral(embedding.Embedding), embedding.CreatedAt); err != nil {
		return domain.Memory{}, err
	}
	return memory, tx.Commit()
}

func (s *PostgresStore) SearchMemories(search domain.MemorySearch) ([]domain.RetrievedMemory, error) {
	search.WorkspaceID = NormalizeWorkspaceID(search.WorkspaceID)
	if len(search.Embedding) != 1536 {
		return nil, fmt.Errorf("memory search embedding dimensions must be 1536, got %d", len(search.Embedding))
	}
	limit := search.Limit
	if limit <= 0 {
		limit = 5
	} else if limit > 20 {
		limit = 20
	}

	args := []any{vectorLiteral(search.Embedding), limit, search.WorkspaceID}
	conditions := []string{"m.deleted_at IS NULL", "m.workspace_id = $3"}
	filter := func(column, value string) {
		if strings.TrimSpace(value) != "" {
			args = append(args, value)
			conditions = append(conditions, fmt.Sprintf("%s = $%d", column, len(args)))
		}
	}
	filter("m.user_id", search.UserID)
	filter("m.project_id", search.ProjectID)
	filter("e.provider", search.EmbeddingProvider)
	filter("e.model", search.EmbeddingModel)
	if search.MinSimilarity > 0 {
		args = append(args, 1-search.MinSimilarity)
		conditions = append(conditions, fmt.Sprintf("(e.embedding <=> $1::vector) <= $%d", len(args)))
	}
	if search.RequiredContentPattern != "" {
		args = append(args, search.RequiredContentPattern)
		conditions = append(conditions, fmt.Sprintf("lower(m.content) ~ $%d", len(args)))
	}
	for key, value := range search.Metadata {
		args = append(args, key, value)
		conditions = append(conditions, fmt.Sprintf("m.metadata ->> $%d = $%d", len(args)-1, len(args)))
	}

	query := `
		SELECT
			` + memoryColumns + `,
			1 - (e.embedding <=> $1::vector) AS similarity,
			0.05 / (1 + GREATEST(EXTRACT(EPOCH FROM (now() - m.created_at)) / 86400, 0) / 30) AS recency_boost,
			(1 - (e.embedding <=> $1::vector)) + (0.05 / (1 + GREATEST(EXTRACT(EPOCH FROM (now() - m.created_at)) / 86400, 0) / 30)) AS score
		FROM memories m
		JOIN memory_embeddings e ON e.memory_id = m.id
		WHERE ` + strings.Join(conditions, " AND ") + `
		ORDER BY score DESC
		LIMIT $2`
	return queryRows(s.db, scanRetrievedMemory, query, args...)
}

func scanRetrievedMemory(row scanner) (domain.RetrievedMemory, error) {
	var item domain.RetrievedMemory
	memory, err := scanMemory(row, &item.Similarity, &item.RecencyBoost, &item.Score)
	if err != nil {
		return domain.RetrievedMemory{}, err
	}
	item.Memory = memory
	return item, nil
}

func scanMemoryCandidate(row scanner) (domain.MemoryCandidate, error) {
	var item domain.MemoryCandidate
	var conversationID sql.NullString
	var runID sql.NullString
	var status string
	if err := row.Scan(
		&item.ID, &conversationID, &runID, &item.SourceMessageID, &item.SourceRole,
		&item.Kind, &item.Content, &status, &item.ExtractionReason, &item.PolicyReason, &item.Confidence, &item.CreatedAt,
		&item.WorkspaceID,
	); err != nil {
		return domain.MemoryCandidate{}, err
	}
	item.ConversationID = conversationID.String
	item.RunID = runID.String
	item.Status = domain.MemoryCandidateStatus(status)
	return item, nil
}

const memoryColumns = `m.id, m.workspace_id, m.user_id, m.project_id, m.conversation_id, m.run_id, m.source_message_id,
	m.kind, m.content, m.metadata, m.created_at, m.updated_at, m.version, m.deleted_at`

func scanMemory(row scanner, scores ...any) (domain.Memory, error) {
	var item domain.Memory
	var metadataJSON []byte
	var workspaceID, userID, projectID, conversationID, runID, sourceMessageID sql.NullString
	columns := []any{
		&item.ID, &workspaceID, &userID, &projectID, &conversationID, &runID,
		&sourceMessageID, &item.Kind, &item.Content, &metadataJSON, &item.CreatedAt, &item.UpdatedAt,
		&item.Version, &item.DeletedAt,
	}
	if err := row.Scan(append(columns, scores...)...); err != nil {
		return domain.Memory{}, err
	}
	item.WorkspaceID = workspaceID.String
	item.UserID = userID.String
	item.ProjectID = projectID.String
	item.ConversationID = conversationID.String
	item.RunID = runID.String
	item.SourceMessageID = sourceMessageID.String
	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &item.Metadata); err != nil {
			return domain.Memory{}, err
		}
	}
	if item.Metadata == nil {
		item.Metadata = map[string]any{}
	}
	return item, nil
}
