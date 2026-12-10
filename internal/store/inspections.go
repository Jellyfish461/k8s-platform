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

const inspectionReportSelect = `
	SELECT
		id, target_id, target_name, target_type, status, started_at, finished_at,
		check_count, findings_count, duration_ms, summary, notes,
		retention_expires_at, created_at, updated_at
	FROM inspection_reports
`

const inspectionCheckSelect = `
	SELECT
		id, report_id, key, name, status, summary, detail, metric,
		observed, threshold, unit, details, created_at
	FROM inspection_checks
`

func (p *Postgres) CreateInspectionReport(
	ctx context.Context,
	report InspectionReport,
	checks []InspectionCheck,
) (InspectionReport, error) {
	if len(checks) == 0 {
		return InspectionReport{}, fmt.Errorf("inspection report requires at least one check")
	}
	report.ID = newID("insp")
	if report.Status == "" {
		report.Status = "ok"
	}
	report.Checks = make([]InspectionCheck, len(checks))
	copy(report.Checks, checks)
	report.CheckCount = len(checks)

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return InspectionReport{}, fmt.Errorf("begin inspection report transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	err = tx.QueryRowContext(ctx, `
		INSERT INTO inspection_reports (
			id, target_id, target_name, target_type, status, started_at, finished_at,
			check_count, findings_count, duration_ms, summary, notes, retention_expires_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, $9, $10, $11, $12)
		RETURNING created_at, updated_at
	`, report.ID, report.TargetID, report.TargetName, report.TargetType, report.Status,
		report.StartedAt, report.FinishedAt, report.CheckCount, report.DurationMS,
		report.Summary, report.Notes, report.RetentionExpiresAt,
	).Scan(&report.CreatedAt, &report.UpdatedAt)
	if err != nil {
		return InspectionReport{}, fmt.Errorf("insert inspection report: %w", err)
	}

	for index := range report.Checks {
		check := &report.Checks[index]
		check.ID = newID("chk")
		check.ReportID = report.ID
		check.CreatedAt = report.CreatedAt
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO inspection_checks (
				id, report_id, key, name, status, summary, detail, metric,
				observed, threshold, unit, details, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		`, check.ID, check.ReportID, check.Key, check.Name, check.Status, check.Summary,
			check.Detail, check.Metric, nullFloat(check.Observed), nullFloat(check.Threshold),
			check.Unit, encodeJSON(check.Details), check.CreatedAt,
		); err != nil {
			return InspectionReport{}, fmt.Errorf("insert inspection check %s: %w", check.Key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return InspectionReport{}, fmt.Errorf("commit inspection report: %w", err)
	}
	return report, nil
}

func (p *Postgres) FinishInspectionReport(
	ctx context.Context,
	id, status, summary string,
	finishedAt time.Time,
	findingsCount int,
) error {
	result, err := p.db.ExecContext(ctx, `
		UPDATE inspection_reports
		SET status = $2,
		    finished_at = $3,
		    duration_ms = GREATEST(0, EXTRACT(EPOCH FROM ($3 - started_at)) * 1000)::integer,
		    summary = $4,
		    findings_count = $5,
		    updated_at = now()
		WHERE id = $1
	`, id, status, finishedAt, summary, findingsCount)
	if err != nil {
		return fmt.Errorf("finish inspection report: %w", err)
	}
	if affected, rowsErr := result.RowsAffected(); rowsErr == nil && affected == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) RecordInspectionFinding(
	ctx context.Context,
	reportID, checkID, signalID, severity string,
) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO inspection_findings (id, report_id, check_id, signal_id, severity)
		VALUES ($1, $2, $3, $4, $5)
	`, newID("ifd"), reportID, checkID, signalID, severity)
	if err != nil {
		return fmt.Errorf("record inspection finding: %w", err)
	}
	return nil
}

func (p *Postgres) ResolveInspectionFinding(ctx context.Context, checkID string) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE inspection_findings
		SET resolved_at = now()
		WHERE check_id = $1 AND resolved_at IS NULL
	`, checkID)
	if err != nil {
		return fmt.Errorf("resolve inspection finding: %w", err)
	}
	return nil
}

