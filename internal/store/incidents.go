package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const incidentSelect = `
	SELECT
		i.id, i.title, i.status, i.severity, i.group_key,
		i.namespace, i.workload, i.node, i.target_id, i.target_name,
		i.summary, i.root_cause_tags, i.links_to_previous,
		i.opened_at, i.diagnosed_at, i.sealed_at, i.last_signal_at, i.closed_at, i.resolution,
		i.close_method,
		(SELECT count(*) FROM signals s WHERE s.incident_id = i.id),
		(SELECT count(*) FROM signals s WHERE s.incident_id = i.id AND s.suppressed),
		(SELECT count(*) FROM operations o WHERE o.incident_id = i.id),
		(SELECT count(*) FROM diagnoses d WHERE d.incident_id = i.id)
	FROM incidents i
`

const signalSelect = `
	SELECT
		s.id, COALESCE(s.incident_id, ''), s.kind, s.source, s.fingerprint, s.name, s.message,
		s.severity, s.status, s.count, s.suppressed, s.suppressed_by, COALESCE(s.suppression_reason, ''),
		s.fingerprint_window_start, s.labels, s.annotations, s.namespace, s.workload, s.node, s.pod,
		s.target_id, s.first_seen, s.last_seen, s.resolved_at, s.created_at, s.raw_ref,
		s.event_raw_count
	FROM signals s
`

func incidentGroupMatchSQL(start int) string {
	groupKey := fmt.Sprintf("$%d", start)
	namespace := fmt.Sprintf("$%d", start+1)
	workload := fmt.Sprintf("$%d", start+2)
	node := fmt.Sprintf("$%d", start+3)
	return fmt.Sprintf(`(
	(%[1]s <> '' AND i.group_key = %[1]s)
	OR (%[2]s <> '' AND EXISTS (
		SELECT 1 FROM signals group_signal
		WHERE group_signal.incident_id = i.id AND group_signal.namespace = %[2]s
	))
	OR (%[3]s <> '' AND EXISTS (
		SELECT 1 FROM signals group_signal
		WHERE group_signal.incident_id = i.id AND group_signal.workload = %[3]s
	))
	OR (%[4]s <> '' AND EXISTS (
		SELECT 1 FROM signals group_signal
		WHERE group_signal.incident_id = i.id AND group_signal.node = %[4]s
	))
)`, groupKey, namespace, workload, node)
}

