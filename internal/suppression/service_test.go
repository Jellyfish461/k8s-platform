package suppression

import (
	"context"
	"testing"
	"time"

	"k8s-platform/internal/store"
)

func TestSeedAndApplySuppression(t *testing.T) {
	ctx := context.Background()
	rules := &fakeRuleStore{}
	count, err := Seed(ctx, rules, BuiltinRulesFS())
	if err != nil {
		t.Fatalf("seed built-in rules: %v", err)
	}
	if count != 2 {
		t.Fatalf("seeded rules = %d, want 2", count)
	}

	target := store.Signal{
		ID:         "sig-pod",
		IncidentID: "inc-1",
		Kind:       "alert",
		Name:       "KubePodNotReady",
		Node:       "worker1",
		Severity:   "critical",
		Status:     "active",
	}
	detail := store.IncidentDetail{
		Incident: store.Incident{ID: "inc-1", Status: "open", Severity: "critical"},
		Signals: []store.Signal{
			{
				ID:         "sig-node",
				IncidentID: "inc-1",
				Kind:       "alert",
				Name:       "KubeNodeNotReady",
				Node:       "worker1",
				Severity:   "warning",
				Status:     "active",
			},
			target,
		},
	}
	suppressions := &fakeSuppressionStore{}
	service := NewService(fakeIncidentReader{detail: detail}, rules, suppressions)
	if err := service.Apply(ctx, "inc-1"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 1 {
		t.Fatalf("updates = %+v, want 1", suppressions.updates)
	}
	update := suppressions.updates[0]
	if update.SignalID != "sig-pod" || update.SuppressedBy != "sig-node" {
		t.Fatalf("unexpected update: %+v", update)
	}
	if update.Reason == "" {
		t.Fatal("expected suppression reason")
	}
	if !suppressions.called {
		t.Fatal("expected suppression store to be called")
	}
}

func TestApplyCorrectsSeverityForExistingSuppression(t *testing.T) {
	detail := store.IncidentDetail{
		Incident: store.Incident{ID: "inc-1", Status: "open", Severity: "critical"},
		Signals: []store.Signal{
			{
				ID:           "sig-suppressed",
				IncidentID:   "inc-1",
				Kind:         "alert",
				Name:         "KubePodNotReady",
				Severity:     "critical",
				Status:       "active",
				Suppressed:   true,
				SuppressedBy: stringPointer("sig-node"),
			},
			{
				ID:         "sig-upstream",
				IncidentID: "inc-1",
				Kind:       "event",
				Name:       "NodeNotReady",
				Severity:   "warning",
				Status:     "active",
			},
		},
	}
	suppressions := &fakeSuppressionStore{}
	service := NewService(fakeIncidentReader{detail: detail}, &fakeRuleStore{}, suppressions)
	if err := service.Apply(context.Background(), "inc-1"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 0 {
		t.Fatalf("updates = %+v, want none", suppressions.updates)
	}
	if !suppressions.called {
		t.Fatal("expected severity correction to call suppression store")
	}
}

func TestApplyIgnoresClosedIncident(t *testing.T) {
	closedAt := time.Now().UTC()
	detail := store.IncidentDetail{Incident: store.Incident{ID: "inc-1", ClosedAt: &closedAt}}
	suppressions := &fakeSuppressionStore{}
	service := NewService(fakeIncidentReader{detail: detail}, &fakeRuleStore{}, suppressions)
	if err := service.Apply(context.Background(), "inc-1"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 0 {
		t.Fatalf("updates = %+v, want none", suppressions.updates)
	}
	if suppressions.called {
		t.Fatal("closed incident must not call suppression store")
	}
}

type fakeIncidentReader struct {
	detail store.IncidentDetail
	err    error
}

func (r fakeIncidentReader) GetIncident(context.Context, string) (store.IncidentDetail, error) {
	return r.detail, r.err
}

type fakeRuleStore struct {
	records []store.SuppressionRuleRecord
}

func (s *fakeRuleStore) ListSuppressionRules(context.Context) ([]store.SuppressionRuleRecord, error) {
	return append([]store.SuppressionRuleRecord{}, s.records...), nil
}

func (s *fakeRuleStore) UpsertSuppressionRules(_ context.Context, records []store.SuppressionRuleRecord) (int, error) {
	index := make(map[string]int, len(s.records))
	for position, record := range s.records {
		index[record.ID] = position
	}
	for _, record := range records {
		if position, ok := index[record.ID]; ok {
			s.records[position] = record
			continue
		}
		s.records = append(s.records, record)
	}
	return len(records), nil
}

type fakeSuppressionStore struct {
	updates []store.SignalSuppression
	called  bool
}

func (s *fakeSuppressionStore) ApplySignalSuppressions(
	_ context.Context,
	_ string,
	updates []store.SignalSuppression,
	_ func(...string) string,
) (store.Incident, error) {
	s.called = true
	s.updates = append([]store.SignalSuppression{}, updates...)
	return store.Incident{}, nil
}

func stringPointer(value string) *string {
	return &value
}
