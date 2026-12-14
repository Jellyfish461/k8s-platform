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

func TestApplySuppressesDownstreamWhenMiddlewareUnhealthy(t *testing.T) {
	detail := store.IncidentDetail{
		Incident: store.Incident{
			ID: "inc-downstream", Status: "open", Severity: "critical",
			TargetID: "tgt-business", Namespace: "business", Workload: "checkout-api",
		},
		Signals: []store.Signal{{
			ID: "sig-downstream", IncidentID: "inc-downstream", Kind: "alert",
			Name: "HTTPErrorRateHigh", Severity: "critical", Status: "active",
			Namespace: "business", Workload: "checkout-api",
		}},
	}
	dependencies := &fakeDependencyStore{
		targets: map[string]store.Target{
			"tgt-business": {
				ID: "tgt-business", Kind: "cluster", Status: "connected",
				Profile: &store.ClusterProfile{DependencyEdges: []store.DependencyEdge{{
					Namespace: "business", Workload: "checkout-api",
					UpstreamKind: "middleware", Upstream: "order-mysql",
				}}},
			},
			"tgt-mysql": {
				ID: "tgt-mysql", Name: "order-mysql", Kind: "middleware",
				Type: "mysql", ClusterID: "tgt-business", Status: "degraded",
			},
		},
	}
	suppressions := &fakeSuppressionStore{}
	service := NewService(
		fakeIncidentReader{detail: detail},
		&fakeRuleStore{},
		suppressions,
		WithDependencies(dependencies),
	)
	if err := service.Apply(context.Background(), "inc-downstream"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 1 {
		t.Fatalf("updates = %+v, want 1", suppressions.updates)
	}
	update := suppressions.updates[0]
	if update.SignalID != "sig-downstream" || update.SuppressedBy != "tgt-mysql" {
		t.Fatalf("unexpected dependency suppression: %+v", update)
	}
	if update.Reason == "" {
		t.Fatal("expected dependency suppression reason")
	}
}

func TestApplyIgnoresDependencyWhenUpstreamHealthy(t *testing.T) {
	detail := store.IncidentDetail{
		Incident: store.Incident{
			ID: "inc-downstream", Status: "open", Severity: "critical",
			TargetID: "tgt-business", Namespace: "business", Workload: "checkout-api",
		},
		Signals: []store.Signal{{
			ID: "sig-downstream", IncidentID: "inc-downstream", Kind: "alert",
			Name: "HTTPErrorRateHigh", Severity: "critical", Status: "active",
			Namespace: "business", Workload: "checkout-api",
		}},
	}
	dependencies := &fakeDependencyStore{
		targets: map[string]store.Target{
			"tgt-business": {
				ID: "tgt-business", Kind: "cluster", Status: "connected",
				Profile: &store.ClusterProfile{DependencyEdges: []store.DependencyEdge{{
					Namespace: "business", Workload: "checkout-api",
					UpstreamKind: "middleware", Upstream: "order-mysql",
				}}},
			},
			"tgt-mysql": {
				ID: "tgt-mysql", Name: "order-mysql", Kind: "middleware",
				Type: "mysql", ClusterID: "tgt-business", Status: "connected",
			},
		},
	}
	suppressions := &fakeSuppressionStore{}
	service := NewService(
		fakeIncidentReader{detail: detail},
		&fakeRuleStore{},
		suppressions,
		WithDependencies(dependencies),
	)
	if err := service.Apply(context.Background(), "inc-downstream"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 0 {
		t.Fatalf("updates = %+v, want none", suppressions.updates)
	}
}

func TestApplySuppressesDownstreamWhenUpstreamWorkloadIncidentActive(t *testing.T) {
	detail := store.IncidentDetail{
		Incident: store.Incident{
			ID: "inc-downstream", Status: "open", Severity: "warning",
			TargetID: "tgt-business", Namespace: "business", Workload: "checkout-api",
		},
		Signals: []store.Signal{{
			ID: "sig-downstream", IncidentID: "inc-downstream", Kind: "alert",
			Name: "HTTPErrorRateHigh", Severity: "warning", Status: "active",
			Namespace: "business", Workload: "checkout-api",
		}},
	}
	dependencies := &fakeDependencyStore{
		targets: map[string]store.Target{
			"tgt-business": {
				ID: "tgt-business", Kind: "cluster", Status: "connected",
				Profile: &store.ClusterProfile{DependencyEdges: []store.DependencyEdge{{
					Namespace: "business", Workload: "checkout-api",
					UpstreamKind: "workload", Upstream: "order-api",
					UpstreamNamespace: "business",
				}}},
			},
		},
		incidents: store.IncidentPage{Items: []store.Incident{{
			ID: "inc-upstream", Status: "open", Namespace: "business", Workload: "order-api",
		}}},
	}
	suppressions := &fakeSuppressionStore{}
	service := NewService(
		fakeIncidentReader{detail: detail},
		&fakeRuleStore{},
		suppressions,
		WithDependencies(dependencies),
	)
	if err := service.Apply(context.Background(), "inc-downstream"); err != nil {
		t.Fatalf("apply suppression: %v", err)
	}
	if len(suppressions.updates) != 1 {
		t.Fatalf("updates = %+v, want 1", suppressions.updates)
	}
	if suppressions.updates[0].SuppressedBy != "inc-upstream" {
		t.Fatalf("unexpected upstream incident: %+v", suppressions.updates[0])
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

type fakeDependencyStore struct {
	targets   map[string]store.Target
	incidents store.IncidentPage
}

func (s *fakeDependencyStore) GetTarget(_ context.Context, id string) (store.Target, error) {
	target, ok := s.targets[id]
	if !ok {
		return store.Target{}, store.ErrNotFound
	}
	return target, nil
}

func (s *fakeDependencyStore) ListTargets(_ context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	items := make([]store.Target, 0, len(s.targets))
	for _, target := range s.targets {
		if filter.Kind != "" && target.Kind != filter.Kind {
			continue
		}
		items = append(items, target)
	}
	return store.TargetPage{Items: items, Total: len(items), Page: 1, PageSize: len(items)}, nil
}

func (s *fakeDependencyStore) ListIncidents(context.Context, store.IncidentFilter) (store.IncidentPage, error) {
	return s.incidents, nil
}

func stringPointer(value string) *string {
	return &value
}