func newID(prefix string) string {
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return fmt.Sprintf("%s-%s-%d", prefix, time.Now().UTC().Format("20060102"), time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s-%s", prefix, time.Now().UTC().Format("20060102"), hex.EncodeToString(random))
}

func (p *Postgres) IngestAlert(ctx context.Context, alert AlertInput) (AlertIngest, error) {
	if alert.Fingerprint == "" {
		return AlertIngest{}, errors.New("alert fingerprint is required")
	}
	if alert.Labels == nil {
		alert.Labels = map[string]string{}
	}
	if alert.Annotations == nil {
		alert.Annotations = map[string]string{}
	}

	now := time.Now().UTC()
	firstSeen := alert.StartsAt.UTC()
	if firstSeen.IsZero() {
		firstSeen = now
	}

	if alert.Status == "resolved" {
		return p.resolveAlert(ctx, alert, firstSeen, now)
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return AlertIngest{}, fmt.Errorf("begin alert transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	incident, err := insertIncident(ctx, tx, alert, alert.GroupKey, nil, firstSeen)
	if err != nil {
		return AlertIngest{}, err
	}
	signal, err := insertSignal(ctx, tx, alert, &incident.ID, "active", firstSeen, &now, nil)
	if err != nil {
		return AlertIngest{}, err
	}
	incident.SignalCount = 1
	if err := tx.Commit(); err != nil {
		return AlertIngest{}, fmt.Errorf("commit alert transaction: %w", err)
	}

	return AlertIngest{Incident: &incident, Signal: signal}, nil
}

func (p *Postgres) resolveAlert(ctx context.Context, alert AlertInput, firstSeen, now time.Time) (AlertIngest, error) {
	resolvedAt := alert.EndsAt.UTC()
	if resolvedAt.IsZero() {
		resolvedAt = now
	}
	if resolvedAt.Before(firstSeen) {
		resolvedAt = now
	}

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return AlertIngest{}, fmt.Errorf("begin resolve transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var signalID string
	var incidentID sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, incident_id
		FROM signals
		WHERE fingerprint = $1
		ORDER BY last_seen DESC
		LIMIT 1
	`, alert.Fingerprint).Scan(&signalID, &incidentID)
	if errors.Is(err, sql.ErrNoRows) {
		signal, insertErr := insertSignal(ctx, tx, alert, nil, "resolved", firstSeen, nil, &resolvedAt)
		if insertErr != nil {
			return AlertIngest{}, insertErr
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return AlertIngest{}, fmt.Errorf("commit resolve transaction: %w", commitErr)
		}
		return AlertIngest{Signal: signal, Resolved: true}, nil
	}
	if err != nil {
		return AlertIngest{}, fmt.Errorf("find alert signal: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE signals
		SET status = 'resolved',
		    resolved_at = $2,
		    last_seen = GREATEST(last_seen, $2),
		    updated_at = now()
		WHERE id = $1
	`, signalID, resolvedAt); err != nil {
		return AlertIngest{}, fmt.Errorf("resolve alert signal: %w", err)
	}

	if incidentID.Valid {
		if _, err := tx.ExecContext(ctx, `
			UPDATE incidents
			SET last_signal_at = GREATEST(last_signal_at, $2),
			    updated_at = now()
			WHERE id = $1
		`, incidentID.String, resolvedAt); err != nil {
			return AlertIngest{}, fmt.Errorf("update incident after resolve: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return AlertIngest{}, fmt.Errorf("commit resolve transaction: %w", err)
	}
	return AlertIngest{Resolved: true, Signal: Signal{ID: signalID, IncidentID: incidentID.String}}, nil
}

func insertIncident(ctx context.Context, tx *sql.Tx, alert AlertInput, groupKey string, linksToPrevious []string, openedAt time.Time) (Incident, error) {
	title := strings.TrimSpace(alert.Summary)
	if title == "" {
		title = strings.TrimSpace(alert.Name)
	}
	if title == "" {
		title = "未命名告警"
	}
	summary := strings.TrimSpace(alert.Message)
	if summary == title {
		summary = ""
	}

	id := newID("inc")
	if linksToPrevious == nil {
		linksToPrevious = []string{}
	}
	links, err := json.Marshal(linksToPrevious)
	if err != nil {
		return Incident{}, fmt.Errorf("encode incident links: %w", err)
	}
	var diagnosedAt, sealedAt, closedAt sql.NullTime
	var incident Incident
	var roots, storedLinks []byte
	err = tx.QueryRowContext(ctx, `
		INSERT INTO incidents (
			id, title, status, severity, group_key, namespace, workload, node,
			target_id, summary, root_cause_tags, links_to_previous, opened_at, last_signal_at
		)
			VALUES ($1, $2, 'open', $3, $4, $5, $6, $7, $8, $9, '[]'::jsonb, $11::jsonb, $10, $10)
		RETURNING
			id, title, status, severity, group_key, namespace, workload, node,
			target_id, target_name, summary, root_cause_tags, links_to_previous,
			opened_at, diagnosed_at, sealed_at, last_signal_at, closed_at, resolution
	`, id, title, alert.Severity, groupKey, alert.Namespace, alert.Workload, alert.Node, alert.TargetID, summary, openedAt, links).Scan(
		&incident.ID, &incident.Title, &incident.Status, &incident.Severity, &incident.GroupKey,
		&incident.Namespace, &incident.Workload, &incident.Node, &incident.TargetID, &incident.TargetName,
		&incident.Summary, &roots, &storedLinks,
		&incident.OpenedAt, &diagnosedAt, &sealedAt, &incident.LastSignalAt, &closedAt, &incident.Resolution,
	)
	if err != nil {
		return Incident{}, fmt.Errorf("insert incident: %w", err)
	}
	incident.OpenedAt = incident.OpenedAt.UTC()
	incident.LastSignalAt = incident.LastSignalAt.UTC()
	incident.DiagnosedAt = timePointer(diagnosedAt)
	incident.SealedAt = timePointer(sealedAt)
	incident.ClosedAt = timePointer(closedAt)
	incident.RootCauseTags = decodeStringArray(roots)
	incident.LinksToPrevious = decodeStringArray(storedLinks)
	incident.SignalCount = 0
	incident.SuppressedSignalCount = 0
	incident.OperationCount = 0
	incident.DiagnosisCount = 0
	return incident, nil
}

func insertSignal(
	ctx context.Context,
	tx *sql.Tx,
	alert AlertInput,
	incidentID *string,
	status string,
	firstSeen time.Time,
	windowStart *time.Time,
	resolvedAt *time.Time,
) (Signal, error) {
	labels, err := json.Marshal(alert.Labels)
	if err != nil {
		return Signal{}, fmt.Errorf("encode alert labels: %w", err)
	}
	annotations, err := json.Marshal(alert.Annotations)
	if err != nil {
		return Signal{}, fmt.Errorf("encode alert annotations: %w", err)
	}

	kind := strings.TrimSpace(alert.Kind)
	if kind == "" {
		kind = "alert"
	}
	source := strings.TrimSpace(alert.Source)
	if source == "" {
		source = "alertmanager"
	}
	count := alert.Count
	if count < 1 {
		count = 1
	}
	lastSeen := firstSeen
	if !alert.LastSeen.IsZero() && alert.LastSeen.After(lastSeen) {
		lastSeen = alert.LastSeen.UTC()
	}
	if resolvedAt != nil && resolvedAt.After(lastSeen) {
		lastSeen = resolvedAt.UTC()
	}
	signal := Signal{
		ID:            newID("sig"),
		Kind:          kind,
		Source:        source,
		Fingerprint:   alert.Fingerprint,
		Name:          alert.Name,
		Message:       alert.Message,
		Severity:      alert.Severity,
		Status:        status,
		Count:         count,
		Labels:        alert.Labels,
		Annotations:   alert.Annotations,
		Namespace:     alert.Namespace,
		Workload:      alert.Workload,
		Node:          alert.Node,
		Pod:           alert.Pod,
		TargetID:      alert.TargetID,
		FirstSeen:     firstSeen,
		LastSeen:      lastSeen,
		ResolvedAt:    resolvedAt,
		RawRef:        alert.RawRef,
		EventRawCount: 0,
	}
	if kind == "event" {
		signal.EventRawCount = count
	}
	if incidentID != nil {
		signal.IncidentID = *incidentID
	}

	var nullableIncident any
	if incidentID != nil {
		nullableIncident = *incidentID
	}
	var nullableResolved any
	if resolvedAt != nil {
		nullableResolved = *resolvedAt
	}
	var nullableWindowStart any
	if windowStart != nil {
		nullableWindowStart = *windowStart
		signal.FingerprintWindowFrom = windowStart
	}

	err = tx.QueryRowContext(ctx, `
                INSERT INTO signals (
                        id, incident_id, kind, source, fingerprint, name, message, severity, status,
                        count, labels, annotations, namespace, workload, node, pod, target_id,
                        fingerprint_window_start, first_seen, last_seen, resolved_at, raw_ref,
                        event_raw_count
                )
                        VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
		RETURNING created_at
        `, signal.ID, nullableIncident, kind, source, signal.Fingerprint, signal.Name, signal.Message, signal.Severity, signal.Status,
		signal.Count, labels, annotations, signal.Namespace, signal.Workload, signal.Node, signal.Pod, signal.TargetID,
		nullableWindowStart, signal.FirstSeen, signal.LastSeen, nullableResolved, signal.RawRef,
		signal.EventRawCount,
	).Scan(&signal.CreatedAt)
	if err != nil {
		return Signal{}, fmt.Errorf("insert signal: %w", err)
	}
	signal.CreatedAt = signal.CreatedAt.UTC()
	signal.FirstSeen = signal.FirstSeen.UTC()
	signal.LastSeen = signal.LastSeen.UTC()
	return signal, nil
}

func (p *Postgres) FindRecentSignal(ctx context.Context, fingerprint string, since time.Time) (Signal, error) {
	row := p.db.QueryRowContext(ctx, signalSelect+`
		JOIN incidents i ON i.id = s.incident_id
		WHERE s.fingerprint = $1
			AND s.status = 'active'
			AND COALESCE(s.fingerprint_window_start, s.last_seen) >= $2
			AND i.sealed_at IS NULL
			AND i.closed_at IS NULL
		ORDER BY s.last_seen DESC, s.id DESC
		LIMIT 1
	`, fingerprint, since)
	signal, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, err
	}
	return signal, nil
}

func (p *Postgres) GetSignal(ctx context.Context, id string) (Signal, error) {
	row := p.db.QueryRowContext(ctx, signalSelect+` WHERE s.id = $1`, id)
	signal, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, err
	}
	return signal, nil
}

func (p *Postgres) RecordSignalHit(
	ctx context.Context,
	signalID string,
	lastSeen, windowStart time.Time,
	signalSeverity, incidentSeverity string,
) (Signal, Incident, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("begin signal hit transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	row := tx.QueryRowContext(ctx, `
		UPDATE signals
		SET count = count + 1,
			last_seen = GREATEST(last_seen, $2),
			fingerprint_window_start = COALESCE(fingerprint_window_start, $3),
			severity = $4,
			updated_at = now()
		WHERE id = $1
		RETURNING
			id, COALESCE(incident_id, ''), kind, source, fingerprint, name, message,
			severity, status, count, suppressed, suppressed_by, COALESCE(suppression_reason, ''),
			fingerprint_window_start, labels, annotations, namespace, workload, node, pod,
			target_id, first_seen, last_seen, resolved_at, created_at, raw_ref,
			event_raw_count
	`, signalID, lastSeen, windowStart, signalSeverity)
	signal, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, Incident{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, Incident{}, err
	}
	if signal.IncidentID == "" {
		return Signal{}, Incident{}, fmt.Errorf("signal %s has no incident", signalID)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE incidents
		SET severity = $2,
			last_signal_at = GREATEST(last_signal_at, $3),
			updated_at = now()
		WHERE id = $1
			AND sealed_at IS NULL
			AND closed_at IS NULL
	`, signal.IncidentID, incidentSeverity, lastSeen); err != nil {
		return Signal{}, Incident{}, fmt.Errorf("update incident after signal hit: %w", err)
	}

	incident, err := scanIncident(tx.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, signal.IncidentID))
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, Incident{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, Incident{}, err
	}
	if err := tx.Commit(); err != nil {
		return Signal{}, Incident{}, fmt.Errorf("commit signal hit transaction: %w", err)
	}
	return signal, incident, nil
}

func (p *Postgres) FindGroupIncident(ctx context.Context, alert AlertInput, groupKey string, since time.Time) (Incident, error) {
	incident, err := scanIncident(p.db.QueryRowContext(ctx, incidentSelect+`
		WHERE i.status IN ('open', 'diagnosed')
			AND i.sealed_at IS NULL
			AND i.closed_at IS NULL
			AND i.last_signal_at >= $1
			AND `+incidentGroupMatchSQL(2)+`
		ORDER BY i.last_signal_at DESC, i.opened_at DESC, i.id DESC
		LIMIT 1
	`, since, groupKey, alert.Namespace, alert.Workload, alert.Node))
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, err
	}
	return incident, nil
}

func (p *Postgres) FindPreviousIncident(ctx context.Context, alert AlertInput, groupKey string) (Incident, error) {
	incident, err := scanIncident(p.db.QueryRowContext(ctx, incidentSelect+`
		WHERE `+incidentGroupMatchSQL(1)+`
			AND (i.sealed_at IS NOT NULL OR i.closed_at IS NOT NULL)
		ORDER BY COALESCE(i.closed_at, i.sealed_at, i.last_signal_at) DESC, i.id DESC
		LIMIT 1
	`, groupKey, alert.Namespace, alert.Workload, alert.Node))
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, err
	}
	return incident, nil
}

