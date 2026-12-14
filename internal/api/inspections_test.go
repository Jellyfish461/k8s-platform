package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"k8s-platform/internal/inspection"
	"k8s-platform/internal/store"
)

func TestInspectionReportAPIAuthAndRetrieval(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	startedAt := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	finishedAt := startedAt.Add(time.Second)
	retentionExpiresAt := time.Date(2027, 3, 10, 8, 0, 0, 0, time.UTC)
	if err := harness.repo.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	target, err := harness.repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "cache", Kind: "middleware", ClusterID: "tgt-business", Type: "redis", Address: "redis:6379", Port: 6379,
		SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "redis-credentials", Keys: []string{"password"}},
	})
	if err != nil {
		t.Fatalf("create redis target: %v", err)
	}
	report, err := harness.repo.CreateInspectionReport(context.Background(), store.InspectionReport{
		TargetID:           target.ID,
		TargetName:         target.Name,
		TargetType:         target.Type,
		Status:             "crit",
		StartedAt:          startedAt,
		DurationMS:         1000,
		RetentionExpiresAt: retentionExpiresAt,
	}, []store.InspectionCheck{{
		Key:  "redis.memory_used_ratio",
		Name: "Redis 内存使用率", Status: "crit", Summary: "90.0%",
	}})
	if err != nil {
		t.Fatalf("create inspection report: %v", err)
	}
	observedAt := startedAt
	_, signal, err := harness.repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-inspection-api", Kind: "finding", Source: "inspection",
		Name: "redis.memory_used_ratio", Message: "Redis 内存使用率过高", Severity: "critical",
		Status: "active", GroupKey: "inspection/cache", TargetID: target.ID,
		Labels:   map[string]string{"target_type": "redis", "check_item": "redis.memory_used_ratio"},
		StartsAt: observedAt, LastSeen: observedAt,
	}, "inspection/cache", nil, observedAt)
	if err != nil {
		t.Fatalf("create inspection signal: %v", err)
	}
	if err := harness.repo.RecordInspectionFinding(context.Background(), report.ID, report.Checks[0].ID, signal.ID, "critical"); err != nil {
		t.Fatalf("record inspection finding: %v", err)
	}
	if err := harness.repo.FinishInspectionReport(context.Background(), report.ID, "crit", "Redis 内存使用率过高", finishedAt, 1); err != nil {
		t.Fatalf("finish inspection report: %v", err)
	}
	reports := harness.repo
	runner := &fakeInspectionRunner{reports: []store.InspectionReport{{ID: "insp-run-1"}}}
	router := NewServer(harness.repo, harness.signer, harness.optsForInspection(reports, runner))

	unauthorized := performRequest(router, http.MethodGet, "/api/v1/inspection-reports", "", "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list status = %d, want 401", unauthorized.Code)
	}

	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	list := performRequest(router, http.MethodGet, "/api/v1/inspection-reports?status=crit&target_id="+target.ID, token, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", list.Code, list.Body.String())
	}
	var page store.InspectionReportPage
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != report.ID {
		t.Fatalf("page = %+v", page)
	}
	if len(page.Items[0].Checks) != 1 || page.Items[0].Checks[0].ID != report.Checks[0].ID {
		t.Fatalf("list checks = %+v", page.Items[0].Checks)
	}

	detail := performRequest(router, http.MethodGet, "/api/v1/inspection-reports/"+report.ID, token, "")
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	var detailReport store.InspectionReportDetail
	if err := json.Unmarshal(detail.Body.Bytes(), &detailReport); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detailReport.Findings) != 1 || detailReport.Findings[0].ID != signal.ID || detailReport.Findings[0].Source != "inspection" {
		t.Fatalf("detail findings = %+v", detailReport.Findings)
	}
	if missing := performRequest(router, http.MethodGet, "/api/v1/inspection-reports/missing", token, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", missing.Code)
	}
}

func TestInspectionSchedulerTriggerRequiresInternalToken(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	runner := &fakeInspectionRunner{reports: []store.InspectionReport{{ID: "insp-run-1"}}, findings: []store.Signal{{ID: "sig-run-1"}}}
	router := NewServer(harness.repo, harness.signer, harness.optsForInspection(harness.repo, runner))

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