func (p *Postgres) ListInspectionReports(
	ctx context.Context,
	filter InspectionReportFilter,
) (InspectionReportPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}

	where, args := inspectionReportWhere(filter)
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM inspection_reports`+whereSQL, args...).Scan(&total); err != nil {
		return InspectionReportPage{}, fmt.Errorf("count inspection reports: %w", err)
	}
	queryArgs := append(args, filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := p.db.QueryContext(ctx,
		inspectionReportSelect+whereSQL+fmt.Sprintf(
			" ORDER BY started_at DESC, id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2,
		), queryArgs...,
	)
	if err != nil {
		return InspectionReportPage{}, fmt.Errorf("list inspection reports: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]InspectionReport, 0)
	for rows.Next() {
		report, err := scanInspectionReport(rows)
		if err != nil {
			return InspectionReportPage{}, err
		}
		items = append(items, report)
	}
	if err := rows.Err(); err != nil {
		return InspectionReportPage{}, fmt.Errorf("list inspection reports: %w", err)
	}
	if len(items) > 0 {
		checks, err := p.inspectionChecksByReports(ctx, reportIDs(items))
		if err != nil {
			return InspectionReportPage{}, err
		}
		for index := range items {
			items[index].Checks = checks[items[index].ID]
		}
	}
	return InspectionReportPage{Items: items, Total: total, Page: filter.Page, PageSize: filter.PageSize}, nil
}

func (p *Postgres) GetInspectionReport(ctx context.Context, id string) (InspectionReportDetail, error) {
	report, err := scanInspectionReport(p.db.QueryRowContext(ctx, inspectionReportSelect+` WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return InspectionReportDetail{}, ErrNotFound
	}
	if err != nil {
		return InspectionReportDetail{}, err
	}
	checks, err := p.inspectionChecksByReports(ctx, []string{id})
	if err != nil {
		return InspectionReportDetail{}, err
	}
	report.Checks = checks[id]

	rows, err := p.db.QueryContext(ctx, signalSelect+`
		JOIN inspection_findings f ON f.signal_id = s.id
		WHERE f.report_id = $1
		ORDER BY f.created_at ASC, s.id ASC
	`, id)
	if err != nil {
		return InspectionReportDetail{}, fmt.Errorf("list inspection findings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	findings := make([]Signal, 0)
	for rows.Next() {
		signal, err := scanSignal(rows)
		if err != nil {
			return InspectionReportDetail{}, fmt.Errorf("scan inspection finding: %w", err)
		}
		findings = append(findings, signal)
	}
	if err := rows.Err(); err != nil {
		return InspectionReportDetail{}, fmt.Errorf("list inspection findings: %w", err)
	}
	return InspectionReportDetail{InspectionReport: report, Findings: findings}, nil
}

func (p *Postgres) DeleteInspectionReportsBefore(ctx context.Context, before time.Time) (int, error) {
	result, err := p.db.ExecContext(ctx, `DELETE FROM inspection_reports WHERE retention_expires_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("delete expired inspection reports: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count expired inspection reports: %w", err)
	}
	return int(affected), nil
}

func (p *Postgres) inspectionChecksByReports(ctx context.Context, reportIDs []string) (map[string][]InspectionCheck, error) {
	result := make(map[string][]InspectionCheck)
	rows, err := p.db.QueryContext(ctx, inspectionCheckSelect+`
		WHERE report_id = ANY($1)
		ORDER BY created_at ASC, key ASC
	`, reportIDs)
	if err != nil {
		return nil, fmt.Errorf("list inspection checks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		check, err := scanInspectionCheck(rows)
		if err != nil {
			return nil, err
		}
		result[check.ReportID] = append(result[check.ReportID], check)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list inspection checks: %w", err)
	}
	for _, reportID := range reportIDs {
		if result[reportID] == nil {
			result[reportID] = []InspectionCheck{}
		}
	}
	return result, nil
}

func inspectionReportWhere(filter InspectionReportFilter) ([]string, []any) {
	where := make([]string, 0)
	args := make([]any, 0)
	placeholder := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if targetID := strings.TrimSpace(filter.TargetID); targetID != "" {
		where = append(where, "target_id = "+placeholder(targetID))
	}
	if len(filter.Statuses) > 0 {
		statuses := make([]string, 0, len(filter.Statuses))
		for _, status := range filter.Statuses {
			switch strings.TrimSpace(status) {
			case "ok", "warn", "crit":
				statuses = append(statuses, strings.TrimSpace(status))
			}
		}
		if len(statuses) > 0 {
			where = append(where, "status = ANY("+placeholder(statuses)+")")
		}
	}
	if filter.From != nil {
		where = append(where, "started_at >= "+placeholder(*filter.From))
	}
	if filter.To != nil {
		where = append(where, "started_at <= "+placeholder(*filter.To))
	}
	return where, args
}

func reportIDs(reports []InspectionReport) []string {
	ids := make([]string, 0, len(reports))
	for _, report := range reports {
		ids = append(ids, report.ID)
	}
	return ids
}

func scanInspectionReport(row rowScanner) (InspectionReport, error) {
	var report InspectionReport
	if err := row.Scan(
		&report.ID, &report.TargetID, &report.TargetName, &report.TargetType, &report.Status,
		&report.StartedAt, &report.FinishedAt, &report.CheckCount, &report.FindingsCount,
		&report.DurationMS, &report.Summary, &report.Notes, &report.RetentionExpiresAt,
		&report.CreatedAt, &report.UpdatedAt,
	); err != nil {
		return InspectionReport{}, fmt.Errorf("scan inspection report: %w", err)
	}
	report.Checks = []InspectionCheck{}
	report.StartedAt = report.StartedAt.UTC()
	report.FinishedAt = report.FinishedAt.UTC()
	report.RetentionExpiresAt = report.RetentionExpiresAt.UTC()
	report.CreatedAt = report.CreatedAt.UTC()
	report.UpdatedAt = report.UpdatedAt.UTC()
	return report, nil
}

func scanInspectionCheck(row rowScanner) (InspectionCheck, error) {
	var check InspectionCheck
	var observed, threshold sql.NullFloat64
	var details []byte
	if err := row.Scan(
		&check.ID, &check.ReportID, &check.Key, &check.Name, &check.Status, &check.Summary,
		&check.Detail, &check.Metric, &observed, &threshold, &check.Unit, &details, &check.CreatedAt,
	); err != nil {
		return InspectionCheck{}, fmt.Errorf("scan inspection check: %w", err)
	}
	if observed.Valid {
		value := observed.Float64
		check.Observed = &value
	}
	if threshold.Valid {
		value := threshold.Float64
		check.Threshold = &value
	}
	if len(details) > 0 && string(details) != "null" {
		if err := json.Unmarshal(details, &check.Details); err != nil {
			return InspectionCheck{}, fmt.Errorf("decode inspection check details: %w", err)
		}
	}
	check.CreatedAt = check.CreatedAt.UTC()
	return check, nil
}

func nullFloat(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}