func (p *Postgres) SealIdleIncidents(ctx context.Context, idleBefore time.Time, sealWindow time.Duration) (int, error) {
	result, err := p.db.ExecContext(ctx, `
		UPDATE incidents
		SET sealed_at = last_signal_at + ($2::double precision * interval '1 second'),
			updated_at = now()
		WHERE sealed_at IS NULL
			AND closed_at IS NULL
			AND last_signal_at < $1
	`, idleBefore, sealWindow.Seconds())
	if err != nil {
		return 0, fmt.Errorf("seal idle incidents: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count sealed incidents: %w", err)
	}
	return int(affected), nil
}

func (p *Postgres) CloseResolvedAlertIncidents(ctx context.Context, resolvedBefore time.Time) ([]string, error) {
	rows, err := p.db.QueryContext(ctx, `
		WITH closeable AS (
			SELECT i.id
			FROM incidents i
			JOIN signals alert_signal ON alert_signal.incident_id = i.id AND alert_signal.kind = 'alert'
			WHERE i.closed_at IS NULL
			  AND NOT EXISTS (
			      SELECT 1 FROM signals active_signal
			      WHERE active_signal.incident_id = i.id AND active_signal.status = 'active'
			  )
			GROUP BY i.id
			HAVING max(alert_signal.resolved_at) < $1
		), closed AS (
			UPDATE incidents i
			SET status = 'closed',
			    closed_at = now(),
			    close_method = 'automatic',
			    resolution = '所有告警信号已恢复超过 10 分钟。',
			    updated_at = now()
			FROM closeable
			WHERE i.id = closeable.id
			RETURNING i.id
		)
		SELECT id FROM closed ORDER BY id
	`, resolvedBefore)
	if err != nil {
		return nil, fmt.Errorf("close resolved alert incidents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan closed incident: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate closed incidents: %w", err)
	}
	return ids, nil
}

