package store

import (
	"bytes"
	"database/sql"
	"encoding/json"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/rag/eligibility"
)

const documentColumns = `d.id, d.workspace_id, d.source_key, d.title, d.version, d.content_hash,
	d.chunker_version, d.embedding_provider, d.embedding_model, d.embedding_dimensions,
	d.source_type, d.source_uri, d.mime_type, d.metadata, d.created_at, d.updated_at, d.metadata_schema_version, d.lifecycle`

const documentChunkColumns = `c.id, c.document_id, c.parent_id, c.section_path, c.start_offset, c.end_offset,
	c.document_version, c.content_hash, c.chunk_index, c.content, c.token_count, c.metadata, c.created_at`

const retrievedDocumentChunkColumns = documentColumns + ", " + documentChunkColumns

type documentRow struct {
	domain.Document
	workspace, uri, mime sql.NullString
	metadata, lifecycle  []byte
}

func (d *documentRow) fields() []any {
	return []any{&d.ID, &d.workspace, &d.SourceKey, &d.Title, &d.Version, &d.ContentHash,
		&d.IndexIdentity.ChunkerVersion, &d.IndexIdentity.EmbeddingProvider, &d.IndexIdentity.EmbeddingModel, &d.IndexIdentity.EmbeddingDimensions,
		&d.SourceType, &d.uri, &d.mime, &d.metadata, &d.CreatedAt, &d.UpdatedAt, &d.MetadataSchemaVersion, &d.lifecycle}
}

func (d *documentRow) finish() error {
	d.WorkspaceID, d.SourceURI, d.MimeType = d.workspace.String, d.uri.String, d.mime.String
	d.CreatedAt, d.UpdatedAt = d.CreatedAt.UTC(), d.UpdatedAt.UTC()
	var err error
	d.Lifecycle, err = eligibility.DecodeLifecycle(d.lifecycle)
	return err
}

type documentChunkRow struct {
	domain.DocumentChunk
	metadata, sectionPath []byte
}

func (c *documentChunkRow) fields() []any {
	return []any{&c.ID, &c.DocumentID, &c.ParentID, &c.sectionPath, &c.StartOffset, &c.EndOffset,
		&c.DocumentVersion, &c.ContentHash, &c.ChunkIndex, &c.Content, &c.TokenCount, &c.metadata, &c.CreatedAt}
}

func (c *documentChunkRow) finish() error {
	c.CreatedAt = c.CreatedAt.UTC()
	if len(c.sectionPath) > 0 {
		return json.Unmarshal(c.sectionPath, &c.SectionPath)
	}
	return nil
}

func scanDocument(row scanner) (domain.Document, error) {
	var d documentRow
	if err := row.Scan(append(d.fields(), &d.ChunkCount, &d.EmbeddingCount)...); err != nil {
		return domain.Document{}, err
	}
	if err := scanDocumentMetadata(d.metadata, &d.Metadata); err != nil {
		return domain.Document{}, err
	}
	if err := d.finish(); err != nil {
		return domain.Document{}, err
	}
	return d.Document, nil
}

func scanDocumentChunk(row scanner) (domain.DocumentChunk, error) {
	var c documentChunkRow
	if err := row.Scan(c.fields()...); err != nil {
		return domain.DocumentChunk{}, err
	}
	if err := c.finish(); err != nil {
		return domain.DocumentChunk{}, err
	}
	if err := scanDocumentMetadata(c.metadata, &c.Metadata); err != nil {
		return domain.DocumentChunk{}, err
	}
	return c.DocumentChunk, nil
}

func scanRetrievedDocumentChunk(row scanner) (domain.RetrievedDocumentChunk, error) {
	var d documentRow
	var c documentChunkRow
	var item domain.RetrievedDocumentChunk
	fields := append(d.fields(), c.fields()...)
	if err := row.Scan(append(fields, &item.Similarity, &item.RecencyBoost, &item.Score)...); err != nil {
		return domain.RetrievedDocumentChunk{}, err
	}
	if err := scanDocumentMetadata(d.metadata, &d.Metadata); err != nil {
		return domain.RetrievedDocumentChunk{}, err
	}
	if err := scanDocumentMetadata(c.metadata, &c.Metadata); err != nil {
		return domain.RetrievedDocumentChunk{}, err
	}
	if err := c.finish(); err != nil {
		return domain.RetrievedDocumentChunk{}, err
	}
	if err := d.finish(); err != nil {
		return domain.RetrievedDocumentChunk{}, err
	}
	item.Document, item.Chunk = d.Document, c.DocumentChunk
	return item, nil
}

func scanDocumentMetadata(data []byte, target *map[string]any) error {
	if len(data) > 0 {
		if err := decodeDocumentMetadata(data, target); err != nil {
			return err
		}
	}
	if *target == nil {
		*target = map[string]any{}
	}
	return nil
}

func decodeDocumentMetadata(data []byte, target *map[string]any) error {
	// float64 loses integer precision and decimal scale used by SQL ->> filters.
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(target)
}
