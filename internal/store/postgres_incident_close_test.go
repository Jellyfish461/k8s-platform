package store

import (
	"context"
	"slices"
	"strings"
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
	closedIDs, err := repository.CloseResolvedAlertIncidents(ctx, resolvedAt.Add(11*time.Minute), 10*time.Minute)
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
	if detail.Incident.Resolution != "所有告警信号已恢复超过 10分钟。" {
		t.Fatalf("close resolution = %q", detail.Incident.Resolution)
	}
	corpus, err := repository.GetKnowledgeEntry(ctx, "kb-corpus-"+incident.ID)
	if err != nil {
		t.Fatalf("get automatic incident corpus: %v", err)
	}
	if corpus.Status != "published" || corpus.IncidentRef != incident.ID || !strings.Contains(corpus.Body, "## 结果") {
		t.Fatalf("unexpected automatic incident corpus: %+v", corpus)
	}
}

func TestSignalOnlyAndMixedIncidentsCloseAutomatically(t *testing.T) {
	ctx := context.Background()
	dsn := testsupport.Postgres(t)
	repository, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })

	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	eventOnly := AlertInput{
		Fingerprint: "event-only-close", Kind: "event", Name: "FailedProbe",
		Message: "event only", Severity: "warning", Status: "firing",
		LastSeen: base, Labels: map[string]string{},
	}
	eventIncident, _, err := repository.CreateIncidentWithSignal(ctx, eventOnly, eventOnly.Fingerprint, nil, base)
	if err != nil {
		t.Fatalf("create event incident: %v", err)
	}
	findingOnly := eventOnly
	findingOnly.Fingerprint = "finding-only-close"
	findingOnly.Kind = "finding"
	findingOnly.Name = "MemoryHigh"
	findingIncident, _, err := repository.CreateIncidentWithSignal(ctx, findingOnly, findingOnly.Fingerprint, nil, base)
	if err != nil {
		t.Fatalf("create finding incident: %v", err)
	}
	mixedGroup := "mixed-close-group"
	mixedAlert := AlertInput{
		Fingerprint: "mixed-alert-close", Name: "MixedUnavailable", Message: "mixed alert",
		Severity: "warning", Status: "firing", Labels: map[string]string{},
	}
	mixedIncident, _, err := repository.CreateIncidentWithSignal(ctx, mixedAlert, mixedGroup, nil, base)
	if err != nil {
		t.Fatalf("create mixed incident: %v", err)
	}
	mixedEvent := mixedAlert
	mixedEvent.Fingerprint = "mixed-event-close"
	mixedEvent.Kind = "event"
	mixedEvent.Name = "MixedEvent"
	if _, _, err = repository.AttachSignalToIncident(ctx, mixedEvent, mixedIncident.ID, base, "warning"); err != nil {
		t.Fatalf("attach mixed event: %v", err)
	}
	resolved := mixedAlert
	resolved.Status = "resolved"
	resolved.StartsAt = base
	resolved.EndsAt = base.Add(time.Minute)
	if _, err = repository.IngestAlert(ctx, resolved); err != nil {
		t.Fatalf("resolve mixed alert: %v", err)
	}

	closedIDs, err := repository.CloseResolvedAlertIncidents(ctx, base.Add(11*time.Minute), 10*time.Minute)
	if err != nil {
		t.Fatalf("close incidents: %v", err)
	}
	slices.Sort(closedIDs)
	want := []string{eventIncident.ID, findingIncident.ID, mixedIncident.ID}
	slices.Sort(want)
	if !slices.Equal(closedIDs, want) {
		t.Fatalf("closed ids = %+v, want %+v", closedIDs, want)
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