func (p *Postgres) CloseIncident(ctx context.Context, id, resolution string) (Incident, error) {
	resolution = strings.TrimSpace(resolution)
	if resolution == "" {
		return Incident{}, errors.New("incident resolution is required")
	}
	if _, err := p.db.ExecContext(ctx, `
		UPDATE incidents
		SET status = 'closed',
		    closed_at = now(),
		    close_method = 'manual',
		    resolution = $2,
		    updated_at = now()
		WHERE id = $1 AND closed_at IS NULL
	`, id, resolution); err != nil {
		return Incident{}, fmt.Errorf("close incident: %w", err)
	}

	incident, err := scanIncident(p.db.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, fmt.Errorf("load closed incident: %w", err)
	}
	if incident.CloseMethod != "manual" {
		return Incident{}, ErrConflict
	}
	return incident, nil
}

func (p *Postgres) CreateIncidentWithSignal(
	ctx context.Context,
	alert AlertInput,
	groupKey string,
	linksToPrevious []string,
	observedAt time.Time,
) (Incident, Signal, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Incident{}, Signal{}, fmt.Errorf("begin incident transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	incident, err := insertIncident(ctx, tx, alert, groupKey, linksToPrevious, observedAt)
	if err != nil {
		return Incident{}, Signal{}, err
	}
	firstSeen := alert.StartsAt.UTC()
	if firstSeen.IsZero() {
		firstSeen = observedAt
	}
	signal, err := insertSignal(ctx, tx, alert, &incident.ID, "active", firstSeen, &observedAt, nil)
	if err != nil {
		return Incident{}, Signal{}, err
	}
	incident.SignalCount = 1
	if err := tx.Commit(); err != nil {
		return Incident{}, Signal{}, fmt.Errorf("commit incident transaction: %w", err)
	}
	return incident, signal, nil
}

func (p *Postgres) AttachSignalToIncident(
	ctx context.Context,
	alert AlertInput,
	incidentID string,
	observedAt time.Time,
	incidentSeverity string,
) (Incident, Signal, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Incident{}, Signal{}, fmt.Errorf("begin attach transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var status string
	var sealedAt, closedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT status, sealed_at, closed_at
		FROM incidents
		WHERE id = $1
		FOR UPDATE
	`, incidentID).Scan(&status, &sealedAt, &closedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Incident{}, Signal{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, Signal{}, fmt.Errorf("lock incident for attach: %w", err)
	}
	if status == "closed" || sealedAt.Valid || closedAt.Valid {
		return Incident{}, Signal{}, ErrConflict
	}

	firstSeen := alert.StartsAt.UTC()
	if firstSeen.IsZero() {
		firstSeen = observedAt
	}
	signal, err := insertSignal(ctx, tx, alert, &incidentID, "active", firstSeen, &observedAt, nil)
	if err != nil {
		return Incident{}, Signal{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE incidents
		SET severity = $2,
			last_signal_at = GREATEST(last_signal_at, $3),
			updated_at = now()
		WHERE id = $1
	`, incidentID, incidentSeverity, observedAt); err != nil {
		return Incident{}, Signal{}, fmt.Errorf("update incident after attach: %w", err)
	}
	incident, err := scanIncident(tx.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, incidentID))
	if err != nil {
		return Incident{}, Signal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Incident{}, Signal{}, fmt.Errorf("commit attach transaction: %w", err)
	}
	return incident, signal, nil
}

