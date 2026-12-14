package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/auth"
)

const knowledgeColumns = `
	e.id, e.type, e.title, e.summary, e.body, e.tags,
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
	args := make([]any, 0, 16)
	conditions, err := knowledgeFrom(filter, &args, false)
	if err != nil {
		return KnowledgePage{}, err
	}
	args = append(args, strings.ToLower(strings.TrimSpace(filter.Query)))
	queryTerm := fmt.Sprintf("$%d", len(args))
	keywordConditions := conditions
	if keywordConditions == "" {
		keywordConditions = " WHERE true"
	}
	keywordConditions += " AND e.search_text ILIKE '%' || " + queryTerm + " || '%'"

	keywordSQL := `
		SELECT e.id, greatest(
			similarity(e.search_text, ` + queryTerm + `),
			CASE WHEN position(lower(` + queryTerm + `) IN e.search_text) > 0 THEN 1 ELSE 0 END
		) AS score
		FROM knowledge_entries e
	` + keywordConditions
	if filter.Query != "" {
		keywordSQL += `
		ORDER BY score DESC, e.id
		LIMIT 200`
	} else {
		keywordSQL += `
		ORDER BY e.updated_at DESC, e.id
		LIMIT 200`
	}

	semanticSQL := ""
	if len(filter.Embedding) > 0 {
		vector := vectorText(filter.Embedding)
		semanticSQL = `
		SELECT e.id, (e.embedding <=> $` + fmt.Sprint(len(args)+1) + `::vector) AS distance
		FROM knowledge_entries e
	` + conditions + `
		ORDER BY distance ASC, e.id
		LIMIT 200`
		args = append(args, vector)
	} else {
		semanticSQL = `SELECT ''::text AS id, NULL::float8 AS distance WHERE false`
	}

	query := `
		WITH keyword_ranked AS (` + keywordSQL + `),
		semantic_ranked AS (` + semanticSQL + `),
		hybrid AS (
			SELECT
				coalesce(keyword.id, semantic.id) AS id,
				coalesce(1.0 / (60 + keyword.rank), 0) +
				coalesce(1.0 / (60 + semantic.rank), 0) AS combined_score,
				count(*) OVER () AS total_count
			FROM (
				SELECT id, row_number() OVER (ORDER BY score DESC, id) AS rank
				FROM keyword_ranked
			) keyword
			FULL OUTER JOIN (
				SELECT id, row_number() OVER (ORDER BY distance ASC, id) AS rank
				FROM semantic_ranked
			) semantic ON semantic.id = keyword.id
		)
		SELECT ` + knowledgeColumns + `, hybrid.combined_score, hybrid.total_count
		FROM hybrid
		JOIN knowledge_entries e ON e.id = hybrid.id
		LEFT JOIN users u ON u.id = e.created_by
		ORDER BY hybrid.combined_score DESC, e.updated_at DESC, e.id
		LIMIT $` + fmt.Sprint(len(args)+1) + `
		OFFSET $` + fmt.Sprint(len(args)+2)
	page, pageSize := normalizePage(filter.Page, filter.PageSize)
	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return KnowledgePage{}, fmt.Errorf("search knowledge entries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanKnowledgePage(rows, page, pageSize)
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
			id, type, title, summary, body, tags, middleware_type, incident_ref,
			scope, status, embedding_status, created_by, effective_remediation
		)
		VALUES ($1, $2, $3, $4, $5, $6, nullif($7, ''), nullif($8, ''), $9, $10, 'pending', $11, $12)
	`,
		id,
		input.Type,
		input.Title,
		input.Summary,
		input.Body,
		tags,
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
	result, err := p.db.ExecContext(ctx, `
		UPDATE knowledge_entries
		SET type = $2, title = $3, summary = $4, body = $5, tags = $6,
			middleware_type = nullif($7, ''), incident_ref = nullif($8, ''),
			scope = $9, status = $10, embedding = NULL, embedding_status = 'pending',
			embedding_error = NULL, embedding_updated_at = NULL, updated_at = now()
			WHERE id = $1
	`, id, input.Type, input.Title, input.Summary, input.Body, tags,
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
		var tags, referencedBy, effectiveRemediation, scope []byte
		var createdUserID, createdEmail, createdName, createdRole sql.NullString
		var createdAt sql.NullTime
		var score float64
		var total int64
		if err := rows.Scan(
			&entry.ID, &entry.Type, &entry.Title, &entry.Summary, &entry.Body, &tags,
			&entry.MiddlewareType, &entry.IncidentRef, &scope, &entry.Status,
			&entry.EmbeddingStatus, &entry.EmbeddingError, &effectiveRemediation,
			&entry.CreatedAt, &entry.UpdatedAt,
			&createdUserID, &createdEmail, &createdName, &createdRole, &createdAt,
			&referencedBy, &score, &total,
		); err != nil {
			return KnowledgePage{}, fmt.Errorf("scan knowledge page entry: %w", err)
		}
		if err := decodeKnowledge(&entry, tags, scope, referencedBy, effectiveRemediation, createdUserID, createdEmail, createdName, createdRole, createdAt); err != nil {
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

func scanKnowledge(row rowScanner) (KnowledgeEntry, error) {
	var entry KnowledgeEntry
	var tags, referencedBy, effectiveRemediation, scope []byte
	var createdUserID, createdEmail, createdName, createdRole sql.NullString
	var createdAt sql.NullTime
	if err := row.Scan(
		&entry.ID, &entry.Type, &entry.Title, &entry.Summary, &entry.Body, &tags,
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
	if err := decodeKnowledge(&entry, tags, scope, referencedBy, effectiveRemediation, createdUserID, createdEmail, createdName, createdRole, createdAt); err != nil {
		return KnowledgeEntry{}, err
	}
	return entry, nil
}

func decodeKnowledge(
	entry *KnowledgeEntry,
	tags, scope, referencedBy []byte,
	effectiveRemediation []byte,
	createdUserID, createdEmail, createdName, createdRole sql.NullString,
	createdAt sql.NullTime,
) error {
	if err := json.Unmarshal(tags, &entry.Tags); err != nil {
		return fmt.Errorf("decode knowledge tags: %w", err)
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
