package store

import (
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/rag/eligibility"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (s *PostgresStore) CreateDocument(document domain.Document, chunks []domain.DocumentChunk, embeddings []domain.DocumentChunkEmbedding) (domain.Document, error) {
	document, chunks, embeddings, err := PrepareDocumentWrite(document, chunks, embeddings)
	if err != nil {
		return domain.Document{}, err
	}
	metadataJSON, err := json.Marshal(document.Metadata)
	if err != nil {
		return domain.Document{}, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return domain.Document{}, err
	}
	defer tx.Rollback()

	if document.SourceKey != "" {
		if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1), hashtext($2))`, document.WorkspaceID, document.SourceKey); err != nil {
			return domain.Document{}, err
		}
		existing, found, err := getDocumentBySourceTx(tx, document.WorkspaceID, document.SourceKey)
		if err != nil {
			return domain.Document{}, err
		}
		if found {
			// A content rebuild cannot overwrite a concurrent withdrawal. Change
			// lifecycle through its conditional update before replacing the index.
			if existing.Lifecycle != document.Lifecycle {
				return domain.Document{}, ErrDocumentMetadataConflict
			}
			if existing.MetadataSchemaVersion != "" && existing.MetadataSchemaVersion != document.MetadataSchemaVersion {
				return domain.Document{}, ErrDocumentMetadataConflict
			}
			if existing.Version == document.Version && existing.ContentHash != document.ContentHash {
				return domain.Document{}, DocumentVersionConflict(existing, document)
			}
			if SameDocumentIndexInputs(existing, document) && existing.IndexIdentity == document.IndexIdentity {
				if existing.MetadataSchemaVersion != document.MetadataSchemaVersion || !SameDocumentMetadata(existing.Metadata, document.Metadata) || existing.Lifecycle != document.Lifecycle {
					return domain.Document{}, ErrDocumentMetadataConflict
				}
				return existing, nil
			}
			document.CreatedAt = existing.CreatedAt
			BindDocumentID(&document, chunks, embeddings, existing.ID)
			if _, err := tx.Exec(`DELETE FROM documents WHERE id = $1`, existing.ID); err != nil {
				return domain.Document{}, err
			}
		}
	}

	lifecycleJSON, _ := json.Marshal(document.Lifecycle)
	if _, err := tx.Exec(`
		INSERT INTO documents (id, workspace_id, source_key, title, version, content_hash, chunker_version, embedding_provider, embedding_model, embedding_dimensions, source_type, source_uri, mime_type, content, metadata, created_at, updated_at, metadata_schema_version, lifecycle)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)`,
		document.ID, document.WorkspaceID, document.SourceKey, document.Title, document.Version, document.ContentHash,
		document.IndexIdentity.ChunkerVersion, document.IndexIdentity.EmbeddingProvider, document.IndexIdentity.EmbeddingModel, document.IndexIdentity.EmbeddingDimensions,
		document.SourceType, nullString(document.SourceURI), nullString(document.MimeType), document.Content, metadataJSON, document.CreatedAt, document.UpdatedAt, document.MetadataSchemaVersion, lifecycleJSON); err != nil {
		return domain.Document{}, err
	}

	for i := range chunks {
		chunk := chunks[i]
		chunkMetadataJSON, err := json.Marshal(chunk.Metadata)
		if err != nil {
			return domain.Document{}, err
		}
		sectionPathJSON, err := json.Marshal(chunk.SectionPath)
		if err != nil {
			return domain.Document{}, err
		}
		if _, err := tx.Exec(`
			INSERT INTO document_chunks (id, document_id, parent_id, section_path, start_offset, end_offset, document_version, content_hash, chunk_index, content, token_count, metadata, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			chunk.ID, chunk.DocumentID, chunk.ParentID, sectionPathJSON, chunk.StartOffset, chunk.EndOffset, chunk.DocumentVersion, chunk.ContentHash, chunk.ChunkIndex, chunk.Content, chunk.TokenCount, chunkMetadataJSON, chunk.CreatedAt); err != nil {
			return domain.Document{}, err
		}

		embedding := embeddings[i]
		if len(embedding.Embedding) != 1536 {
			return domain.Document{}, fmt.Errorf("document chunk embedding dimensions must be 1536, got %d", len(embedding.Embedding))
		}
		if _, err := tx.Exec(`
			INSERT INTO document_chunk_embeddings (chunk_id, provider, model, dimensions, embedding, created_at)
			VALUES ($1, $2, $3, $4, $5::vector, $6)`,
			embedding.ChunkID, embedding.Provider, embedding.Model, embedding.Dimensions, vectorLiteral(embedding.Embedding), embedding.CreatedAt); err != nil {
			return domain.Document{}, err
		}
	}

	return document, tx.Commit()
}

