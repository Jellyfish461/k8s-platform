package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s-platform/internal/auth"
)

const knowledgeColumns = `
	e.id, e.type, e.title, e.summary, e.body, e.tags, e.alert_names, e.root_cause_tags,
	coalesce(e.middleware_type, ''), coalesce(e.incident_ref, ''),
	e.scope,
	e.status, e.embedding_status, coalesce(e.embedding_error, ''),
	e.effective_remediation,
	e.created_at, e.updated_at,
	coalesce(u.id::text, ''), coalesce(u.email, ''), coalesce(u.display_name, ''), coalesce(u.role, ''),
	coalesce(u.created_at, statement_timestamp()),
	coalesce((
		SELECT json_agg(rule.id ORDER BY rule.id)
		FROM rules rule
		WHERE rule.kb_refs @> to_jsonb(e.id::text)
	), '[]'::json)
`

func knowledgeFrom(filter KnowledgeFilter, args *[]any, includeQuery bool) (string, error) {
	conditions := make([]string, 0, 8)
	if includeQuery && filter.Query != "" {
		*args = append(*args, "%"+strings.ToLower(strings.TrimSpace(filter.Query))+"%")
		conditions = append(conditions, fmt.Sprintf(`e.search_text ILIKE $%d`, len(*args)))
	}
	if filter.Type != "" {
		*args = append(*args, filter.Type)
		conditions = append(conditions, fmt.Sprintf(`e.type = $%d`, len(*args)))
	}
	if filter.Tag != "" {
		*args = append(*args, filter.Tag)
		conditions = append(conditions, fmt.Sprintf(`e.tags @> to_jsonb(ARRAY[$%d]::text[])`, len(*args)))
	}
	if filter.MiddlewareType != "" {
		*args = append(*args, filter.MiddlewareType)
		conditions = append(conditions, fmt.Sprintf(`e.middleware_type = $%d`, len(*args)))
	}
	if filter.IncidentRef != "" {
		*args = append(*args, filter.IncidentRef)
		conditions = append(conditions, fmt.Sprintf(`e.incident_ref = $%d`, len(*args)))
	}
	if filter.Status != "" {
		*args = append(*args, filter.Status)
		conditions = append(conditions, fmt.Sprintf(`e.status = $%d`, len(*args)))
	}
	if filter.EnforceScope {
		targetID := strings.TrimSpace(filter.TargetID)
		environment := strings.TrimSpace(filter.Environment)
		switch {
		case targetID == "" && environment == "":
			conditions = append(conditions, `e.scope = '{}'::jsonb`)
		case targetID != "" && environment != "":
			*args = append(*args, targetID, environment)
			conditions = append(conditions, fmt.Sprintf(
				`(e.scope = '{}'::jsonb OR e.scope->>'target_id' = $%d OR e.scope->>'environment' = $%d)`,
				len(*args)-1, len(*args),
			))
		case targetID != "":
			*args = append(*args, targetID)
			conditions = append(conditions, fmt.Sprintf(
				`(e.scope = '{}'::jsonb OR e.scope->>'target_id' = $%d)`, len(*args),
			))
		default:
			*args = append(*args, environment)
			conditions = append(conditions, fmt.Sprintf(
				`(e.scope = '{}'::jsonb OR e.scope->>'environment' = $%d)`, len(*args),
			))
		}
	}
	if filter.Role != "" && !auth.Role(filter.Role).CanViewDrafts() {
		*args = append(*args, filter.UserID)
		conditions = append(conditions, fmt.Sprintf(`(e.status = 'published' OR e.created_by = $%d::uuid)`, len(*args)))
	}
	if len(conditions) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conditions, " AND "), nil
}

