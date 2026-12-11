package store

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/testsupport"
)

func TestResolvedAlertIncidentClosesAutomatically(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })

	firstSeen := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	incident, _, err := repository.CreateIncidentWithSignal(ctx, AlertInput{
		Fingerprint: "auto-close-real", Name: "PodUnavailable", Summary: "Pod unavailable",
		Severity: "warning", Status: "firing", Labels: map[string]string{},
	}, "auto-close-real", nil, firstSeen)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	resolvedAt := firstSeen.Add(2 * time.Minute)
	if _, err := repository.IngestAlert(ctx, AlertInput{
		Fingerprint: "auto-close-real", Name: "PodUnavailable", Status: "resolved",
		StartsAt: firstSeen, EndsAt: resolvedAt,
	}); err != nil {
		t.Fatalf("resolve signal: %v", err)
	}
	closedIDs, err := repository.CloseResolvedAlertIncidents(ctx, resolvedAt.Add(11*time.Minute))
	if err != nil {
		t.Fatalf("close resolved incidents: %v", err)
	}
	if len(closedIDs) != 1 || closedIDs[0] != incident.ID {
		t.Fatalf("closed incident ids = %+v, want [%s]", closedIDs, incident.ID)
	}
	detail, err := repository.GetIncident(ctx, incident.ID)
	if err != nil {
		t.Fatalf("get closed incident: %v", err)
	}
	if detail.Incident.Status != "closed" || detail.Incident.CloseMethod != "automatic" || detail.Incident.ClosedAt == nil {
		t.Fatalf("closed incident = %+v", detail.Incident)
	}
}

func TestFindGroupIncidentPrefersMostRecentActive(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })
	base := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	query := AlertInput{GroupKey: "most-recent-group", Severity: "warning"}
	if _, _, err = repository.CreateIncidentWithSignal(ctx, query, query.GroupKey, nil, base); err != nil {
		t.Fatalf("create older incident: %v", err)
	}
	latest, _, err := repository.CreateIncidentWithSignal(ctx, query, query.GroupKey, nil, base.Add(time.Minute))
	if err != nil {
		t.Fatalf("create newer incident: %v", err)
	}
	joined, err := repository.FindGroupIncident(ctx, query, query.GroupKey, base)
	if err != nil || joined.ID != latest.ID {
		t.Fatalf("joined incident=%+v want=%s err=%v", joined, latest.ID, err)
	}
}