func (p *Postgres) ListIncidents(ctx context.Context, filter IncidentFilter) (IncidentPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 100 {
		filter.PageSize = 100
	}

	where, args := buildIncidentWhere(filter)

	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM incidents i`+where, args...).Scan(&total); err != nil {
		return IncidentPage{}, fmt.Errorf("count incidents: %w", err)
	}

	countFilter := filter
	countFilter.Statuses = nil
	countFilter.Severities = nil
	countWhere, countArgs := buildIncidentWhere(countFilter)
	var counts IncidentCounts
	if err := p.db.QueryRowContext(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE i.status = 'open'),
			count(*) FILTER (WHERE i.status = 'diagnosed'),
			count(*) FILTER (WHERE i.status = 'closed'),
			count(*) FILTER (WHERE i.severity = 'critical'),
			count(*) FILTER (WHERE i.severity = 'warning'),
			count(*) FILTER (WHERE i.severity = 'info')
		FROM incidents i
	`+countWhere, countArgs...).Scan(
		&counts.Total, &counts.Open, &counts.Diagnosed, &counts.Closed,
		&counts.Critical, &counts.Warning, &counts.Info,
	); err != nil {
		return IncidentPage{}, fmt.Errorf("count incident facets: %w", err)
	}

	queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	query := incidentSelect + where + " ORDER BY " + incidentOrder(filter.Sort) +
		fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	rows, err := p.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return IncidentPage{}, fmt.Errorf("list incidents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Incident, 0)
	for rows.Next() {
		incident, err := scanIncident(rows)
		if err != nil {
			return IncidentPage{}, err
		}
		items = append(items, incident)
	}
	if err := rows.Err(); err != nil {
		return IncidentPage{}, fmt.Errorf("list incidents: %w", err)
	}

	return IncidentPage{
		Items:     items,
		Total:     total,
		Page:      filter.Page,
		PageSize:  filter.PageSize,
		Counts:    counts,
		ServerNow: time.Now().UTC(),
	}, nil
}