func (p *Postgres) ListKnowledgeEntries(ctx context.Context, filter KnowledgeFilter) (KnowledgePage, error) {
	args := make([]any, 0, 8)
	conditions, err := knowledgeFrom(filter, &args, true)
	if err != nil {
		return KnowledgePage{}, err
	}
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	args = append(args, pageSize, (page-1)*pageSize)

	query := `
		SELECT ` + knowledgeColumns + `, 0, count(*) OVER()
		FROM knowledge_entries e
		LEFT JOIN users u ON u.id = e.created_by
	` + conditions + `
		ORDER BY e.updated_at DESC, e.id
		LIMIT $%d OFFSET $%d
	`
	rows, err := p.db.QueryContext(ctx, fmt.Sprintf(query, len(args)-1, len(args)), args...)
	if err != nil {
		return KnowledgePage{}, fmt.Errorf("list knowledge entries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanKnowledgePage(rows, page, pageSize)
}

func (p *Postgres) SearchKnowledge(ctx context.Context, filter KnowledgeFilter) (KnowledgePage, error) {
	queryText := strings.ToLower(strings.TrimSpace(filter.Query))
	terms := searchTerms(filter)
	if queryText == "" && len(terms) == 0 && len(filter.Embedding) == 0 {
		return p.ListKnowledgeEntries(ctx, filter)
	}
	args := make([]any, 0, 16)
	conditions, err := knowledgeFrom(filter, &args, false)
	if err != nil {
		return KnowledgePage{}, err
	}
	alerts := normalizeSearchTerms(filter.AlertNames)
	rootCauseTags := normalizeSearchTerms(filter.RootCauseTags)
	middlewareHint := strings.ToLower(strings.TrimSpace(filter.QueryMiddlewareType))
	args = append(args,
		queryText,
		terms,
		alerts,
		rootCauseTags,
		middlewareHint,
		vectorText(filter.Embedding),
	)
	queryIndex := len(args) - 5
	vectorIndex := queryIndex + 5
	queryTerm := fmt.Sprintf("$%d", queryIndex)
	termsTerm := fmt.Sprintf("$%d", queryIndex+1)
	alertsTerm := fmt.Sprintf("$%d", queryIndex+2)
	tagsTerm := fmt.Sprintf("$%d", queryIndex+3)
	hintTerm := fmt.Sprintf("$%d", queryIndex+4)
	vectorTerm := fmt.Sprintf("$%d", vectorIndex)
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	limitTerm := fmt.Sprintf("$%d", len(args)+1)
	offsetTerm := fmt.Sprintf("$%d", len(args)+2)
	args = append(args, pageSize, (page-1)*pageSize)

	query := `
		WITH base AS (
			SELECT e.id AS entry_id, coalesce(c.id, e.id) AS chunk_id,
				coalesce(c.heading, '') AS heading, coalesce(c.content, e.body) AS content,
				coalesce(c.search_text, lower(e.search_text)) AS search_text,
				coalesce(c.embedding, e.embedding) AS embedding, e.alert_names, e.root_cause_tags,
				e.middleware_type, e.title, e.updated_at
			FROM knowledge_entries e
			LEFT JOIN knowledge_chunks c ON c.entry_id = e.id
	` + conditions + `
		),
		scored AS (
			SELECT *,
				(
					SELECT count(*)::float8 FROM unnest(` + termsTerm + `::text[]) term
					WHERE search_text LIKE '%' || term || '%'
				) * 2.0 + similarity(search_text, ` + queryTerm + `) AS keyword_score,
				(
					SELECT count(*)::float8 FROM unnest(` + alertsTerm + `::text[]) term
					WHERE EXISTS (
						SELECT 1 FROM jsonb_array_elements_text(alert_names) item
						WHERE lower(item) LIKE '%' || term || '%' OR term LIKE '%' || lower(item) || '%'
					)
				) * 3.0 +
				(
					SELECT count(*)::float8 FROM unnest(` + termsTerm + `::text[]) term
					WHERE EXISTS (
						SELECT 1 FROM jsonb_array_elements_text(alert_names) item
						WHERE lower(item) LIKE '%' || term || '%'
					) OR EXISTS (
						SELECT 1 FROM jsonb_array_elements_text(root_cause_tags) item
						WHERE lower(item) LIKE '%' || term || '%'
					)
				) * 1.5 +
				(
					SELECT count(*)::float8 FROM unnest(` + tagsTerm + `::text[]) term
					WHERE EXISTS (
						SELECT 1 FROM jsonb_array_elements_text(root_cause_tags) item
						WHERE lower(item) LIKE '%' || term || '%'
					)
				) +
				CASE WHEN ` + hintTerm + ` <> '' AND middleware_type = ` + hintTerm + ` THEN 2.0 ELSE 0 END AS structured_score,
				CASE WHEN ` + vectorTerm + `::text = '' THEN NULL
					ELSE embedding <=> (` + vectorTerm + `::text)::vector END AS embedding_distance
			FROM base
		),
		ranked AS (
			SELECT *,
				row_number() OVER (ORDER BY keyword_score DESC, chunk_id) AS keyword_rank,
				row_number() OVER (ORDER BY structured_score DESC, chunk_id) AS structured_rank,
				CASE WHEN embedding_distance IS NULL THEN NULL
					ELSE row_number() OVER (ORDER BY embedding_distance, chunk_id) END AS vector_rank
			FROM scored
		),
		hybrid AS (
			SELECT entry_id, chunk_id, heading, content,
				CASE WHEN keyword_score > 0 THEN 1.0 / (60 + keyword_rank) ELSE 0 END +
				CASE WHEN structured_score > 0 THEN 2.0 / (60 + structured_rank) ELSE 0 END +
				CASE WHEN vector_rank IS NOT NULL THEN 1.0 / (60 + vector_rank) ELSE 0 END AS combined_score,
				keyword_score > 0 AS keyword_hit,
				structured_score > 0 AS structured_hit,
				vector_rank IS NOT NULL AS vector_hit
			FROM ranked
		),
		best AS (
			SELECT DISTINCT ON (entry_id) *
			FROM hybrid
			WHERE combined_score > 0
			ORDER BY entry_id, combined_score DESC, chunk_id
		)
		SELECT ` + knowledgeColumns + `, best.combined_score, count(*) OVER(),
			best.chunk_id, best.heading, best.content,
			best.keyword_hit, best.structured_hit, best.vector_hit
		FROM best
		JOIN knowledge_entries e ON e.id = best.entry_id
		LEFT JOIN users u ON u.id = e.created_by
		ORDER BY best.combined_score DESC, e.updated_at DESC, e.id
		LIMIT ` + limitTerm + ` OFFSET ` + offsetTerm
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return KnowledgePage{}, fmt.Errorf("search knowledge chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanKnowledgeSearch(rows, page, pageSize, terms)
}

func (p *Postgres) GetKnowledgeEntry(ctx context.Context, id string) (KnowledgeEntry, error) {
	query := `
		SELECT ` + knowledgeColumns + `
		FROM knowledge_entries e
		LEFT JOIN users u ON u.id = e.created_by
		WHERE e.id = $1
	`
	entry, err := scanKnowledge(p.db.QueryRowContext(ctx, query, id))
	if err != nil {
		return KnowledgeEntry{}, err
	}
	return entry, nil
}

func (p *Postgres) ListKnowledgeEntriesByIDs(ctx context.Context, ids []string) ([]KnowledgeEntry, error) {
	if len(ids) == 0 {
		return []KnowledgeEntry{}, nil
	}
	query := `
		SELECT ` + knowledgeColumns + `
		FROM knowledge_entries e
		LEFT JOIN users u ON u.id = e.created_by
		WHERE e.id = ANY($1) AND e.status = 'published'
	`
	rows, err := p.db.QueryContext(ctx, query, ids)
	if err != nil {
		return nil, fmt.Errorf("list knowledge entries by ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	entries := make(map[string]KnowledgeEntry, len(ids))
	for rows.Next() {
		entry, scanErr := scanKnowledge(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		entries[entry.ID] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list knowledge entries by ids: %w", err)
	}
	result := make([]KnowledgeEntry, 0, len(ids))
	for _, id := range ids {
		if entry, found := entries[id]; found {
			result = append(result, entry)
		}
	}
	return result, nil
}

func (p *Postgres) CreateKnowledgeEntry(ctx context.Context, input KnowledgeInput) (KnowledgeEntry, error) {
	tags, err := json.Marshal(normalizeKnowledgeTags(input.Tags))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge tags: %w", err)
	}
	alertNames, err := json.Marshal(normalizeKnowledgeTags(input.AlertNames))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge alert names: %w", err)
	}
	rootCauseTags, err := json.Marshal(normalizeKnowledgeTags(input.RootCauseTags))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge root cause tags: %w", err)
	}
	if input.EffectiveRemediation == nil {
		input.EffectiveRemediation = []EffectiveRemediation{}
	}
	effectiveRemediation, err := json.Marshal(input.EffectiveRemediation)
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode effective remediation: %w", err)
	}
	var createdBy any
	if input.CreatedBy != "" {
		createdBy = input.CreatedBy
	}
	id := newID("kb")
	result, err := p.db.ExecContext(ctx, `
		INSERT INTO knowledge_entries (
			id, type, title, summary, body, tags, alert_names, root_cause_tags, middleware_type, incident_ref,
			scope, status, embedding_status, created_by, effective_remediation
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, nullif($9, ''), nullif($10, ''), $11, $12, 'pending', $13, $14)
	`,
		id,
		input.Type,
		input.Title,
		input.Summary,
		input.Body,
		tags,
		alertNames,
		rootCauseTags,
		input.MiddlewareType,
		input.IncidentRef,
		encodeJSON(input.Scope),
		input.Status,
		createdBy,
		effectiveRemediation,
	)
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("create knowledge entry: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return KnowledgeEntry{}, ErrNotFound
	}
	return p.GetKnowledgeEntry(ctx, id)
}

func (p *Postgres) UpdateKnowledgeEntry(ctx context.Context, id string, input KnowledgeInput) (KnowledgeEntry, error) {
	tags, err := json.Marshal(normalizeKnowledgeTags(input.Tags))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge tags: %w", err)
	}
	alertNames, err := json.Marshal(normalizeKnowledgeTags(input.AlertNames))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge alert names: %w", err)
	}
	rootCauseTags, err := json.Marshal(normalizeKnowledgeTags(input.RootCauseTags))
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("encode knowledge root cause tags: %w", err)
	}
	result, err := p.db.ExecContext(ctx, `
		UPDATE knowledge_entries
		SET type = $2, title = $3, summary = $4, body = $5, tags = $6,
			alert_names = $7, root_cause_tags = $8,
			middleware_type = nullif($9, ''), incident_ref = nullif($10, ''),
			scope = $11, status = $12, embedding = NULL, embedding_status = 'pending',
			embedding_error = NULL, embedding_updated_at = NULL, updated_at = now()
			WHERE id = $1
	`, id, input.Type, input.Title, input.Summary, input.Body, tags, alertNames, rootCauseTags,
		input.MiddlewareType, input.IncidentRef, encodeJSON(input.Scope), input.Status)
	if err != nil {
		return KnowledgeEntry{}, fmt.Errorf("update knowledge entry: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return KnowledgeEntry{}, ErrNotFound
	}
	return p.GetKnowledgeEntry(ctx, id)
}

