package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"k8s-platform/internal/inspection"
	"k8s-platform/internal/store"
)

func TestInspectionReportAPIAuthAndRetrieval(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	reports := &fakeInspectionAPIRepository{reports: []store.InspectionReport{{
		ID:                 "insp-api-1",
		TargetID:           "tgt-redis",
		TargetName:         "cache",
		TargetType:         "redis",
		Status:             "crit",
		StartedAt:          time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
		FinishedAt:         time.Date(2026, 12, 10, 8, 0, 1, 0, time.UTC),
		CheckCount:         1,
		FindingsCount:      1,
		DurationMS:         1000,
		RetentionExpiresAt: time.Date(2027, 3, 10, 8, 0, 0, 0, time.UTC),
		Checks: []store.InspectionCheck{{
			ID: "chk-api-1", ReportID: "insp-api-1", Key: "redis.memory_used_ratio",
			Name: "Redis 内存使用率", Status: "crit", Summary: "90.0%",
		}},
	}}, detail: store.InspectionReportDetail{
		InspectionReport: store.InspectionReport{ID: "insp-api-1", Status: "crit"},
		Findings:         []store.Signal{{ID: "sig-api-1", IncidentID: "inc-api-1", Kind: "finding", Source: "inspection"}},
	}}
	runner := &fakeInspectionRunner{reports: []store.InspectionReport{{ID: "insp-run-1"}}}
	router := NewServer(harness.repo, harness.signer, harness.optsForInspection(reports, runner))

	unauthorized := performRequest(router, http.MethodGet, "/api/v1/inspection-reports", "", "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list status = %d, want 401", unauthorized.Code)
	}

	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	list := performRequest(router, http.MethodGet, "/api/v1/inspection-reports?status=crit&target_id=tgt-redis", token, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", list.Code, list.Body.String())
	}
	var page store.InspectionReportPage
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != "insp-api-1" {
		t.Fatalf("page = %+v", page)
	}
	if len(page.Items[0].Checks) != 1 || page.Items[0].Checks[0].Key != "redis.memory_used_ratio" {
		t.Fatalf("list checks = %+v", page.Items[0].Checks)
	}

	detail := performRequest(router, http.MethodGet, "/api/v1/inspection-reports/insp-api-1", token, "")
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	var report store.InspectionReportDetail
	if err := json.Unmarshal(detail.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(report.Findings) != 1 || report.Findings[0].Source != "inspection" {
		t.Fatalf("detail findings = %+v", report.Findings)
	}
	if missing := performRequest(router, http.MethodGet, "/api/v1/inspection-reports/missing", token, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", missing.Code)
	}
}

func TestInspectionSchedulerTriggerRequiresInternalToken(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	runner := &fakeInspectionRunner{reports: []store.InspectionReport{{ID: "insp-run-1"}}, findings: []store.Signal{{ID: "sig-run-1"}}}
	router := NewServer(harness.repo, harness.signer, harness.optsForInspection(&fakeInspectionAPIRepository{}, runner))

	unauthorized := performRequest(router, http.MethodPost, "/api/v1/internal/inspections/run", "not-internal", "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("invalid internal token status = %d, want 401", unauthorized.Code)
	}

	run := performRequest(router, http.MethodPost, "/api/v1/internal/inspections/run", harness.internalToken, "")
	if run.Code != http.StatusOK {
		t.Fatalf("run status = %d, body = %s", run.Code, run.Body.String())
	}
	var response struct {
		Reports  int `json:"reports"`
		Findings int `json:"findings"`
	}
	if err := json.Unmarshal(run.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if response.Reports != 1 || response.Findings != 1 || runner.calls != 1 {
		t.Fatalf("run response=%+v calls=%d", response, runner.calls)
	}

	runner.err = inspection.ErrLocked
	locked := performRequest(router, http.MethodPost, "/api/v1/internal/inspections/run", harness.internalToken, "")
	if locked.Code != http.StatusConflict {
		t.Fatalf("locked status = %d, want 409", locked.Code)
	}
}

func (h *testHarness) optsForInspection(
	reports store.InspectionRepository,
	runner inspection.Runner,
) Options {
	return Options{
		Version:       "test",
		CORSOrigins:   []string{"http://localhost:5173"},
		InternalToken: h.internalToken,
		SessionSigner: h.sessionSigner,
		AgentClient:   h.agentClient,
		Converger:     h.converger,
		Targets:       nil,
		Observability: h.observability,
		Inspections:   reports,
		InspectionRun: runner,
	}
}

type fakeInspectionAPIRepository struct {
	mu      sync.Mutex
	reports []store.InspectionReport
	detail  store.InspectionReportDetail
}

func (f *fakeInspectionAPIRepository) ListInspectionReports(
	_ context.Context,
	filter store.InspectionReportFilter,
) (store.InspectionReportPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := make([]store.InspectionReport, 0)
	for _, report := range f.reports {
		if filter.TargetID != "" && report.TargetID != filter.TargetID {
			continue
		}
		wanted := len(filter.Statuses) == 0
		for _, status := range filter.Statuses {
			if report.Status == status {
				wanted = true
			}
		}
		if wanted {
			items = append(items, report)
		}
	}
	return store.InspectionReportPage{Items: items, Total: len(items), Page: 1, PageSize: 20}, nil
}

func (f *fakeInspectionAPIRepository) GetInspectionReport(_ context.Context, id string) (store.InspectionReportDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.detail.InspectionReport.ID != id {
		return store.InspectionReportDetail{}, store.ErrNotFound
	}
	return f.detail, nil
}

func (f *fakeInspectionAPIRepository) CreateInspectionReport(context.Context, store.InspectionReport, []store.InspectionCheck) (store.InspectionReport, error) {
	return store.InspectionReport{}, nil
}

func (f *fakeInspectionAPIRepository) FinishInspectionReport(context.Context, string, string, string, time.Time, int) error {
	return nil
}

func (f *fakeInspectionAPIRepository) RecordInspectionFinding(context.Context, string, string, string, string) error {
	return nil
}

func (f *fakeInspectionAPIRepository) ResolveInspectionFinding(context.Context, string) error {
	return nil
}

func (f *fakeInspectionAPIRepository) DeleteInspectionReportsBefore(context.Context, time.Time) (int, error) {
	return 0, nil
}

type fakeInspectionRunner struct {
	reports  []store.InspectionReport
	findings []store.Signal
	err      error
	calls    int
}

func (f *fakeInspectionRunner) RunOnce(context.Context, time.Time) ([]store.InspectionReport, []store.Signal, error) {
	f.calls++
	return f.reports, f.findings, f.err
}
