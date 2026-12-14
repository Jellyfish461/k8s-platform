package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/incidents"
)

func (p *Postgres) ListRules(ctx context.Context) ([]RuleRecord, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, name, description, enabled, priority, "match", cause, confidence,
			summary, steps, remediation, kb_refs, scope, source_file, yaml, created_at, updated_at
		FROM rules
		ORDER BY priority DESC, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]RuleRecord, 0)
	for rows.Next() {
		var record RuleRecord
		var match, steps, remediation, kbRefs, scope []byte
		if err := rows.Scan(
			&record.ID, &record.Name, &record.Description, &record.Enabled, &record.Priority,
			&match, &record.Cause, &record.Confidence, &record.Summary, &steps, &remediation,
			&kbRefs, &scope, &record.SourceFile, &record.YAML, &record.CreatedAt, &record.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan rule: %w", err)
		}
		record.Match = cloneJSON(match)
		record.Steps = cloneJSON(steps)
		record.Remediation = cloneJSON(remediation)
		record.KBRefs = cloneJSON(kbRefs)
		if err := decodeScope(scope, &record.Scope); err != nil {
			return nil, fmt.Errorf("decode rule %s scope: %w", record.ID, err)
		}
		record.CreatedAt = record.CreatedAt.UTC()
		record.UpdatedAt = record.UpdatedAt.UTC()
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	return records, nil
}