func (p *Postgres) DeleteKnowledgeEntry(ctx context.Context, id string) error {
	entry, err := p.GetKnowledgeEntry(ctx, id)
	if err != nil {
		return err
	}
	if len(entry.ReferencedByRules) > 0 {
		return ErrConflict
	}
	result, err := p.db.ExecContext(ctx, `DELETE FROM knowledge_entries WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete knowledge entry: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) SetKnowledgeEmbedding(
	ctx context.Context,
	id string,
	expectedUpdatedAt time.Time,
	embedding []float32,
	errorMessage string,
) (KnowledgeEntry, error) {
	status := "ready"
	vector := vectorText(embedding)
	if errorMessage != "" || len(embedding) == 0 {
		status = "failed"
		vector = ""
	}
	result, err := p.db.ExecContext(ctx, `
		UPDATE knowledge_entries
		SET embedding = CASE WHEN $2::text = '' THEN embedding ELSE $2::text::vector END,
			embedding_status = $3,
			embedding_error = nullif($4, ''),
			embedding_updated_at = CASE WHEN $3 = 'ready' THEN now() ELSE embedding_updated_at END,
			updated_at = now()
			WHERE id = $1 AND updated_at = $5
	`, id, vector, status, errorMessage, expectedUpdatedAt)
	if err != nil {
		return KnowledgeEntry{}, err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		if _, getErr := p.GetKnowledgeEntry(ctx, id); errors.Is(getErr, ErrNotFound) {
			return KnowledgeEntry{}, ErrNotFound
		}
		return KnowledgeEntry{}, ErrConflict
	}
	return p.GetKnowledgeEntry(ctx, id)
}

func (p *Postgres) ReplaceKnowledgeChunks(ctx context.Context, entryID string, inputs []KnowledgeChunkInput) ([]KnowledgeChunk, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin knowledge chunk transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM knowledge_chunks WHERE entry_id = $1`, entryID); err != nil {
		return nil, fmt.Errorf("delete knowledge chunks: %w", err)
	}
	for _, input := range inputs {
		content := strings.TrimSpace(input.Content)
		if content == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO knowledge_chunks (id, entry_id, ordinal, heading, content)
			VALUES ($1, $2, $3, $4, $5)
		`, newID("kbc"), entryID, input.Ordinal, strings.TrimSpace(input.Heading), content); err != nil {
			return nil, fmt.Errorf("insert knowledge chunk: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE knowledge_entries
		SET embedding = NULL, embedding_status = 'pending', embedding_error = NULL,
			embedding_updated_at = NULL
		WHERE id = $1
	`, entryID); err != nil {
		return nil, fmt.Errorf("reset knowledge embedding status: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit knowledge chunks: %w", err)
	}
	return p.ListKnowledgeChunks(ctx, entryID)
}

