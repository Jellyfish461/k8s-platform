package inspection

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"k8s-platform/internal/convergence"
	"k8s-platform/internal/store"
)

func TestSchedulerRunOncePersistsReportAndFinding(t *testing.T) {
	repo := newFakeInspectionRepository()
	inspector := &fakeInspector{checks: []store.InspectionCheck{
		inspectionFinding("kafka.consumer_group_lag", "crit", 11000),
		inspectionFinding("kafka.under_replicated_partitions", "ok", 0),
	}}
	ingestor := &fakeIngestor{}
	scheduler := newTestScheduler(t, repo, inspector, ingestor, nil)
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

	reports, signals, err := scheduler.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("run once: %v", err)
	}
	if len(reports) != 1 || len(signals) != 1 {
		t.Fatalf("reports=%d signals=%d, want 1/1", len(reports), len(signals))
	}
	if reports[0].Status != "crit" || reports[0].FindingsCount != 1 || len(reports[0].Checks) != 2 {
		t.Fatalf("report = %+v", reports[0])
	}
	if ingestor.alerts[0].Kind != "finding" || ingestor.alerts[0].Source != "inspection" {
		t.Fatalf("finding input = %+v", ingestor.alerts[0])
	}
	if labels := ingestor.alerts[0].Labels; labels["check_item"] != "kafka.consumer_group_lag" || labels["target_type"] != "kafka" {
		t.Fatalf("finding labels must match rule vocabulary: %+v", labels)
	}
	if repo.finished[reports[0].ID] != 1 {
		t.Fatalf("report was not finished")
	}
	if len(repo.findings) != 1 {
		t.Fatalf("findings persisted = %d, want 1", len(repo.findings))
	}
}

func TestSchedulerRedisLockAllowsOnlyOneReplica(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	repo := newFakeInspectionRepository()
	inspector := &fakeInspector{delay: 100 * time.Millisecond, checks: []store.InspectionCheck{
		inspectionFinding("nginx.config", "ok", 0),
	}}
	ingestor := &fakeIngestor{}
	first := newTestScheduler(t, repo, inspector, ingestor, client)
	second := newTestScheduler(t, repo, inspector, ingestor, client)

	firstDone := make(chan error, 1)
	go func() {
		_, _, err := first.RunOnce(context.Background(), time.Now().UTC())
		firstDone <- err
	}()
	time.Sleep(20 * time.Millisecond)
	_, _, secondErr := second.RunOnce(context.Background(), time.Now().UTC())
	if !errors.Is(secondErr, ErrLocked) {
		t.Fatalf("second replica error = %v, want ErrLocked", secondErr)
	}
	if err := <-firstDone; err != nil {
		t.Fatalf("first replica run: %v", err)
	}
	if repo.created != 1 {
		t.Fatalf("reports created = %d, want 1", repo.created)
	}
}

func newTestScheduler(
	t *testing.T,
	repo Repository,
	inspector Inspector,
	ingestor Ingestor,
	client redis.UniversalClient,
) *Scheduler {
	t.Helper()
	if client == nil {
		server := miniredis.RunT(t)
		client = redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = client.Close() })
	}
	scheduler, err := NewScheduler(repo, inspector, ingestor, DefaultConfig(), client, nil)
	if err != nil {
		t.Fatalf("new scheduler: %v", err)
	}
	return scheduler
}

type fakeInspector struct {
	checks  []store.InspectionCheck
	details map[string]any
	err     error
	delay   time.Duration
}

func (inspector *fakeInspector) Inspect(ctx context.Context, _ store.Target, _ func(string) store.InspectionThreshold) ([]store.InspectionCheck, map[string]any, error) {
	if inspector.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(inspector.delay):
		}
	}
	return inspector.checks, inspector.details, inspector.err
}

func inspectionFinding(key, status string, observed float64) store.InspectionCheck {
	threshold := observed
	return store.InspectionCheck{
		Key: key, Name: key, Status: status, Summary: status,
		Detail: key, Metric: key, Observed: &observed, Threshold: &threshold,
	}
}

type fakeIngestor struct {
	alerts []store.AlertInput
}

