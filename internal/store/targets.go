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
		secret_ref, kubeconfig_path, kube_context, COALESCE(cluster_id, ''), prometheus_url, loki_url, status,
		last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels, profile, alert_token_hash,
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
	UpdateTargetAlertTokenHash(ctx context.Context, id, tokenHash string) error
	EnsureClusterTarget(ctx context.Context, input BootstrapClusterTarget) error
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
			kube_context, cluster_id, prometheus_url, loki_url, labels, profile
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING
			id, name, kind, COALESCE(type, ''), address, COALESCE(port, 0),
			secret_ref, kubeconfig_path, kube_context, COALESCE(cluster_id, ''), prometheus_url, loki_url, status,
			last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels, profile, alert_token_hash,
			created_at, updated_at
	`, id, strings.TrimSpace(input.Name), strings.TrimSpace(input.Kind), nullString(input.Type),
		input.Address, nullPort(input.Port), encodeJSON(input.SecretRef), input.KubeconfigPath, input.KubeContext, nullString(input.ClusterID),
		input.PrometheusURL, input.LokiURL, encodeJSON(input.Labels), encodeProfile(input.Profile),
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
			kube_context = $9,
			cluster_id = $10,
			prometheus_url = $11,
			loki_url = $12,
			labels = $13,
			profile = $14,
			updated_at = now()
		WHERE id = $1
		RETURNING
			id, name, kind, COALESCE(type, ''), address, COALESCE(port, 0),
			secret_ref, kubeconfig_path, kube_context, COALESCE(cluster_id, ''), prometheus_url, loki_url, status,
			last_checked_at, COALESCE(last_latency_ms, 0), last_error, labels, profile, alert_token_hash,
			created_at, updated_at
	`, id, strings.TrimSpace(input.Name), strings.TrimSpace(input.Kind), nullString(input.Type),
		input.Address, nullPort(input.Port), encodeJSON(input.SecretRef), input.KubeconfigPath, input.KubeContext, nullString(input.ClusterID),
		input.PrometheusURL, input.LokiURL, encodeJSON(input.Labels), encodeProfile(input.Profile),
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

func (p *Postgres) UpdateTargetAlertTokenHash(ctx context.Context, id, tokenHash string) error {
	result, err := p.db.ExecContext(ctx, `
		UPDATE targets
		SET alert_token_hash = $2,
			updated_at = now()
		WHERE id = $1 AND kind = 'cluster'
	`, id, tokenHash)
	if err != nil {
		return fmt.Errorf("update target alert token: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count target alert token update: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) EnsureClusterTarget(ctx context.Context, input BootstrapClusterTarget) error {
	id := strings.TrimSpace(input.ID)
	if id == "" {
		return errors.New("bootstrap cluster target id is required")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = id
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO targets (
			id, name, kind, kubeconfig_path, kube_context, prometheus_url, loki_url, labels
		)
		VALUES ($1, $2, 'cluster', $3, $4, $5, $6, '{}'::jsonb)
		ON CONFLICT (id) DO UPDATE
		SET name = EXCLUDED.name,
			kubeconfig_path = CASE WHEN $3 <> '' THEN $3 ELSE targets.kubeconfig_path END,
			kube_context = CASE WHEN $4 <> '' THEN $4 ELSE targets.kube_context END,
			prometheus_url = CASE WHEN $5 <> '' THEN $5 ELSE targets.prometheus_url END,
			loki_url = CASE WHEN $6 <> '' THEN $6 ELSE targets.loki_url END,
			updated_at = now()
	`, id, name, strings.TrimSpace(input.KubeconfigPath), strings.TrimSpace(input.KubeContext),
		strings.TrimSpace(input.PrometheusURL), strings.TrimSpace(input.LokiURL))
	if err != nil {
		return fmt.Errorf("ensure cluster target: %w", err)
	}
	return nil
}

func scanTarget(row rowScanner) (Target, error) {
	var target Target
	var targetType sql.NullString
	var secretRef, labels, profile []byte
	var lastCheckedAt sql.NullTime
	if err := row.Scan(
		&target.ID, &target.Name, &target.Kind, &targetType, &target.Address, &target.Port,
		&secretRef, &target.KubeconfigPath, &target.KubeContext, &target.ClusterID,
		&target.PrometheusURL, &target.LokiURL, &target.Status,
		&lastCheckedAt, &target.LastLatencyMS, &target.LastError, &labels, &profile, &target.AlertTokenHash,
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
	if trimmed := strings.TrimSpace(string(profile)); trimmed != "" && trimmed != "{}" && trimmed != "null" {
		var value ClusterProfile
		if err := json.Unmarshal(profile, &value); err != nil {
			return Target{}, fmt.Errorf("decode target profile: %w", err)
		}
		target.Profile = &value
	}
	target.CreatedAt = target.CreatedAt.UTC()
	target.UpdatedAt = target.UpdatedAt.UTC()
	if target.LastCheckedAt != nil {
		*target.LastCheckedAt = target.LastCheckedAt.UTC()
	}
	if target.Kind == "cluster" {
		target.AlertIngressPath = "/api/v1/webhooks/alertmanager/" + target.ID
		target.AlertIngressConfigured = target.AlertTokenHash != ""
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

func encodeProfile(value *ClusterProfile) []byte {
	if value == nil {
		return []byte("{}")
	}
	return encodeJSON(value)
}

func nullString(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return value
}

func nullPort(value int) any {
	if value <= 0 {
		return nil
	}
	return value
}