func (p *Postgres) ListKnowledgeChunks(ctx context.Context, entryID string) ([]KnowledgeChunk, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, entry_id, ordinal, heading, content, embedding_status,
			coalesce(embedding_error, ''), embedding_updated_at, created_at, updated_at
		FROM knowledge_chunks
		WHERE entry_id = $1
		ORDER BY ordinal, id
	`, entryID)
	if err != nil {
		return nil, fmt.Errorf("list knowledge chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := make([]KnowledgeChunk, 0)
	for rows.Next() {
		var chunk KnowledgeChunk
		var embeddingAt sql.NullTime
		if err := rows.Scan(
			&chunk.ID, &chunk.EntryID, &chunk.Ordinal, &chunk.Heading, &chunk.Content,
			&chunk.EmbeddingStatus, &chunk.EmbeddingError, &embeddingAt,
			&chunk.CreatedAt, &chunk.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan knowledge chunk: %w", err)
		}
		chunk.EmbeddingAt = timePointer(embeddingAt)
		result = append(result, chunk)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list knowledge chunks: %w", err)
	}
	return result, nil
}

func (p *Postgres) SetKnowledgeChunkEmbedding(ctx context.Context, chunkID string, embedding []float32, errorMessage string) (KnowledgeEntry, error) {
	status := "ready"
	vector := vectorText(embedding)
	if errorMessage != "" || len(embedding) == 0 {
		status = "failed"
		vector = ""
	}
	var entryID string
	if err := p.db.QueryRowContext(ctx, `
		UPDATE knowledge_chunks
		SET embedding = CASE WHEN $2::text = '' THEN embedding ELSE $2::text::vector END,
			embedding_status = $3,
			embedding_error = nullif($4, ''),
			embedding_updated_at = CASE WHEN $3 = 'ready' THEN now() ELSE embedding_updated_at END,
			updated_at = now()
		WHERE id = $1
		RETURNING entry_id
	`, chunkID, vector, status, errorMessage).Scan(&entryID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return KnowledgeEntry{}, ErrNotFound
		}
		return KnowledgeEntry{}, fmt.Errorf("set knowledge chunk embedding: %w", err)
	}
	if err := p.refreshKnowledgeEmbeddingStatus(ctx, entryID); err != nil {
		return KnowledgeEntry{}, err
	}
	return p.GetKnowledgeEntry(ctx, entryID)
}

func (p *Postgres) refreshKnowledgeEmbeddingStatus(ctx context.Context, entryID string) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE knowledge_entries e
		SET embedding_status = aggregate.status,
			embedding_error = aggregate.error,
			embedding_updated_at = CASE WHEN aggregate.status = 'ready' THEN now() ELSE e.embedding_updated_at END
		FROM (
			SELECT
				CASE
					WHEN count(*) = 0 THEN 'pending'
					WHEN bool_or(embedding_status = 'failed') THEN 'failed'
					WHEN bool_or(embedding_status = 'pending') THEN 'pending'
					ELSE 'ready'
				END AS status,
				min(embedding_error) FILTER (WHERE embedding_status = 'failed') AS error
			FROM knowledge_chunks
			WHERE entry_id = $1
		) aggregate
		WHERE e.id = $1
	`, entryID)
	if err != nil {
		return fmt.Errorf("refresh knowledge embedding status: %w", err)
	}
	return nil
}

