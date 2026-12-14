package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const changeColumns = `
	id, target_id, kind, object_kind, namespace, name, change_type, summary,
	actor, occurred_at, labels, raw_ref, created_at
`

func (p *Postgres) RecordChange(ctx context.Context, input ChangeInput) (ChangeEvent, error) {
	input.TargetID = strings.TrimSpace(input.TargetID)
	input.Kind = strings.ToLower(strings.TrimSpace(input.Kind))
	input.ObjectKind = strings.TrimSpace(input.ObjectKind)
	input.Namespace = strings.TrimSpace(input.Namespace)
	input.Name = strings.TrimSpace(input.Name)
	input.ChangeType = strings.TrimSpace(input.ChangeType)
	input.Summary = strings.TrimSpace(input.Summary)
	input.Actor = strings.TrimSpace(input.Actor)
	input.RawRef = strings.TrimSpace(input.RawRef)
	if input.TargetID == "" {
		return ChangeEvent{}, fmt.Errorf("change target is required")
	}
	switch input.Kind {
	case "workload", "config", "hpa", "node", "event":
	default:
		return ChangeEvent{}, fmt.Errorf("invalid change kind %q", input.Kind)
	}
	if input.Name == "" {
		return ChangeEvent{}, fmt.Errorf("change object name is required")
	}
	if input.ChangeType == "" {
		input.ChangeType = "updated"
	}
	if input.OccurredAt.IsZero() {
		input.OccurredAt = time.Now().UTC()
	}
	input.OccurredAt = input.OccurredAt.UTC()
	if input.Labels == nil {
		input.Labels = map[string]string{}
	}
	labels, err := json.Marshal(input.Labels)
	if err != nil {
		return ChangeEvent{}, fmt.Errorf("encode change labels: %w", err)
	}
	id := strings.TrimSpace(input.ID)
	if id == "" {
		id = newID("chg")
	}
	row := p.db.QueryRowContext(ctx, `
		INSERT INTO change_events (
			id, target_id, kind, object_kind, namespace, name, change_type,
			summary, actor, occurred_at, labels, raw_ref
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (id) DO UPDATE SET
			target_id = EXCLUDED.target_id,
			kind = EXCLUDED.kind,
			object_kind = EXCLUDED.object_kind,
			namespace = EXCLUDED.namespace,
			name = EXCLUDED.name,
			change_type = EXCLUDED.change_type,
			summary = EXCLUDED.summary,
			actor = EXCLUDED.actor,
			occurred_at = GREATEST(change_events.occurred_at, EXCLUDED.occurred_at),
			labels = EXCLUDED.labels,
			raw_ref = EXCLUDED.raw_ref,
			updated_at = now()
		RETURNING `+changeColumns,
		id, input.TargetID, input.Kind, input.ObjectKind, input.Namespace, input.Name,
		input.ChangeType, input.Summary, input.Actor, input.OccurredAt, labels, input.RawRef,
	)
	event, err := scanChange(row)
	if err != nil {
		return ChangeEvent{}, fmt.Errorf("record change: %w", err)
	}
	return event, nil
}

