package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

type recordingExecutor struct {
	ids  []string
	repo *store.Postgres
}

type recordingNotifier struct {
	events []notify.Event
}

func (n *recordingNotifier) Notify(_ context.Context, event notify.Event) {
	n.events = append(n.events, event)
}

func (f *recordingExecutor) ExecuteOperation(_ context.Context, operationID string) (store.Operation, error) {
	f.ids = append(f.ids, operationID)
	_, err := f.repo.TransitionOperation(context.Background(), operationID, operations.StatusApproved, operations.StatusExecuting, nil, nil)
	if err != nil {
		return store.Operation{}, err
	}
	executed, err := f.repo.SetOperationResult(context.Background(), operationID, operations.StatusSucceeded, store.OperationResult{Summary: "executed"})
	return executed, err
}

func newOperationAPITest(t *testing.T) (*gin.Engine, *store.Postgres, *auth.Signer, *recordingExecutor, *testHarness) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	executor := &recordingExecutor{repo: harness.repo}
	router := NewServer(harness.repo, harness.signer, Options{
		Version: "test", InternalToken: harness.internalToken, SessionSigner: harness.sessionSigner,
		Executor: executor,
	})
	return router, harness.repo, harness.signer, executor, harness
}

func TestApproveOperationTriggersExecutor(t *testing.T) {
	router, repo, _, executor, harness := newOperationAPITest(t)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	operationID := harness.operationID("agent")
	response := performRequest(router, http.MethodPost, "/api/v1/operations/"+operationID+"/approve", token, `{"reason":"变更窗口已确认"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("approve status = %d, body = %s", response.Code, response.Body.String())
	}
	var operation store.Operation
	if err := json.Unmarshal(response.Body.Bytes(), &operation); err != nil {
		t.Fatalf("decode operation: %v", err)
	}
	if operation.Status != operations.StatusSucceeded || operation.Result == nil || operation.Result.Summary != "executed" {
		t.Fatalf("approved operation = %+v", operation)
	}
	if len(executor.ids) != 1 || executor.ids[0] != operationID {
		t.Fatalf("executor ids = %+v", executor.ids)
	}
	approved, err := repo.GetOperation(context.Background(), operationID)
	if err != nil || approved.Approval == nil || approved.Approval.Decision != "approved" {
		t.Fatalf("approval metadata missing: %+v, err = %v", approved, err)
	}
	deadline := time.Now().Add(time.Second)
	notified := false
	for time.Now().Before(deadline) {
		events, err := repo.ListRunEventsAfter(context.Background(), harness.seedRun.ID, -1)
		if err != nil {
			t.Fatalf("list run events: %v", err)
		}
		notified = len(events) > 0 && events[len(events)-1].Type == "tool.finished"
		cards, err := repo.ListOperationToolCards(context.Background(), operationID)
		if err != nil {
			t.Fatalf("list operation tool cards: %v", err)
		}
		if notified && len(cards) > 0 && cards[0].ToolCall != nil && cards[0].ToolCall.Status == operations.StatusSucceeded {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !notified {
		t.Fatal("PG operation notification did not publish tool.finished")
	}
}

func TestRejectOperationRequiresReasonAndSkipsExecutor(t *testing.T) {
	router, _, _, executor, harness := newOperationAPITest(t)
	rejectID := harness.operationID("reject")
	token := loginToken(t, router, "approver@example.invalid", "approver-password")
	missing := performRequest(router, http.MethodPost, "/api/v1/operations/"+rejectID+"/reject", token, `{}`)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "reason_required") {
		t.Fatalf("missing reason response = %d %s", missing.Code, missing.Body.String())
	}
	rejected := performRequest(router, http.MethodPost, "/api/v1/operations/"+rejectID+"/reject", token, `{"reason":"暂不执行"}`)
	if rejected.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body = %s", rejected.Code, rejected.Body.String())
	}
	if len(executor.ids) != 0 {
		t.Fatal("rejection must not execute")
	}
}

func TestAutoExecutionSettingsContractAndValidation(t *testing.T) {
	router, repo, _, _, _ := newOperationAPITest(t)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	body := `{
		"auto_execution_enabled": true,
		"whitelist": [{"tool":"restart_workload","param_pattern":"namespace=business;workload=api","enabled":true}]
	}`
	response := performRequest(router, http.MethodPut, "/api/v1/settings/auto-execution", token, body)
	if response.Code != http.StatusOK {
		t.Fatalf("save settings status = %d, body = %s", response.Code, response.Body.String())
	}
	var saved store.AutoExecution
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if !saved.Enabled || len(saved.Whitelist) != 1 || saved.Whitelist[0].ID == "" ||
		saved.Whitelist[0].ParamPattern != "namespace=business;workload=api" ||
		!saved.Whitelist[0].Enabled || saved.UpdatedBy == nil {
		t.Fatalf("saved settings = %+v", saved)
	}
	stored, err := repo.GetAutoExecution(context.Background())
	if err != nil || len(stored.Whitelist) != 1 {
		t.Fatalf("stored settings = %+v, err = %v", stored, err)
	}

	invalid := performRequest(router, http.MethodPut, "/api/v1/settings/auto-execution", token, `{"auto_execution_enabled":true,"whitelist":[]}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid settings status = %d, body = %s", invalid.Code, invalid.Body.String())
	}
}