func normalizeKnowledgeTags(tags []string) []string {
	result := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, exists := seen[tag]; exists {
			continue
		}
		seen[tag] = struct{}{}
		result = append(result, tag)
	}
	return result
}

func normalizePage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func vectorText(embedding []float32) string {
	if len(embedding) == 0 {
		return ""
	}
	parts := make([]string, len(embedding))
	for index, value := range embedding {
		parts[index] = fmt.Sprintf("%g", value)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func scanKnowledgePage(rows *sql.Rows, page, pageSize int) (KnowledgePage, error) {
	result := KnowledgePage{Items: make([]KnowledgeEntry, 0), Page: page, PageSize: pageSize}
	for rows.Next() {
		var entry KnowledgeEntry
		var tags, alertNames, rootCauseTags, referencedBy, effectiveRemediation, scope []byte
		var createdUserID, createdEmail, createdName, createdRole sql.NullString
		var createdAt sql.NullTime
		var score float64
		var total int64
		if err := rows.Scan(
			&entry.ID, &entry.Type, &entry.Title, &entry.Summary, &entry.Body, &tags,
			&alertNames, &rootCauseTags,
			&entry.MiddlewareType, &entry.IncidentRef, &scope, &entry.Status,
			&entry.EmbeddingStatus, &entry.EmbeddingError, &effectiveRemediation,
			&entry.CreatedAt, &entry.UpdatedAt,
			&createdUserID, &createdEmail, &createdName, &createdRole, &createdAt,
			&referencedBy, &score, &total,
		); err != nil {
			return KnowledgePage{}, fmt.Errorf("scan knowledge page entry: %w", err)
		}
		if err := decodeKnowledge(&entry, tags, alertNames, rootCauseTags, scope, referencedBy, effectiveRemediation, createdUserID, createdEmail, createdName, createdRole, createdAt); err != nil {
			return KnowledgePage{}, err
		}
		result.Items = append(result.Items, entry)
		result.Total = int(total)
	}
	if err := rows.Err(); err != nil {
		return KnowledgePage{}, fmt.Errorf("scan knowledge page: %w", err)
	}
	return result, nil
}

func scanKnowledgeSearch(rows *sql.Rows, page, pageSize int, terms []string) (KnowledgePage, error) {
	result := KnowledgePage{Items: make([]KnowledgeEntry, 0), Page: page, PageSize: pageSize}
	for rows.Next() {
		var entry KnowledgeEntry
		var tags, alertNames, rootCauseTags, referencedBy, effectiveRemediation, scope []byte
		var createdUserID, createdEmail, createdName, createdRole sql.NullString
		var createdAt sql.NullTime
		var total int64
		var chunkID, heading, content string
		var keywordHit, structuredHit, vectorHit bool
		if err := rows.Scan(
			&entry.ID, &entry.Type, &entry.Title, &entry.Summary, &entry.Body, &tags,
			&alertNames, &rootCauseTags,
			&entry.MiddlewareType, &entry.IncidentRef, &scope, &entry.Status,
			&entry.EmbeddingStatus, &entry.EmbeddingError, &effectiveRemediation,
			&entry.CreatedAt, &entry.UpdatedAt,
			&createdUserID, &createdEmail, &createdName, &createdRole, &createdAt,
			&referencedBy, &entry.Score, &total,
			&chunkID, &heading, &content,
			&keywordHit, &structuredHit, &vectorHit,
		); err != nil {
			return KnowledgePage{}, fmt.Errorf("scan knowledge search entry: %w", err)
		}
		if err := decodeKnowledge(&entry, tags, alertNames, rootCauseTags, scope, referencedBy, effectiveRemediation, createdUserID, createdEmail, createdName, createdRole, createdAt); err != nil {
			return KnowledgePage{}, err
		}
		entry.ChunkID = chunkID
		entry.Heading = heading
		entry.Snippet, entry.Highlights = knowledgeSnippet(heading, content, terms)
		entry.MatchChannels = make([]string, 0, 3)
		if structuredHit {
			entry.MatchChannels = append(entry.MatchChannels, "structured")
		}
		if keywordHit {
			entry.MatchChannels = append(entry.MatchChannels, "keyword")
		}
		if vectorHit {
			entry.MatchChannels = append(entry.MatchChannels, "vector")
		}
		result.Items = append(result.Items, entry)
		result.Total = int(total)
	}
	if err := rows.Err(); err != nil {
		return KnowledgePage{}, fmt.Errorf("scan knowledge search: %w", err)
	}
	return result, nil
}

func searchTerms(filter KnowledgeFilter) []string {
	set := make(map[string]struct{})
	for _, value := range append([]string{filter.Query}, filter.Keywords...) {
		for _, term := range normalizeSearchTerms([]string{value}) {
			set[term] = struct{}{}
		}
	}
	return sortedSearchTerms(set)
}

func normalizeSearchTerms(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		for _, term := range strings.FieldsFunc(value, func(r rune) bool {
			switch r {
			case ' ', '\t', '\n', ',', '，', '、', ';', '；', ':', '：', '(', ')', '（', '）', '[', ']', '【', '】', '/', '\\', '|':
				return true
			default:
				return false
			}
		}) {
			term = strings.Trim(term, ".\"'`")
			if len([]rune(term)) >= 2 {
				set[term] = struct{}{}
			}
		}
	}
	return sortedSearchTerms(set)
}

func sortedSearchTerms(set map[string]struct{}) []string {
	result := make([]string, 0, len(set))
	for term := range set {
		result = append(result, term)
	}
	sort.Strings(result)
	if len(result) > 24 {
		result = result[:24]
	}
	return result
}

func knowledgeSnippet(heading, content string, terms []string) (string, []string) {
	content = strings.TrimSpace(content)
	if strings.TrimSpace(heading) != "" {
		content = "## " + strings.TrimSpace(heading) + "\n" + content
	}
	lower := strings.ToLower(content)
	position := -1
	highlights := make([]string, 0, 4)
	seen := make(map[string]struct{})
	for _, term := range terms {
		if term == "" {
			continue
		}
		index := strings.Index(lower, term)
		if index < 0 {
			continue
		}
		if _, exists := seen[term]; !exists {
			seen[term] = struct{}{}
			highlights = append(highlights, term)
		}
		if position < 0 || index < position {
			position = index
		}
	}
	runes := []rune(content)
	if len(runes) <= 360 {
		return content, highlights
	}
	if position < 0 {
		return string(runes[:360]) + "…", highlights
	}
	runePosition := len([]rune(content[:position]))
	start := max(0, runePosition-100)
	end := min(len(runes), start+360)
	prefix := ""
	suffix := ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix, highlights
}

func scanKnowledge(row rowScanner) (KnowledgeEntry, error) {
	var entry KnowledgeEntry
	var tags, alertNames, rootCauseTags, referencedBy, effectiveRemediation, scope []byte
	var createdUserID, createdEmail, createdName, createdRole sql.NullString
	var createdAt sql.NullTime
	if err := row.Scan(
		&entry.ID, &entry.Type, &entry.Title, &entry.Summary, &entry.Body, &tags,
		&alertNames, &rootCauseTags,
		&entry.MiddlewareType, &entry.IncidentRef, &scope, &entry.Status,
		&entry.EmbeddingStatus, &entry.EmbeddingError, &effectiveRemediation,
		&entry.CreatedAt, &entry.UpdatedAt,
		&createdUserID, &createdEmail, &createdName, &createdRole, &createdAt,
		&referencedBy,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return KnowledgeEntry{}, ErrNotFound
		}
		return KnowledgeEntry{}, fmt.Errorf("scan knowledge entry: %w", err)
	}
	if err := decodeKnowledge(&entry, tags, alertNames, rootCauseTags, scope, referencedBy, effectiveRemediation, createdUserID, createdEmail, createdName, createdRole, createdAt); err != nil {
		return KnowledgeEntry{}, err
	}
	return entry, nil
}

