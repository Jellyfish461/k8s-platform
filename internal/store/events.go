package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/incidents"
)

func (p *Postgres) FindActiveSignal(ctx context.Context, fingerprint string) (Signal, error) {
	row := p.db.QueryRowContext(ctx, signalSelect+`
		JOIN incidents i ON i.id = s.incident_id
		WHERE s.fingerprint = $1
			AND s.kind = 'event'
			AND s.status = 'active'
			AND `+incidentOpenPredicate("i")+`
		ORDER BY s.last_seen DESC, s.id DESC
		LIMIT 1
	`, fingerprint)
	signal, err := scanSignal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, err
	}
	return signal, nil
}

func (p *Postgres) RecordEventOccurrence(
	ctx context.Context,
	signalID, rawRef string,
	rawCount int,
	lastSeen time.Time,
	message string,
	signalSeverity string,
	incidentSeverity string,
) (Signal, Incident, error) {
	if rawCount < 1 {
		rawCount = 1
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("begin event update transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingCount, existingRawCount int
	var existingRawRef string
	err = tx.QueryRowContext(ctx, `
		SELECT count, event_raw_count, raw_ref
		FROM signals
		WHERE id = $1
			AND status = 'active'
		FOR UPDATE
	`, signalID).Scan(&existingCount, &existingRawCount, &existingRawRef)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, Incident{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("lock event signal: %w", err)
	}

	rawRef = strings.TrimSpace(rawRef)
	existingRawRef = strings.TrimSpace(existingRawRef)
	newCount, newRawCount := nextEventCount(existingCount, existingRawCount, existingRawRef, rawRef, rawCount)

	result, err := tx.ExecContext(ctx, `
		UPDATE signals
		SET count = $2,
			event_raw_count = $3,
			raw_ref = CASE WHEN $4 <> '' THEN $4 ELSE raw_ref END,
			last_seen = GREATEST(last_seen, $5),
			message = CASE WHEN $6 <> '' THEN $6 ELSE message END,
			severity = $7,
			updated_at = now()
		WHERE id = $1
			AND status = 'active'
	`, signalID, newCount, newRawCount, rawRef, lastSeen, strings.TrimSpace(message), signalSeverity)
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("update event occurrence: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("count event occurrence update: %w", err)
	}
	if affected == 0 {
		return Signal{}, Incident{}, ErrNotFound
	}

	signal, err := scanSignal(tx.QueryRowContext(ctx, signalSelect+` WHERE s.id = $1`, signalID))
	if err != nil {
		return Signal{}, Incident{}, err
	}
	if signal.IncidentID == "" {
		return Signal{}, Incident{}, fmt.Errorf("event signal %s has no incident", signalID)
	}

	var status string
	var sealedAt, closedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT status, sealed_at, closed_at
		FROM incidents
		WHERE id = $1
		FOR UPDATE
	`, signal.IncidentID).Scan(&status, &sealedAt, &closedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Signal{}, Incident{}, ErrNotFound
	}
	if err != nil {
		return Signal{}, Incident{}, fmt.Errorf("lock event incident: %w", err)
	}
	if !incidents.CanReceiveSignal(status) {
		return Signal{}, Incident{}, ErrConflict
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE incidents
		SET severity = $2,
			last_signal_at = GREATEST(last_signal_at, $3),
			updated_at = now()
		WHERE id = $1
	`, signal.IncidentID, incidentSeverity, lastSeen); err != nil {
		return Signal{}, Incident{}, fmt.Errorf("update incident after event: %w", err)
	}
	incident, err := scanIncident(tx.QueryRowContext(ctx, incidentSelect+` WHERE i.id = $1`, signal.IncidentID))
	if err != nil {
		return Signal{}, Incident{}, err
	}
	if err := tx.Commit(); err != nil {
		return Signal{}, Incident{}, fmt.Errorf("commit event update transaction: %w", err)
	}
	return signal, incident, nil
}

func nextEventCount(existingCount, existingRawCount int, existingRawRef, rawRef string, rawCount int) (int, int) {
	rawRef = strings.TrimSpace(rawRef)
	existingRawRef = strings.TrimSpace(existingRawRef)
	if rawCount < 1 {
		rawCount = 1
	}
	newCount := existingCount
	newRawCount := existingRawCount
	switch {
	case rawRef == "" || existingRawRef == "":
		if rawCount > newCount {
			newCount = rawCount
		}
		if rawCount > newRawCount {
			newRawCount = rawCount
		}
	case rawRef == existingRawRef:
		delta := rawCount - existingRawCount
		if delta < 0 {
			delta = 0
		}
		newCount = existingCount + delta
		if rawCount > newRawCount {
			newRawCount = rawCount
		}
	default:
		newCount = existingCount + rawCount
		newRawCount = rawCount
	}
	return newCount, newRawCount
}

func (p *Postgres) ListEvents(ctx context.Context, filter EventFilter) (EventPage, error) {
	if filter.Limit < 1 {
		filter.Limit = 100
	}
	if filter.Limit > 500 {
		filter.Limit = 500
	}

	where := []string{"s.kind = 'event'"}
	args := make([]any, 0)
	placeholder := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if namespace := strings.TrimSpace(filter.Namespace); namespace != "" {
		where = append(where, "s.namespace = "+placeholder(namespace))
	}
	if pod := strings.TrimSpace(filter.Pod); pod != "" {
		where = append(where, "s.pod = "+placeholder(pod))
	}
	if targetID := strings.TrimSpace(filter.TargetID); targetID != "" {
		where = append(where, "s.target_id = "+placeholder(targetID))
	}
	if filter.From != nil {
		where = append(where, "s.last_seen >= "+placeholder(*filter.From))
	}
	if filter.To != nil {
		where = append(where, "s.last_seen <= "+placeholder(*filter.To))
	}
	clause := " WHERE " + strings.Join(where, " AND ")

	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM signals s`+clause, args...).Scan(&total); err != nil {
		return EventPage{}, fmt.Errorf("count events: %w", err)
	}

	queryArgs := append(append([]any{}, args...), filter.Limit)
	rows, err := p.db.QueryContext(ctx,
		signalSelect+clause+fmt.Sprintf(" ORDER BY s.last_seen DESC, s.id DESC LIMIT $%d", len(args)+1),
		queryArgs...,
	)
	if err != nil {
		return EventPage{}, fmt.Errorf("list events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Signal, 0)
	for rows.Next() {
		signal, err := scanSignal(rows)
		if err != nil {
			return EventPage{}, err
		}
		items = append(items, signal)
	}
	if err := rows.Err(); err != nil {
		return EventPage{}, fmt.Errorf("list events: %w", err)
	}
	return EventPage{Items: items, Total: total}, nil
}