func buildIncidentWhere(filter IncidentFilter) (string, []any) {
	clauses := make([]string, 0)
	args := make([]any, 0)
	placeholder := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}

	if filter.From != nil {
		clauses = append(clauses, "i.opened_at >= "+placeholder(*filter.From))
	}
	if filter.To != nil {
		clauses = append(clauses, "i.opened_at <= "+placeholder(*filter.To))
	}
	if len(filter.Statuses) > 0 {
		clauses = append(clauses, "i.status = ANY("+placeholder(filter.Statuses)+")")
	}
	if len(filter.Severities) > 0 {
		clauses = append(clauses, "i.severity = ANY("+placeholder(filter.Severities)+")")
	}
	if len(filter.Namespaces) > 0 {
		clauses = append(clauses, "i.namespace = ANY("+placeholder(filter.Namespaces)+")")
	}
	if len(filter.Workloads) > 0 {
		clauses = append(clauses, "i.workload = ANY("+placeholder(filter.Workloads)+")")
	}
	if len(filter.Nodes) > 0 {
		clauses = append(clauses, "i.node = ANY("+placeholder(filter.Nodes)+")")
	}
	if filter.TargetID != "" {
		clauses = append(clauses, "i.target_id = "+placeholder(filter.TargetID))
	}
	if len(filter.SignalKinds) > 0 {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM signals s WHERE s.incident_id = i.id AND s.kind = ANY("+placeholder(filter.SignalKinds)+"))")
	}
	if len(filter.Sources) > 0 {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM signals s WHERE s.incident_id = i.id AND s.source = ANY("+placeholder(filter.Sources)+"))")
	}
	for _, tag := range filter.RootCauseTags {
		clauses = append(clauses, "EXISTS (SELECT 1 FROM jsonb_array_elements_text(i.root_cause_tags) AS root_tag WHERE root_tag = "+placeholder(tag)+")")
	}
	if filter.Query != "" {
		pattern := "%" + filter.Query + "%"
		p := placeholder(pattern)
		clauses = append(clauses, fmt.Sprintf(
			"(i.id ILIKE %s OR i.title ILIKE %s OR i.group_key ILIKE %s OR i.namespace ILIKE %s OR i.workload ILIKE %s OR i.summary ILIKE %s OR i.root_cause_tags::text ILIKE %s)",
			p, p, p, p, p, p, p,
		))
	}

	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func incidentOrder(sortKey string) string {
	switch sortKey {
	case "opened_at_asc":
		return "i.opened_at ASC, i.id ASC"
	case "severity_desc":
		return "CASE i.severity WHEN 'critical' THEN 3 WHEN 'warning' THEN 2 ELSE 1 END DESC, i.opened_at DESC"
	case "last_signal_at_desc":
		return "i.last_signal_at DESC, i.opened_at DESC"
	default:
		return "i.opened_at DESC, i.id DESC"
	}
}