func (p *Postgres) UpsertRules(ctx context.Context, records []RuleRecord) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin rule seed transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, record := range records {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rules (
				id, name, description, enabled, priority, "match", cause, confidence,
				summary, steps, remediation, kb_refs, scope, source_file, yaml
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
			ON CONFLICT (id) DO UPDATE
			SET name = EXCLUDED.name,
			    description = EXCLUDED.description,
			    enabled = EXCLUDED.enabled,
			    priority = EXCLUDED.priority,
			    "match" = EXCLUDED."match",
			    cause = EXCLUDED.cause,
			    confidence = EXCLUDED.confidence,
			    summary = EXCLUDED.summary,
			    steps = EXCLUDED.steps,
			    remediation = EXCLUDED.remediation,
			    kb_refs = EXCLUDED.kb_refs,
			    scope = EXCLUDED.scope,
			    source_file = EXCLUDED.source_file,
			    yaml = EXCLUDED.yaml,
			    updated_at = now()
		`,
			record.ID,
			record.Name,
			record.Description,
			record.Enabled,
			record.Priority,
			jsonOrDefault(record.Match, "{}"),
			record.Cause,
			record.Confidence,
			record.Summary,
			jsonOrDefault(record.Steps, "[]"),
			jsonOrDefault(record.Remediation, "[]"),
			jsonOrDefault(record.KBRefs, "[]"),
			encodeJSON(record.Scope),
			record.SourceFile,
			record.YAML,
		); err != nil {
			return 0, fmt.Errorf("upsert rule %s: %w", record.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit rule seed transaction: %w", err)
	}
	return len(records), nil
}

func (p *Postgres) UpsertDiagnosis(ctx context.Context, diagnosis Diagnosis) (Diagnosis, error) {
	if diagnosis.ID == "" {
		diagnosis.ID = newID("diag")
	}
	if diagnosis.Source == "" {
		return Diagnosis{}, errors.New("diagnosis source is required")
	}
	if diagnosis.RootCauses == nil {
		diagnosis.RootCauses = make([]RootCauseCandidate, 0)
	}
	if diagnosis.Steps == nil {
		diagnosis.Steps = make([]DiagnosisStep, 0)
	}
	if diagnosis.Remediation == nil {
		diagnosis.Remediation = make([]Remediation, 0)
	}
	if diagnosis.KBRefs == nil {
		diagnosis.KBRefs = make([]string, 0)
	}
	rootCauses, err := marshalJSONArray(diagnosis.RootCauses)
	if err != nil {
		return Diagnosis{}, fmt.Errorf("encode diagnosis root causes: %w", err)
	}
	steps, err := marshalJSONArray(diagnosis.Steps)
	if err != nil {
		return Diagnosis{}, fmt.Errorf("encode diagnosis steps: %w", err)
	}
	remediation, err := marshalJSONArray(diagnosis.Remediation)
	if err != nil {
		return Diagnosis{}, fmt.Errorf("encode diagnosis remediation: %w", err)
	}
	kbRefs, err := marshalJSONArray(diagnosis.KBRefs)
	if err != nil {
		return Diagnosis{}, fmt.Errorf("encode diagnosis kb refs: %w", err)
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Diagnosis{}, fmt.Errorf("begin diagnosis transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `
		INSERT INTO diagnoses (
			id, incident_id, source, summary, root_causes, steps, remediation, kb_refs, model, run_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (incident_id, source) DO UPDATE
		SET summary = EXCLUDED.summary,
		    root_causes = EXCLUDED.root_causes,
		    steps = EXCLUDED.steps,
		    remediation = EXCLUDED.remediation,
		    kb_refs = EXCLUDED.kb_refs,
		    model = EXCLUDED.model,
		    run_id = EXCLUDED.run_id,
		    updated_at = now()
		RETURNING id, created_at
	`,
		diagnosis.ID,
		diagnosis.IncidentID,
		diagnosis.Source,
		diagnosis.Summary,
		rootCauses,
		steps,
		remediation,
		kbRefs,
		diagnosis.Model,
		diagnosis.RunID,
	).Scan(&diagnosis.ID, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Diagnosis{}, ErrNotFound
	}
	if err != nil {
		var pgErr interface{ SQLState() string }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23503" {
			return Diagnosis{}, ErrNotFound
		}
		return Diagnosis{}, fmt.Errorf("upsert diagnosis: %w", err)
	}
	diagnosis.CreatedAt = createdAt.UTC()

	var status string
	err = tx.QueryRowContext(ctx, `
		SELECT status
		FROM incidents
		WHERE id = $1
		FOR UPDATE
	`, diagnosis.IncidentID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return Diagnosis{}, ErrNotFound
	}
	if err != nil {
		return Diagnosis{}, fmt.Errorf("lock incident for diagnosis: %w", err)
	}
	if !incidents.CanStoreDiagnosis(status) {
		return Diagnosis{}, incidents.ErrInvalidTransition
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE incidents
		SET status = $3,
		    diagnosed_at = COALESCE(diagnosed_at, now()),
		    updated_at = now()
		WHERE id = $1
			AND status = $2
			AND closed_at IS NULL
	`, diagnosis.IncidentID, incidents.StatusOpen, incidents.StatusDiagnosed); err != nil {
		return Diagnosis{}, fmt.Errorf("mark incident diagnosed: %w", err)
	}
	if diagnosis.Source == "rules" {
		for _, ref := range diagnosis.KBRefs {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO incident_knowledge_refs (incident_id, entry_id, source)
				VALUES ($1, $2, 'rule')
				ON CONFLICT (incident_id, entry_id, source) DO NOTHING
			`, diagnosis.IncidentID, ref); err != nil {
				return Diagnosis{}, fmt.Errorf("record rule knowledge ref: %w", err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return Diagnosis{}, fmt.Errorf("commit diagnosis transaction: %w", err)
	}
	return diagnosis, nil
}

func (p *Postgres) ListIncidentIDsWithoutDiagnosis(ctx context.Context, source string, limit int) ([]string, error) {
	if source == "" {
		source = "rules"
	}
	if limit < 1 {
		limit = 500
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT i.id
		FROM incidents i
		WHERE NOT EXISTS (
			SELECT 1 FROM diagnoses d
			WHERE d.incident_id = i.id AND d.source = $1
		)
		ORDER BY i.opened_at ASC, i.id
		LIMIT $2
	`, source, limit)
	if err != nil {
		return nil, fmt.Errorf("list incidents without diagnosis: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan incident without diagnosis: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incidents without diagnosis: %w", err)
	}
	return ids, nil
}

func (p *Postgres) listIncidentDiagnoses(ctx context.Context, incidentID string) ([]Diagnosis, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, incident_id, source, summary, root_causes, steps, remediation, kb_refs,
			model, run_id, created_at
		FROM diagnoses
		WHERE incident_id = $1
		ORDER BY CASE source WHEN 'rules' THEN 0 ELSE 1 END, created_at DESC, id
	`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list incident diagnoses: %w", err)
	}
	defer func() { _ = rows.Close() }()

	diagnoses := make([]Diagnosis, 0)
	for rows.Next() {
		diagnosis, err := scanDiagnosis(rows)
		if err != nil {
			return nil, err
		}
		diagnoses = append(diagnoses, diagnosis)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incident diagnoses: %w", err)
	}
	return diagnoses, nil
}

func scanDiagnosis(row rowScanner) (Diagnosis, error) {
	var diagnosis Diagnosis
	var rootCauses, steps, remediation, kbRefs []byte
	if err := row.Scan(
		&diagnosis.ID, &diagnosis.IncidentID, &diagnosis.Source, &diagnosis.Summary,
		&rootCauses, &steps, &remediation, &kbRefs, &diagnosis.Model, &diagnosis.RunID,
		&diagnosis.CreatedAt,
	); err != nil {
		return Diagnosis{}, fmt.Errorf("scan diagnosis: %w", err)
	}
	diagnosis.CreatedAt = diagnosis.CreatedAt.UTC()
	diagnosis.RootCauses = make([]RootCauseCandidate, 0)
	diagnosis.Steps = make([]DiagnosisStep, 0)
	diagnosis.Remediation = make([]Remediation, 0)
	diagnosis.KBRefs = make([]string, 0)
	if err := json.Unmarshal(rootCauses, &diagnosis.RootCauses); err != nil {
		return Diagnosis{}, fmt.Errorf("decode diagnosis root causes: %w", err)
	}
	if err := json.Unmarshal(steps, &diagnosis.Steps); err != nil {
		return Diagnosis{}, fmt.Errorf("decode diagnosis steps: %w", err)
	}
	if err := json.Unmarshal(remediation, &diagnosis.Remediation); err != nil {
		return Diagnosis{}, fmt.Errorf("decode diagnosis remediation: %w", err)
	}
	if err := json.Unmarshal(kbRefs, &diagnosis.KBRefs); err != nil {
		return Diagnosis{}, fmt.Errorf("decode diagnosis kb refs: %w", err)
	}
	if diagnosis.RootCauses == nil {
		diagnosis.RootCauses = make([]RootCauseCandidate, 0)
	}
	if diagnosis.Steps == nil {
		diagnosis.Steps = make([]DiagnosisStep, 0)
	}
	if diagnosis.Remediation == nil {
		diagnosis.Remediation = make([]Remediation, 0)
	}
	if diagnosis.KBRefs == nil {
		diagnosis.KBRefs = make([]string, 0)
	}
	return diagnosis, nil
}

func marshalJSONArray(value any) ([]byte, error) {
	if value == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(value)
}

func jsonOrDefault(value json.RawMessage, fallback string) []byte {
	if len(value) == 0 {
		return []byte(fallback)
	}
	return value
}

func cloneJSON(value []byte) json.RawMessage {
	if len(value) == 0 {
		return json.RawMessage("null")
	}
	cloned := make([]byte, len(value))
	copy(cloned, value)
	return json.RawMessage(cloned)
}
