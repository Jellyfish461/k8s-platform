package situational

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

type fakeTargets struct {
	target store.Target
}

func (f fakeTargets) GetTarget(context.Context, string) (store.Target, error) {
	return f.target, nil
}

func (f fakeTargets) ListTargets(context.Context, store.TargetFilter) (store.TargetPage, error) {
	return store.TargetPage{Items: []store.Target{f.target}, Total: 1}, nil
}

type fakeIncidents struct {
	calls  int
	counts map[string]int
}

func (f *fakeIncidents) CountOpenIncidentsBySeverity(context.Context, string) (map[string]int, error) {
	f.calls++
	return f.counts, nil
}

type fakeInspections struct {
	reports store.InspectionReportPage
}

func (f fakeInspections) ListInspectionReports(context.Context, store.InspectionReportFilter) (store.InspectionReportPage, error) {
	return f.reports, nil
}

func TestCardIsDeterministicAndCached(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	checkedAt := now.Add(-time.Minute)
	incidents := &fakeIncidents{counts: map[string]int{"critical": 1, "warning": 2, "info": 3}}
	service := NewService(
		fakeTargets{target: store.Target{
			ID: "tgt-a", Name: "business", Kind: "cluster", Status: "connected",
			LastLatencyMS: 12, LastCheckedAt: &checkedAt,
		}},
		incidents,
		fakeInspections{reports: store.InspectionReportPage{Items: []store.InspectionReport{{
			Status: "warn", Summary: "2 项告警", FinishedAt: now.Add(-10 * time.Minute),
		}}}},
		WithClock(func() time.Time { return now }),
		WithTTL(time.Minute),
	)
	first, err := service.Card(context.Background(), "tgt-a")
	if err != nil {
		t.Fatalf("first card: %v", err)
	}
	if first.OpenIncidents.Total != 6 || first.LastInspection == nil || first.LastInspection.Status != "warn" {
		t.Fatalf("unexpected card: %+v", first)
	}
	second, err := service.Card(context.Background(), "tgt-a")
	if err != nil {
		t.Fatalf("second card: %v", err)
	}
	if incidents.calls != 1 {
		t.Fatalf("incident counter called %d times, want 1 (cache)", incidents.calls)
	}
	if first.Summary == "" || second.Summary != first.Summary {
		t.Fatalf("card summary is not deterministic: %q vs %q", first.Summary, second.Summary)
	}
}