func decodeKnowledge(
	entry *KnowledgeEntry,
	tags, alertNames, rootCauseTags, scope, referencedBy []byte,
	effectiveRemediation []byte,
	createdUserID, createdEmail, createdName, createdRole sql.NullString,
	createdAt sql.NullTime,
) error {
	if err := json.Unmarshal(tags, &entry.Tags); err != nil {
		return fmt.Errorf("decode knowledge tags: %w", err)
	}
	if err := json.Unmarshal(alertNames, &entry.AlertNames); err != nil {
		return fmt.Errorf("decode knowledge alert names: %w", err)
	}
	if err := json.Unmarshal(rootCauseTags, &entry.RootCauseTags); err != nil {
		return fmt.Errorf("decode knowledge root cause tags: %w", err)
	}
	if err := json.Unmarshal(referencedBy, &entry.ReferencedByRules); err != nil {
		return fmt.Errorf("decode knowledge references: %w", err)
	}
	if err := decodeScope(scope, &entry.Scope); err != nil {
		return fmt.Errorf("decode knowledge scope: %w", err)
	}
	if len(effectiveRemediation) > 0 {
		if err := json.Unmarshal(effectiveRemediation, &entry.EffectiveRemediation); err != nil {
			return fmt.Errorf("decode effective remediation: %w", err)
		}
	}
	if entry.Tags == nil {
		entry.Tags = []string{}
	}
	if entry.AlertNames == nil {
		entry.AlertNames = []string{}
	}
	if entry.RootCauseTags == nil {
		entry.RootCauseTags = []string{}
	}
	if entry.ReferencedByRules == nil {
		entry.ReferencedByRules = []string{}
	}
	if entry.EffectiveRemediation == nil {
		entry.EffectiveRemediation = []EffectiveRemediation{}
	}
	if createdUserID.Valid {
		var userCreatedAt time.Time
		if createdAt.Valid {
			userCreatedAt = createdAt.Time.UTC()
		}
		entry.CreatedBy = &UserSummary{
			ID:          createdUserID.String,
			Email:       createdEmail.String,
			DisplayName: createdName.String,
			Role:        auth.Role(createdRole.String),
			CreatedAt:   userCreatedAt,
		}
	}
	entry.CreatedAt = entry.CreatedAt.UTC()
	entry.UpdatedAt = entry.UpdatedAt.UTC()
	return nil
}