func scanIncident(row rowScanner) (Incident, error) {
	var incident Incident
	var roots, links []byte
	var diagnosedAt, sealedAt, closedAt sql.NullTime
	err := row.Scan(
		&incident.ID, &incident.Title, &incident.Status, &incident.Severity, &incident.GroupKey,
		&incident.Namespace, &incident.Workload, &incident.Node, &incident.TargetID, &incident.TargetName,
		&incident.Summary, &roots, &links,
		&incident.OpenedAt, &diagnosedAt, &sealedAt, &incident.LastSignalAt, &closedAt, &incident.Resolution,
		&incident.CloseMethod,
		&incident.SignalCount, &incident.SuppressedSignalCount, &incident.OperationCount,
		&incident.DiagnosisCount,
	)
	if err != nil {
		return Incident{}, fmt.Errorf("scan incident: %w", err)
	}
	incident.OpenedAt = incident.OpenedAt.UTC()
	incident.LastSignalAt = incident.LastSignalAt.UTC()
	incident.DiagnosedAt = timePointer(diagnosedAt)
	incident.SealedAt = timePointer(sealedAt)
	incident.ClosedAt = timePointer(closedAt)
	incident.RootCauseTags = decodeStringArray(roots)
	incident.LinksToPrevious = decodeStringArray(links)
	return incident, nil
}

func (p *Postgres) GetIncident(ctx context.Context, id string) (IncidentDetail, error) {
	row := p.db.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, id)
	incident, err := scanIncident(row)
	if errors.Is(err, sql.ErrNoRows) {
		return IncidentDetail{}, ErrNotFound
	}
	if err != nil {
		return IncidentDetail{}, err
	}

	signals, err := p.listIncidentSignals(ctx, id)
	if err != nil {
		return IncidentDetail{}, err
	}
	operations, err := p.listIncidentOperations(ctx, id)
	if err != nil {
		return IncidentDetail{}, err
	}
	diagnoses, err := p.listIncidentDiagnoses(ctx, id)
	if err != nil {
		return IncidentDetail{}, err
	}

	timeline := make([]IncidentTimelineEntry, 0, len(signals)+len(operations)+len(diagnoses)+1)
	for _, signal := range signals {
		statusLabel := "活跃"
		if signal.Status == "resolved" {
			statusLabel = "已恢复"
		}
		timeline = append(timeline, IncidentTimelineEntry{
			ID:       "tl-" + signal.ID,
			Type:     "signal",
			At:       signal.FirstSeen,
			Title:    signal.Name + " " + statusLabel,
			Detail:   signal.Message,
			Severity: signal.Severity,
			RefID:    signal.ID,
			Status:   signal.Status,
		})
	}
	for _, operation := range operations {
		timeline = append(timeline, IncidentTimelineEntry{
			ID:     "tl-" + operation.ID,
			Type:   "operation",
			At:     operation.CreatedAt,
			Title:  "工具调用 " + operation.Tool,
			Detail: operation.Status,
			Actor:  operation.Initiator,
			RefID:  operation.ID,
			Status: operation.Status,
		})
	}
	for _, diagnosis := range diagnoses {
		title := "规则诊断"
		if diagnosis.Source == "agent" {
			title = "Agent 诊断"
		}
		timeline = append(timeline, IncidentTimelineEntry{
			ID:     "tl-" + diagnosis.ID,
			Type:   "diagnosis",
			At:     diagnosis.CreatedAt,
			Title:  title,
			Detail: diagnosis.Summary,
			RefID:  diagnosis.ID,
			Status: diagnosis.Source,
		})
	}
	if incident.ClosedAt != nil {
		timeline = append(timeline, IncidentTimelineEntry{
			ID:     "tl-closure-" + incident.ID,
			Type:   "closure",
			At:     *incident.ClosedAt,
			Title:  "故障关闭",
			Detail: incident.Resolution,
			Status: "closed",
		})
	}
	sort.SliceStable(timeline, func(i, j int) bool {
		return timeline[i].At.Before(timeline[j].At)
	})

	return IncidentDetail{
		Incident:   incident,
		Signals:    signals,
		Diagnoses:  diagnoses,
		Timeline:   timeline,
		Operations: operations,
	}, nil
}

