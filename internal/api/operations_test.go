package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/kubernetes/fake"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

type recordingExecutor struct {
	ids  []string
	repo *fakeRepository
}

func (f *recordingExecutor) ExecuteOperation(_ context.Context, operationID string) (store.Operation, error) {
	f.ids = append(f.ids, operationID)
	_, err := f.repo.TransitionOperation(context.Background(), operationID, operations.StatusApproved, operations.StatusExecuting, nil, nil)
	if err != nil {
		return store.Operation{}, err
	}
	executed, err := f.repo.SetOperationResult(context.Background(), operationID, operations.StatusSucceeded, store.OperationResult{Summary: "executed"})
	f.repo.emitOperationEvent(operationID)
	return executed, err
}

func newOperationAPITest(t *testing.T) (*gin.Engine, *fakeRepository, *auth.Signer, *recordingExecutor) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	executor := &recordingExecutor{repo: harness.repo}
	router := NewServer(harness.repo, harness.signer, Options{
		Version: "test", InternalToken: harness.internalToken, SessionSigner: harness.sessionSigner,
		Executor: executor,
	})
	return router, harness.repo, harness.signer, executor
}

func TestApproveOperationTriggersExecutor(t *testing.T) {
	router, repo, _, executor := newOperationAPITest(t)
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	response := performRequest(router, http.MethodPost, "/api/v1/operations/op-agent/approve", token, `{"reason":"变更窗口已确认"}`)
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
	if len(executor.ids) != 1 || executor.ids[0] != "op-agent" {
		t.Fatalf("executor ids = %+v", executor.ids)
	}
	if repo.operations["op-agent"].Approval == nil || repo.operations["op-agent"].Approval.Decision != "approved" {
		t.Fatalf("approval metadata missing: %+v", repo.operations["op-agent"])
	}
	deadline := time.Now().Add(time.Second)
	notified := false
	for time.Now().Before(deadline) {
		repo.mu.Lock()
		events := repo.runEvents["run-agent"]
		notified = len(events) > 0 && events[len(events)-1].Type == "tool.finished"
		card := repo.messages[0].ToolCall
		repo.mu.Unlock()
		if notified && card != nil && card.Status == operations.StatusSucceeded {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !notified {
		t.Fatal("PG operation notification did not publish tool.finished")
	}
}

func TestRejectOperationRequiresReasonAndSkipsExecutor(t *testing.T) {
	router, _, _, executor := newOperationAPITest(t)
	token := loginToken(t, router, "approver@example.invalid", "approver-password")
	missing := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{}`)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "reason_required") {
		t.Fatalf("missing reason response = %d %s", missing.Code, missing.Body.String())
	}
	rejected := performRequest(router, http.MethodPost, "/api/v1/operations/op-reject/reject", token, `{"reason":"暂不执行"}`)
	if rejected.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body = %s", rejected.Code, rejected.Body.String())
	}
	if len(executor.ids) != 0 {
		t.Fatal("rejection must not execute")
	}
}

func TestAutoExecutionSettingsContractAndValidation(t *testing.T) {
	router, repo, _, _ := newOperationAPITest(t)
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
	if len(repo.settings.Whitelist) != 1 {
		t.Fatalf("stored settings = %+v", repo.settings)
	}

	invalid := performRequest(router, http.MethodPut, "/api/v1/settings/auto-execution", token, `{"auto_execution_enabled":true,"whitelist":[]}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid settings status = %d, body = %s", invalid.Code, invalid.Body.String())
	}
}

func TestRemediationProtectedNamespaceRejectedBeforeCreate(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	incident := store.Incident{ID: "inc-protected", Title: "protected", Status: "diagnosed", Severity: "warning", Namespace: "monitoring", TargetID: "tgt-business"}
	harness.repo.incidents = append(harness.repo.incidents, incident)
	harness.repo.diagnoses[incident.ID] = []store.Diagnosis{{
		ID: "diag-protected", IncidentID: incident.ID, Source: "rules", Summary: "test",
		Remediation: []store.Remediation{{
			Title: "restart", Tool: "restart_workload",
			Params: map[string]any{"namespace": "monitoring", "workload": "prometheus"}, RequiresApproval: true,
		}},
	}}
	router := NewServer(harness.repo, harness.signer, Options{
		Version: "test",
		Targets: targets.NewService(harness.targetRepo, fixedTargetProvider{client: fake.NewSimpleClientset()}, nil),
	})
	token := loginToken(t, router, "admin@example.invalid", "correct-password")
	body := `{"incident_id":"inc-protected","diagnosis_id":"diag-protected","remediation_index":0,"tool":"restart_workload","target_id":"tgt-business","params":{"namespace":"monitoring","workload":"prometheus"}}`
	response := performRequest(router, http.MethodPost, "/api/v1/operations/remediation", token, body)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "受保护命名空间") {
		t.Fatalf("protected remediation response = %d %s", response.Code, response.Body.String())
	}
	if harness.repo.operationSeq != 0 {
		t.Fatal("protected remediation created operation")
	}
}