func TestRemediationProtectedNamespacePersistsBlockedReason(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	now := time.Now().UTC()
	incident, _, err := harness.repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-protected", Kind: "alert", Source: "alertmanager", Name: "Protected",
		Severity: "warning", Status: "active", Namespace: "monitoring", Workload: "prometheus",
		TargetID: "tgt-business", Labels: map[string]string{"alertname": "Protected"},
	}, "monitoring/prometheus", nil, now)
	if err != nil {
		t.Fatalf("create protected incident: %v", err)
	}
	diagnosis, err := harness.repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
		IncidentID: incident.ID, Source: "rules", Summary: "test",
		Remediation: []store.Remediation{{
			Title: "restart", Tool: "restart_workload",
			Params: map[string]any{"namespace": "monitoring", "workload": "prometheus"}, RequiresApproval: true,
		}},
	})
	if err != nil {
		t.Fatalf("upsert protected diagnosis: %v", err)
	}
	router := NewServer(harness.repo, harness.signer, Options{
		Version: "test",
		Targets: targets.NewService(harness.repo, fixedTargetProvider{client: fake.NewSimpleClientset()}, nil),
	})
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	before, err := harness.repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 100})
	if err != nil {
		t.Fatalf("list operations before: %v", err)
	}
	body := fmt.Sprintf(`{"incident_id":%q,"diagnosis_id":%q,"remediation_index":0,"tool":"restart_workload","target_id":"tgt-business","params":{"namespace":"monitoring","workload":"prometheus"}}`, incident.ID, diagnosis.ID)
	response := performRequest(router, http.MethodPost, "/api/v1/operations/remediation", token, body)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "guardrail_blocked") {
		t.Fatalf("protected remediation response = %d %s", response.Code, response.Body.String())
	}
	page, err := harness.repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 100})
	if err != nil || page.Total != before.Total+1 {
		t.Fatalf("blocked operation count = %d, want %d", page.Total, before.Total+1)
	}
	blocked := page.Items[0]
	if blocked.Status != operations.StatusFailed || blocked.GuardrailStatus != operations.GuardrailBlocked || blocked.GuardrailReason == "" {
		t.Fatalf("blocked operation = %+v", blocked)
	}
}

func TestRemediationPendingOperationSendsApprovalNotification(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	now := time.Now().UTC()
	incident, _, err := harness.repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-notify", Kind: "alert", Source: "alertmanager", Name: "Notify",
		Severity: "warning", Status: "active", Namespace: "business", Workload: "api",
		TargetID: "tgt-business", Labels: map[string]string{"alertname": "Notify"},
	}, "business/api", nil, now)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	diagnosis, err := harness.repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
		IncidentID: incident.ID, Source: "rules", Summary: "test",
		Remediation: []store.Remediation{{
			Title: "restart", Tool: "restart_workload",
			Params: map[string]any{"namespace": "business", "workload": "api"}, RequiresApproval: true,
		}},
	})
	if err != nil {
		t.Fatalf("upsert diagnosis: %v", err)
	}
	notifier := &recordingNotifier{}
	router := NewServer(harness.repo, harness.signer, Options{
		Version:  "test",
		Targets:  targets.NewService(harness.repo, fixedTargetProvider{client: fake.NewSimpleClientset()}, nil),
		Notifier: notifier,
	})
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	body := fmt.Sprintf(`{"incident_id":%q,"diagnosis_id":%q,"remediation_index":0,"tool":"restart_workload","target_id":"tgt-business","params":{"namespace":"business","workload":"api"}}`, incident.ID, diagnosis.ID)
	response := performRequest(router, http.MethodPost, "/api/v1/operations/remediation", token, body)
	if response.Code != http.StatusCreated {
		t.Fatalf("remediation response = %d %s", response.Code, response.Body.String())
	}
	if len(notifier.events) != 1 {
		t.Fatalf("notification events = %+v", notifier.events)
	}
	event := notifier.events[0]
	if event.Type != notify.TypeApprovalPending || event.OperationID == "" ||
		event.IncidentID != incident.ID || event.TargetID != "tgt-business" {
		t.Fatalf("approval notification = %+v", event)
	}
}