func (p *Postgres) listIncidentSignals(ctx context.Context, incidentID string) ([]Signal, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT
			id, COALESCE(incident_id, ''), kind, source, fingerprint, name, message,
			severity, status, count, suppressed, suppressed_by, COALESCE(suppression_reason, ''),
			fingerprint_window_start, labels, annotations, namespace, workload, node, pod,
                        target_id, first_seen, last_seen, resolved_at, created_at, raw_ref,
                        event_raw_count
		FROM signals
		WHERE incident_id = $1
		ORDER BY first_seen ASC, id ASC
	`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list incident signals: %w", err)
	}
	defer func() { _ = rows.Close() }()

	signals := make([]Signal, 0)
	for rows.Next() {
		signal, err := scanSignal(rows)
		if err != nil {
			return nil, err
		}
		signals = append(signals, signal)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incident signals: %w", err)
	}
	return signals, nil
}

func scanSignal(row rowScanner) (Signal, error) {
	var signal Signal
	var suppressedBy sql.NullString
	var windowStart, resolvedAt sql.NullTime
	var labels, annotations []byte
	err := row.Scan(
		&signal.ID, &signal.IncidentID, &signal.Kind, &signal.Source, &signal.Fingerprint,
		&signal.Name, &signal.Message, &signal.Severity, &signal.Status, &signal.Count,
		&signal.Suppressed, &suppressedBy, &signal.SuppressionReason, &windowStart,
		&labels, &annotations, &signal.Namespace, &signal.Workload, &signal.Node, &signal.Pod,
		&signal.TargetID, &signal.FirstSeen, &signal.LastSeen, &resolvedAt, &signal.CreatedAt,
		&signal.RawRef, &signal.EventRawCount,
	)
	if err != nil {
		return Signal{}, fmt.Errorf("scan signal: %w", err)
	}
	if suppressedBy.Valid {
		signal.SuppressedBy = &suppressedBy.String
	}
	signal.FingerprintWindowFrom = timePointer(windowStart)
	signal.ResolvedAt = timePointer(resolvedAt)
	signal.Labels = decodeStringMap(labels)
	signal.Annotations = decodeStringMap(annotations)
	signal.FirstSeen = signal.FirstSeen.UTC()
	signal.LastSeen = signal.LastSeen.UTC()
	signal.CreatedAt = signal.CreatedAt.UTC()
	return signal, nil
}

func (p *Postgres) listIncidentOperations(ctx context.Context, incidentID string) ([]Operation, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, tool, params, target, initiator, incident_id, status, result, auto, created_at, updated_at
		FROM operations
		WHERE incident_id = $1
		ORDER BY created_at ASC
	`, incidentID)
	if err != nil {
		return nil, fmt.Errorf("list incident operations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	operations := make([]Operation, 0)
	for rows.Next() {
		operation, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list incident operations: %w", err)
	}
	return operations, nil
}

func (p *Postgres) CreateOperation(ctx context.Context, input OperationInput) (Operation, error) {
	if strings.TrimSpace(input.Tool) == "" {
		return Operation{}, errors.New("operation tool is required")
	}
	if strings.TrimSpace(input.Initiator) == "" {
		return Operation{}, errors.New("operation initiator is required")
	}
	if len(input.Params) == 0 {
		input.Params = json.RawMessage(`{}`)
	}
	if len(input.Target) == 0 {
		input.Target = json.RawMessage(`{}`)
	}

	row := p.db.QueryRowContext(ctx, `
		INSERT INTO operations (id, tool, params, target, initiator, incident_id, status, auto)
		VALUES ($1, $2, $3, $4, $5, $6, 'executing', $7)
		RETURNING id, tool, params, target, initiator, incident_id, status, result, auto, created_at, updated_at
	`, newID("op"), input.Tool, []byte(input.Params), []byte(input.Target), input.Initiator, input.IncidentID, input.Auto)
	operation, err := scanOperation(row)
	if err != nil {
		return Operation{}, fmt.Errorf("create operation: %w", err)
	}
	return operation, nil
}

func (p *Postgres) CompleteOperation(ctx context.Context, id, status, result string) (Operation, error) {
	switch status {
	case "succeeded", "failed":
	default:
		return Operation{}, fmt.Errorf("invalid operation completion status %q", status)
	}
	row := p.db.QueryRowContext(ctx, `
		UPDATE operations
		SET status = $2, result = $3, updated_at = now()
		WHERE id = $1
		RETURNING id, tool, params, target, initiator, incident_id, status, result, auto, created_at, updated_at
	`, id, status, result)
	operation, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	if err != nil {
		return Operation{}, fmt.Errorf("complete operation: %w", err)
	}
	return operation, nil
}

func decodeStringArray(raw []byte) []string {
	result := make([]string, 0)
	if len(raw) == 0 {
		return result
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return []string{}
	}
	if result == nil {
		return []string{}
	}
	return result
}

func decodeStringMap(raw []byte) map[string]string {
	result := make(map[string]string)
	if len(raw) == 0 {
		return result
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return map[string]string{}
	}
	if result == nil {
		return map[string]string{}
	}
	return result
}

func timePointer(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	utc := value.Time.UTC()
	return &utc
}