func getDocumentBySourceTx(tx *sql.Tx, workspaceID, sourceKey string) (domain.Document, bool, error) {
	var id string
	if err := tx.QueryRow(`SELECT id FROM documents WHERE workspace_id=$1 AND source_key=$2 FOR UPDATE`, workspaceID, sourceKey).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Document{}, false, nil
		}
		return domain.Document{}, false, err
	}
	return getDocumentBySource(tx, workspaceID, sourceKey)
}

type documentQueryer interface{ QueryRow(string, ...any) *sql.Row }

const documentSelect = `SELECT ` + documentColumns + `, COUNT(DISTINCT c.id), COUNT(e.chunk_id)
	FROM documents d
	LEFT JOIN document_chunks c ON c.document_id = d.id
	LEFT JOIN document_chunk_embeddings e ON e.chunk_id = c.id`

func getDocumentBySource(db documentQueryer, workspaceID, sourceKey string) (domain.Document, bool, error) {
	return optionalRow(scanDocument(db.QueryRow(documentSelect+`
		WHERE d.workspace_id = $1 AND d.source_key = $2 GROUP BY d.id`, workspaceID, sourceKey)))
}

func (s *PostgresStore) ListDocumentsByWorkspace(workspaceID string) ([]domain.Document, error) {
	return queryRows(s.db, scanDocument, documentSelect+`
		WHERE d.workspace_id = $1 GROUP BY d.id ORDER BY d.created_at DESC`, NormalizeWorkspaceID(workspaceID))
}

func (s *PostgresStore) ListDocumentIndexIdentities(workspaceID string) ([]domain.DocumentIndexIdentity, error) {
	predicate, _ := eligibility.Compile(nil)
	args := []any{NormalizeWorkspaceID(workspaceID)}
	where := predicate.SQL(&args)
	return queryRows(s.db, func(row scanner) (domain.DocumentIndexIdentity, error) {
		var identity domain.DocumentIndexIdentity
		err := row.Scan(&identity.ChunkerVersion, &identity.EmbeddingProvider, &identity.EmbeddingModel, &identity.EmbeddingDimensions)
		return identity, err
	}, `SELECT DISTINCT chunker_version, embedding_provider, embedding_model, embedding_dimensions
		FROM documents d WHERE workspace_id = $1 AND `+where, args...)
}

func (s *PostgresStore) GetDocumentInWorkspace(workspaceID string, id string) (domain.Document, []domain.DocumentChunk, bool, error) {
	row := s.db.QueryRow(documentSelect+`
		WHERE d.id = $1 AND d.workspace_id = $2 GROUP BY d.id`, strings.TrimSpace(id), NormalizeWorkspaceID(workspaceID))
	document, err := scanDocument(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Document{}, nil, false, nil
	}
	if err != nil {
		return domain.Document{}, nil, false, err
	}

	chunks, err := queryRows(s.db, scanDocumentChunk, `
		SELECT `+documentChunkColumns+`
		FROM document_chunks c
		JOIN documents d ON d.id = c.document_id
		WHERE c.document_id = $1 AND d.workspace_id = $2
		ORDER BY c.chunk_index ASC`, document.ID, document.WorkspaceID)
	if chunks == nil && err != nil {
		return domain.Document{}, nil, false, err
	}
	return document, chunks, true, err
}

func (s *PostgresStore) DeleteDocumentInWorkspace(workspaceID string, id string) error {
	result, err := s.db.Exec(`DELETE FROM documents WHERE id = $1 AND workspace_id = $2`, strings.TrimSpace(id), NormalizeWorkspaceID(workspaceID))
	if err != nil {
		return err
	}
	if deleted, affectedErr := result.RowsAffected(); affectedErr == nil && deleted == 0 {
		return ErrNotFound("document")
	}
	return nil
}