func (f *fakeIngestor) SubmitFinding(_ context.Context, finding convergence.FindingSignal) (store.AlertIngest, error) {
	alert := finding.AlertInput()
	f.alerts = append(f.alerts, alert)
	signal := store.Signal{ID: "sig-finding-" + alert.Labels["check"], Fingerprint: alert.Fingerprint}
	return store.AlertIngest{Signal: signal}, nil
}

type fakeInspectionRepository struct {
	mu       sync.Mutex
	targets  []store.Target
	reports  []store.InspectionReport
	findings []store.InspectionFinding
	finished map[string]int
	created  int
}

func newFakeInspectionRepository() *fakeInspectionRepository {
	now := time.Date(2026, 12, 10, 7, 55, 0, 0, time.UTC)
	return &fakeInspectionRepository{
		targets: []store.Target{{
			ID:        "tgt-kafka",
			Name:      "orders-kafka",
			Kind:      "middleware",
			ClusterID: "tgt-business",
			Type:      "kafka",
			Address:   "kafka",
			Port:      9092,
			Status:    "connected",
			Labels:    map[string]string{},
			CreatedAt: now,
			UpdatedAt: now,
		}},
		finished: map[string]int{},
	}
}

func (f *fakeInspectionRepository) ListTargets(_ context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	items := make([]store.Target, 0)
	for _, target := range f.targets {
		if filter.Kind == "" || target.Kind == filter.Kind {
			items = append(items, target)
		}
	}
	return store.TargetPage{Items: items, Total: len(items), Page: 1, PageSize: 100}, nil
}

func (f *fakeInspectionRepository) GetTarget(_ context.Context, id string) (store.Target, error) {
	for _, target := range f.targets {
		if target.ID == id {
			return target, nil
		}
	}
	return store.Target{}, store.ErrNotFound
}

func (f *fakeInspectionRepository) CreateTarget(context.Context, store.TargetInput) (store.Target, error) {
	return store.Target{}, nil
}

func (f *fakeInspectionRepository) UpdateTarget(context.Context, string, store.TargetInput) (store.Target, error) {
	return store.Target{}, nil
}

func (f *fakeInspectionRepository) DeleteTarget(context.Context, string) error { return nil }

func (f *fakeInspectionRepository) UpdateTargetStatus(context.Context, string, string, string, int, time.Time) error {
	return nil
}

func (f *fakeInspectionRepository) EnsureClusterTarget(context.Context, store.BootstrapClusterTarget) error {
	return nil
}

func (f *fakeInspectionRepository) UpdateTargetAlertTokenHash(context.Context, string, string) error {
	return nil
}

func (f *fakeInspectionRepository) CreateInspectionReport(
	_ context.Context,
	report store.InspectionReport,
	checks []store.InspectionCheck,
) (store.InspectionReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created++
	report.ID = "insp-test"
	report.CreatedAt = report.StartedAt
	report.UpdatedAt = report.StartedAt
	report.Checks = append([]store.InspectionCheck{}, checks...)
	for index := range report.Checks {
		report.Checks[index].ID = "chk-test"
		report.Checks[index].ReportID = report.ID
	}
	f.reports = append(f.reports, report)
	return report, nil
}

func (f *fakeInspectionRepository) FinishInspectionReport(_ context.Context, id, _, _ string, _ time.Time, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished[id]++
	return nil
}

func (f *fakeInspectionRepository) RecordInspectionFinding(_ context.Context, reportID, checkID, signalID, severity string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.findings = append(f.findings, store.InspectionFinding{
		ReportID: reportID,
		CheckID:  checkID,
		SignalID: signalID,
		Severity: severity,
	})
	return nil
}

func (f *fakeInspectionRepository) ResolveInspectionFinding(context.Context, string) error {
	return nil
}

func (f *fakeInspectionRepository) ListInspectionReports(context.Context, store.InspectionReportFilter) (store.InspectionReportPage, error) {
	return store.InspectionReportPage{Items: f.reports, Total: len(f.reports)}, nil
}

func (f *fakeInspectionRepository) GetInspectionReport(context.Context, string) (store.InspectionReportDetail, error) {
	return store.InspectionReportDetail{InspectionReport: f.reports[0]}, nil
}

func (f *fakeInspectionRepository) DeleteInspectionReportsBefore(context.Context, time.Time) (int, error) {
	return 0, nil
}
