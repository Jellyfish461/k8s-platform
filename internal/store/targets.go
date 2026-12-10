package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const targetSelect = `
	SELECT
		id, name, kind, COALESCE(type, ''), address, COALESCE(port, 0),
		secret_ref, kubeconfig_path, prometheus_url, loki_url, status,
		last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels,
		created_at, updated_at
	FROM targets
`

type TargetRepository interface {
	ListTargets(ctx context.Context, filter TargetFilter) (TargetPage, error)
	GetTarget(ctx context.Context, id string) (Target, error)
	CreateTarget(ctx context.Context, input TargetInput) (Target, error)
	UpdateTarget(ctx context.Context, id string, input TargetInput) (Target, error)
	DeleteTarget(ctx context.Context, id string) error
	UpdateTargetStatus(ctx context.Context, id, status, lastError string, latencyMS int, checkedAt time.Time) error
	EnsureBusinessTarget(ctx context.Context, kubeconfigPath, prometheusURL, lokiURL string) error
}

type InspectionRepository interface {
	CreateInspectionReport(ctx context.Context, report InspectionReport, checks []InspectionCheck) (InspectionReport, error)
	FinishInspectionReport(ctx context.Context, id, status, summary string, finishedAt time.Time, findingsCount int) error
	RecordInspectionFinding(ctx context.Context, reportID, checkID, signalID, severity string) error
	ResolveInspectionFinding(ctx context.Context, checkID string) error
	ListInspectionReports(ctx context.Context, filter InspectionReportFilter) (InspectionReportPage, error)
	GetInspectionReport(ctx context.Context, id string) (InspectionReportDetail, error)
	DeleteInspectionReportsBefore(ctx context.Context, before time.Time) (int, error)
}

func (p *Postgres) ListTargets(ctx context.Context, filter TargetFilter) (TargetPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}

	where := make([]string, 0)
	args := make([]any, 0)
	placeholder := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if kind := strings.TrimSpace(filter.Kind); kind != "" {
		where = append(where, "kind = "+placeholder(kind))
	}
	if targetType := strings.TrimSpace(filter.Type); targetType != "" {
		where = append(where, "type = "+placeholder(targetType))
	}
	if status := strings.TrimSpace(filter.Status); status != "" {
		where = append(where, "status = "+placeholder(status))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM targets`+whereSQL, args...).Scan(&total); err != nil {
		return TargetPage{}, fmt.Errorf("count targets: %w", err)
	}

	queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := p.db.QueryContext(ctx,
		targetSelect+whereSQL+fmt.Sprintf(" ORDER BY kind ASC, name ASC, created_at ASC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2),
		queryArgs...,
	)
	if err != nil {
		return TargetPage{}, fmt.Errorf("list targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Target, 0)
	for rows.Next() {
		target, err := scanTarget(rows)
		if err != nil {
			return TargetPage{}, err
		}
		items = append(items, target)
	}
	if err := rows.Err(); err != nil {
		return TargetPage{}, fmt.Errorf("list targets: %w", err)
	}
	return TargetPage{Items: items, Total: total, Page: filter.Page, PageSize: filter.PageSize}, nil
}

func (p *Postgres) GetTarget(ctx context.Context, id string) (Target, error) {
	target, err := scanTarget(p.db.QueryRowContext(ctx, targetSelect+` WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, err
	}
	return target, nil
}

func (p *Postgres) CreateTarget(ctx context.Context, input TargetInput) (Target, error) {
	id := newID("tgt")
	if input.Labels == nil {
		input.Labels = map[string]string{}
	}
	target, err := scanTarget(p.db.QueryRowContext(ctx, `
		INSERT INTO targets (
			id, name, kind, type, address, port, secret_ref, kubeconfig_path,
			prometheus_url, loki_url, labels
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING
			id, name, kind, COALESCE(type, ''), address, COALESCE(port, 0),
			secret_ref, kubeconfig_path, prometheus_url, loki_url, status,
			last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels,
			created_at, updated_at
	`, id, strings.TrimSpace(input.Name), strings.TrimSpace(input.Kind), nullString(input.Type),
		input.Address, input.Port, encodeJSON(input.SecretRef), input.KubeconfigPath,
		input.PrometheusURL, input.LokiURL, encodeJSON(input.Labels),
	))
	if err != nil {
		return Target{}, fmt.Errorf("create target: %w", err)
	}
	return target, nil
}

