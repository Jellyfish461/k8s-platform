package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

func (p *Postgres) ListSuppressionRules(ctx context.Context) ([]SuppressionRuleRecord, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, name, description, enabled, priority, trigger_match, target_match,
			scope, reason, source_file, yaml, created_at, updated_at
		FROM suppression_rules
		ORDER BY priority DESC, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list suppression rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	records := make([]SuppressionRuleRecord, 0)
	for rows.Next() {
		var record SuppressionRuleRecord
		var trigger, target []byte
		if err := rows.Scan(
			&record.ID, &record.Name, &record.Description, &record.Enabled, &record.Priority,
			&trigger, &target, &record.Scope, &record.Reason, &record.SourceFile, &record.YAML,
			&record.CreatedAt, &record.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan suppression rule: %w", err)
		}
		record.Trigger = cloneJSON(trigger)
		record.Target = cloneJSON(target)
		record.CreatedAt = record.CreatedAt.UTC()
		record.UpdatedAt = record.UpdatedAt.UTC()
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list suppression rules: %w", err)
	}
	return records, nil
}

func (p *Postgres) UpsertSuppressionRules(ctx context.Context, records []SuppressionRuleRecord) (int, error) {
	if len(records) == 0 {
		return 0, nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin suppression rule seed transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, record := range records {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO suppression_rules (
				id, name, description, enabled, priority, trigger_match, target_match,
				scope, reason, source_file, yaml
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (id) DO UPDATE
			SET name = EXCLUDED.name,
				description = EXCLUDED.description,
				enabled = EXCLUDED.enabled,
				priority = EXCLUDED.priority,
				trigger_match = EXCLUDED.trigger_match,
				target_match = EXCLUDED.target_match,
				scope = EXCLUDED.scope,
				reason = EXCLUDED.reason,
				source_file = EXCLUDED.source_file,
				yaml = EXCLUDED.yaml,
				updated_at = now()
		`,
			record.ID,
			record.Name,
			record.Description,
			record.Enabled,
			record.Priority,
			jsonOrDefault(record.Trigger, "{}"),
			jsonOrDefault(record.Target, "{}"),
			record.Scope,
			record.Reason,
			record.SourceFile,
			record.YAML,
		); err != nil {
			return 0, fmt.Errorf("upsert suppression rule %s: %w", record.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit suppression rule seed transaction: %w", err)
	}
	return len(records), nil
}

func (p *Postgres) ApplySignalSuppressions(
	ctx context.Context,
	incidentID string,
	updates []SignalSuppression,
	maxSeverity func(...string) string,
) (Incident, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Incident{}, fmt.Errorf("begin signal suppression transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, signalSelect+`
		WHERE s.incident_id = $1
		ORDER BY s.first_seen ASC, s.id ASC
		FOR UPDATE
	`, incidentID)
	if err != nil {
		return Incident{}, fmt.Errorf("lock incident signals for suppression: %w", err)
	}
	signals := make([]Signal, 0)
	for rows.Next() {
		signal, scanErr := scanSignal(rows)
		if scanErr != nil {
			_ = rows.Close()
			return Incident{}, scanErr
		}
		signals = append(signals, signal)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return Incident{}, fmt.Errorf("lock incident signals for suppression: %w", err)
	}
	if err := rows.Close(); err != nil {
		return Incident{}, fmt.Errorf("close incident signals for suppression: %w", err)
	}

	var closedAt, sealedAt sql.NullTime
	var currentSeverity string
	err = tx.QueryRowContext(ctx, `
		SELECT closed_at, sealed_at, severity
		FROM incidents
		WHERE id = $1
		FOR UPDATE
	`, incidentID).Scan(&closedAt, &sealedAt, &currentSeverity)
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("lock incident for suppression: %w", err)
	}
	if closedAt.Valid || sealedAt.Valid {
		return Incident{}, ErrConflict
	}

	planned := planSignalSuppressions(signals, updates)
	for _, update := range planned {
		result, err := tx.ExecContext(ctx, `
			UPDATE signals
			SET suppressed = true,
				suppressed_by = $2,
				suppression_reason = $3,
				updated_at = now()
			WHERE id = $1
				AND incident_id = $4
				AND suppressed = false
				AND status = 'active'
		`, update.SignalID, nullString(update.SuppressedBy), nullString(update.Reason), incidentID)
		if err != nil {
			return Incident{}, fmt.Errorf("suppress signal %s: %w", update.SignalID, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return Incident{}, fmt.Errorf("count suppressed signal %s: %w", update.SignalID, err)
		}
		if affected == 0 {
			return Incident{}, ErrConflict
		}
		for index := range signals {
			if signals[index].ID != update.SignalID {
				continue
			}
			suppressedBy := update.SuppressedBy
			signals[index].Suppressed = true
			signals[index].SuppressedBy = &suppressedBy
			signals[index].SuppressionReason = update.Reason
			break
		}
	}

	incidentSeverity := severityAfterSuppression(signals, currentSeverity, maxSeverity)
	if incidentSeverity != "" && incidentSeverity != currentSeverity {
		if _, err := tx.ExecContext(ctx, `
			UPDATE incidents
			SET severity = $2,
				updated_at = now()
			WHERE id = $1
		`, incidentID, incidentSeverity); err != nil {
			return Incident{}, fmt.Errorf("update incident severity after suppression: %w", err)
		}
	}

	incident, err := scanIncident(tx.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, incidentID))
	if err != nil {
		return Incident{}, err
	}
	if err := tx.Commit(); err != nil {
		return Incident{}, fmt.Errorf("commit signal suppression transaction: %w", err)
	}
	return incident, nil
}

func planSignalSuppressions(signals []Signal, updates []SignalSuppression) []SignalSuppression {
	byID := make(map[string]Signal, len(signals))
	for _, signal := range signals {
		byID[signal.ID] = signal
	}

	candidates := make([]SignalSuppression, 0, len(updates))
	pendingTargets := make(map[string]bool, len(updates))
	for _, update := range updates {
		targetID := strings.TrimSpace(update.SignalID)
		upstreamID := strings.TrimSpace(update.SuppressedBy)
		if targetID == "" || upstreamID == "" || targetID == upstreamID {
			continue
		}
		if pendingTargets[targetID] {
			continue
		}
		target, ok := byID[targetID]
		if !ok || target.Status != "active" || target.Suppressed {
			continue
		}
		if !update.ExternalUpstream {
			upstream, ok := byID[upstreamID]
			if !ok || upstream.Status != "active" || upstream.Suppressed {
				continue
			}
		}
		candidates = append(candidates, SignalSuppression{
			SignalID:         targetID,
			SuppressedBy:     upstreamID,
			Reason:           strings.TrimSpace(update.Reason),
			ExternalUpstream: update.ExternalUpstream,
		})
		pendingTargets[targetID] = true
	}
	if len(candidates) == 0 {
		return nil
	}

	planned := make([]SignalSuppression, 0, len(candidates))
	suppressedTargets := make(map[string]bool, len(candidates))
	pending := candidates
	for len(pending) > 0 {
		progress := false
		next := make([]SignalSuppression, 0, len(pending))
		for _, candidate := range pending {
			if suppressedTargets[candidate.SuppressedBy] {
				continue
			}
			if !candidate.ExternalUpstream && pendingTargets[candidate.SuppressedBy] {
				next = append(next, candidate)
				continue
			}
			planned = append(planned, candidate)
			suppressedTargets[candidate.SignalID] = true
			progress = true
		}
		if !progress {
			break
		}
		pending = next
	}
	return planned
}

func severityAfterSuppression(
	signals []Signal,
	currentSeverity string,
	maxSeverity func(...string) string,
) string {
	if maxSeverity == nil {
		return currentSeverity
	}
	severities := make([]string, 0, len(signals))
	for _, signal := range signals {
		if signal.Status != "active" || signal.Suppressed {
			continue
		}
		if severity := strings.TrimSpace(signal.Severity); severity != "" {
			severities = append(severities, severity)
		}
	}
	if len(severities) == 0 {
		return currentSeverity
	}
	computed := strings.TrimSpace(maxSeverity(severities...))
	if computed == "" {
		return currentSeverity
	}
	return computed
}
