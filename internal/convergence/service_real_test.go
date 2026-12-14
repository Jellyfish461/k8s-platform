package convergence

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
	"k8s-platform/internal/testsupport"
)

type countingDiagnoser struct {
	calls int
}

func (d *countingDiagnoser) Diagnose(ctx context.Context, incidentID string) (store.Diagnosis, error) {
	d.calls++
	return store.Diagnosis{IncidentID: incidentID, Source: "rules"}, nil
}

func TestConvergenceWindowsAndRecurrenceAgainstRealPostgres(t *testing.T) {
	dsn := testsupport.Postgres(t)
	repository, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })

	current := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	service := NewService(repository, nil, DefaultConfig(), WithClock(func() time.Time { return current }))
	alert := func(fingerprint string) store.AlertInput {
		return store.AlertInput{
			Fingerprint: fingerprint,
			Name:        "PodCrashLoop",
			Summary:     "Pod crash loops",
			Severity:    "critical",
			Status:      "firing",
			Labels:      map[string]string{"namespace": "business", "workload": "api"},
			Namespace:   "business",
			Workload:    "api",
		}
	}

	first, err := service.SubmitSignal(context.Background(), NewAlertSignal(alert("convergence-clock-real")))
	if err != nil {
		t.Fatalf("ingest first signal: %v", err)
	}
	if first.Incident == nil || first.Signal.Count != 1 {
		t.Fatalf("first ingest = %+v", first)
	}
	incidentID := first.Incident.ID

	current = current.Add(time.Minute)
	deduplicated, err := service.SubmitSignal(context.Background(), NewAlertSignal(alert("convergence-clock-real")))
	if err != nil {
		t.Fatalf("ingest deduplicated signal: %v", err)
	}
	if deduplicated.Incident == nil || deduplicated.Incident.ID != incidentID || deduplicated.Signal.Count != 2 {
		t.Fatalf("deduplicated ingest = %+v", deduplicated)
	}

	current = current.Add(150 * time.Second)
	grouped, err := service.SubmitSignal(context.Background(), NewAlertSignal(alert("convergence-related-real")))
	if err != nil {
		t.Fatalf("ingest grouped signal: %v", err)
	}
	if grouped.Incident == nil || grouped.Incident.ID != incidentID || grouped.Signal.Count != 1 {
		t.Fatalf("grouped ingest = %+v", grouped)
	}

	current = current.Add(11 * time.Minute)
	recurrent, err := service.SubmitSignal(context.Background(), NewAlertSignal(alert("convergence-clock-real")))
	if err != nil {
		t.Fatalf("ingest recurrent signal: %v", err)
	}
	if recurrent.Incident == nil || recurrent.Incident.ID == incidentID {
		t.Fatalf("recurrent ingest did not open a new incident: %+v", recurrent)
	}
	previous, err := repository.GetIncident(context.Background(), recurrent.Incident.ID)
	if err != nil {
		t.Fatalf("get recurrent incident: %v", err)
	}
	if len(previous.Incident.LinksToPrevious) != 1 || previous.Incident.LinksToPrevious[0] != incidentID {
		t.Fatalf("previous links = %+v", previous.Incident.LinksToPrevious)
	}
}

func TestResolvedAlertOnClosedIncidentSkipsDiagnosisAgainstRealPostgres(t *testing.T) {
	dsn := testsupport.Postgres(t)
	repository, err := store.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open isolated postgres: %v", err)
	}
	t.Cleanup(func() { _ = repository.Close() })

	current := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	diagnoser := &countingDiagnoser{}
	service := NewService(
		repository,
		nil,
		DefaultConfig(),
		WithClock(func() time.Time { return current }),
		WithDiagnoser(diagnoser),
	)
	alert := store.AlertInput{
		Fingerprint: "resolved-on-closed",
		Name:        "FaultHPAReplicasLow",
		Summary:     "replicas low",
		Severity:    "warning",
		Status:      "firing",
		Labels:      map[string]string{"namespace": "business", "workload": "fault-hpa"},
		Namespace:   "business",
		Workload:    "fault-hpa",
	}
	firing, err := service.SubmitSignal(context.Background(), NewAlertSignal(alert))
	if err != nil {
		t.Fatalf("ingest firing alert: %v", err)
	}
	if firing.Incident == nil {
		t.Fatalf("firing ingest did not open an incident: %+v", firing)
	}
	if diagnoser.calls != 1 {
		t.Fatalf("diagnoser calls after firing = %d, want 1", diagnoser.calls)
	}
	if _, err := repository.CloseIncident(context.Background(), firing.Incident.ID, "test cleanup"); err != nil {
		t.Fatalf("close incident: %v", err)
	}

	current = current.Add(time.Minute)
	resolved := alert
	resolved.Status = "resolved"
	resolved.EndsAt = current
	result, err := service.SubmitSignal(context.Background(), NewAlertSignal(resolved))
	if err != nil {
		t.Fatalf("ingest resolved alert on closed incident: %v", err)
	}
	if !result.Resolved {
		t.Fatalf("resolved ingest result = %+v", result)
	}
	if diagnoser.calls != 1 {
		t.Fatalf("diagnoser calls after resolved alert = %d, want 1", diagnoser.calls)
	}
}