func (p *Postgres) ListChanges(ctx context.Context, filter ChangeFilter) (ChangePage, error) {
	args := make([]any, 0, 8)
	conditions := make([]string, 0, 6)
	if targetID := strings.TrimSpace(filter.TargetID); targetID != "" {
		args = append(args, targetID)
		conditions = append(conditions, fmt.Sprintf("target_id = $%d", len(args)))
	}
	if kind := strings.ToLower(strings.TrimSpace(filter.Kind)); kind != "" {
		args = append(args, kind)
		conditions = append(conditions, fmt.Sprintf("kind = $%d", len(args)))
	}
	if namespace := strings.TrimSpace(filter.Namespace); namespace != "" {
		args = append(args, namespace)
		conditions = append(conditions, fmt.Sprintf("namespace = $%d", len(args)))
	}
	if workload := strings.TrimSpace(filter.Workload); workload != "" {
		args = append(args, workload)
		conditions = append(conditions, fmt.Sprintf(`(name = $%d OR labels->>'workload' = $%d)`, len(args), len(args)))
	}
	if !filter.From.IsZero() {
		args = append(args, filter.From.UTC())
		conditions = append(conditions, fmt.Sprintf("occurred_at >= $%d", len(args)))
	}
	if !filter.To.IsZero() {
		args = append(args, filter.To.UTC())
		conditions = append(conditions, fmt.Sprintf("occurred_at <= $%d", len(args)))
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	limit := filter.Limit
	if limit < 1 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	args = append(args, limit)
	rows, err := p.db.QueryContext(ctx, `
		SELECT `+changeColumns+`, count(*) OVER()
		FROM change_events`+where+`
		ORDER BY occurred_at DESC, id
		LIMIT $`+fmt.Sprint(len(args)), args...)
	if err != nil {
		return ChangePage{}, fmt.Errorf("list changes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	page := ChangePage{Items: []ChangeEvent{}}
	for rows.Next() {
		event, scanErr := scanChangeWithTotal(rows, &page.Total)
		if scanErr != nil {
			return ChangePage{}, scanErr
		}
		page.Items = append(page.Items, event)
	}
	if err := rows.Err(); err != nil {
		return ChangePage{}, fmt.Errorf("iterate changes: %w", err)
	}
	return page, nil
}

// ListIncidentChanges returns changes in the configured window before the
// incident opened that share the incident target and location. Node changes are
// included only for the incident's node; cluster-wide changes are not attached.
func (p *Postgres) ListIncidentChanges(
	ctx context.Context,
	incident Incident,
	window time.Duration,
	limit int,
) ([]ChangeEvent, error) {
	if window <= 0 {
		window = time.Hour
	}
	if limit < 1 {
		limit = 20
	}
	from := incident.OpenedAt.Add(-window)
	to := incident.OpenedAt
	rows, err := p.db.QueryContext(ctx, `
		SELECT `+changeColumns+`
		FROM change_events
		WHERE target_id = $1
			AND occurred_at >= $2
			AND occurred_at <= $3
			AND (
				($4 <> '' AND $5 <> '' AND namespace = $4 AND (name = $5 OR labels->>'workload' = $5))
				OR ($4 <> '' AND $5 = '' AND namespace = $4)
				OR ($4 = '' AND $5 <> '' AND (name = $5 OR labels->>'workload' = $5))
				OR ($6 <> '' AND object_kind = 'Node' AND name = $6)
			)
		ORDER BY occurred_at DESC, id
		LIMIT $7
	`, incident.TargetID, from, to, incident.Namespace, incident.Workload, incident.Node, limit)
	if err != nil {
		return nil, fmt.Errorf("list incident changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	events := make([]ChangeEvent, 0, limit)
	for rows.Next() {
		event, scanErr := scanChange(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate incident changes: %w", err)
	}
	return events, nil
}

func (p *Postgres) DeleteChangeEventsBefore(ctx context.Context, before time.Time) (int, error) {
	result, err := p.db.ExecContext(ctx, `DELETE FROM change_events WHERE occurred_at < $1`, before.UTC())
	if err != nil {
		return 0, fmt.Errorf("delete change events: %w", err)
	}
	affected, _ := result.RowsAffected()
	return int(affected), nil
}

func scanChange(row rowScanner) (ChangeEvent, error) {
	return scanChangeWithTotal(row, nil)
}

func scanChangeWithTotal(row rowScanner, total *int) (ChangeEvent, error) {
	var event ChangeEvent
	var labels []byte
	dest := []any{
		&event.ID, &event.TargetID, &event.Kind, &event.ObjectKind, &event.Namespace,
		&event.Name, &event.ChangeType, &event.Summary, &event.Actor, &event.OccurredAt,
		&labels, &event.RawRef, &event.CreatedAt,
	}
	if total != nil {
		dest = append(dest, total)
	}
	if err := row.Scan(dest...); err != nil {
		return ChangeEvent{}, fmt.Errorf("scan change: %w", err)
	}
	event.OccurredAt = event.OccurredAt.UTC()
	event.CreatedAt = event.CreatedAt.UTC()
	if len(labels) > 0 {
		_ = json.Unmarshal(labels, &event.Labels)
	}
	if event.Labels == nil {
		event.Labels = map[string]string{}
	}
	return event, nil
}