func (p *Postgres) UpdateTarget(ctx context.Context, id string, input TargetInput) (Target, error) {
	if input.Labels == nil {
		input.Labels = map[string]string{}
	}
	target, err := scanTarget(p.db.QueryRowContext(ctx, `
		UPDATE targets
		SET name = $2,
			kind = $3,
			type = $4,
			address = $5,
			port = $6,
			secret_ref = $7,
			kubeconfig_path = $8,
			prometheus_url = $9,
			loki_url = $10,
			labels = $11,
			updated_at = now()
		WHERE id = $1
		RETURNING
			id, name, kind, COALESCE(type, ''), address, COALESCE(port, 0),
			secret_ref, kubeconfig_path, prometheus_url, loki_url, status,
			last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels,
			created_at, updated_at
	`, id, strings.TrimSpace(input.Name), strings.TrimSpace(input.Kind), nullString(input.Type),
		input.Address, input.Port, encodeJSON(input.SecretRef), input.KubeconfigPath,
		input.PrometheusURL, input.LokiURL, encodeJSON(input.Labels),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Target{}, ErrNotFound
	}
	if err != nil {
		return Target{}, fmt.Errorf("update target: %w", err)
	}
	return target, nil
}

func (p *Postgres) DeleteTarget(ctx context.Context, id string) error {
	var references int
	if err := p.db.QueryRowContext(ctx, `
		SELECT count(*)
		FROM incidents
		WHERE target_id = $1
	`, id).Scan(&references); err != nil {
		return fmt.Errorf("count target references: %w", err)
	}
	if references > 0 {
		return ErrConflict
	}
	result, err := p.db.ExecContext(ctx, `DELETE FROM targets WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete target: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count deleted targets: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) UpdateTargetStatus(
	ctx context.Context,
	id string,
	status string,
	lastError string,
	latencyMS int,
	checkedAt time.Time,
) error {
	result, err := p.db.ExecContext(ctx, `
		UPDATE targets
		SET status = $2,
			last_checked_at = $3,
			last_latency_ms = $4,
			last_error = $5,
			updated_at = now()
		WHERE id = $1
	`, id, status, checkedAt, latencyMS, lastError)
	if err != nil {
		return fmt.Errorf("update target status: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count target status update: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) EnsureBusinessTarget(ctx context.Context, kubeconfigPath, prometheusURL, lokiURL string) error {
	path := strings.TrimSpace(kubeconfigPath)
	if path == "" {
		path = "/run/secrets/kubeconfig"
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO targets (
			id, name, kind, kubeconfig_path, prometheus_url, loki_url, labels
		)
		VALUES ('tgt-business', 'business', 'cluster', $1, $2, $3, '{}'::jsonb)
		ON CONFLICT (id) DO UPDATE
		SET kubeconfig_path = CASE WHEN $1 <> '' THEN $1 ELSE targets.kubeconfig_path END,
			prometheus_url = CASE WHEN $2 <> '' THEN $2 ELSE targets.prometheus_url END,
			loki_url = CASE WHEN $3 <> '' THEN $3 ELSE targets.loki_url END,
			updated_at = now()
	`, path, strings.TrimSpace(prometheusURL), strings.TrimSpace(lokiURL))
	if err != nil {
		return fmt.Errorf("ensure business target: %w", err)
	}
	return nil
}

func scanTarget(row rowScanner) (Target, error) {
	var target Target
	var targetType sql.NullString
	var secretRef, labels []byte
	var lastCheckedAt sql.NullTime
	if err := row.Scan(
		&target.ID, &target.Name, &target.Kind, &targetType, &target.Address, &target.Port,
		&secretRef, &target.KubeconfigPath, &target.PrometheusURL, &target.LokiURL, &target.Status,
		&lastCheckedAt, &target.LastLatencyMS, &target.LastError, &labels,
		&target.CreatedAt, &target.UpdatedAt,
	); err != nil {
		return Target{}, fmt.Errorf("scan target: %w", err)
	}
	if targetType.Valid {
		target.Type = targetType.String
	}
	if lastCheckedAt.Valid {
		target.LastCheckedAt = timePointer(lastCheckedAt)
	}
	if len(secretRef) > 0 {
		var value TargetSecretRef
		if err := json.Unmarshal(secretRef, &value); err != nil {
			return Target{}, fmt.Errorf("decode target secret ref: %w", err)
		}
		target.SecretRef = &value
	}
	if len(labels) > 0 {
		if err := json.Unmarshal(labels, &target.Labels); err != nil {
			return Target{}, fmt.Errorf("decode target labels: %w", err)
		}
	}
	if target.Labels == nil {
		target.Labels = map[string]string{}
	}
	target.CreatedAt = target.CreatedAt.UTC()
	target.UpdatedAt = target.UpdatedAt.UTC()
	if target.LastCheckedAt != nil {
		*target.LastCheckedAt = target.LastCheckedAt.UTC()
	}
	return target, nil
}

func encodeJSON(value any) []byte {
	if value == nil {
		return []byte("null")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return []byte("null")
	}
	return encoded
}

func nullString(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return value
}
