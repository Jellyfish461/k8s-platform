package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
)

type fakeExecutor struct {
	requests []kube.ExecutionRequest
	result   kube.ExecutionResult
	err      error
}

func (f *fakeExecutor) Execute(_ context.Context, request kube.ExecutionRequest) (kube.ExecutionResult, error) {
	f.requests = append(f.requests, request)
	return f.result, f.err
}

func newWriteMCP(t *testing.T) (http.Handler, *fakeMCPRepository, *fakeTargetProvider, *fakeExecutor, *auth.SessionSigner) {
	t.Helper()
	repo := &fakeMCPRepository{operations: map[string]store.Operation{}}
	targets := &fakeTargetProvider{target: store.Target{
		ID: "tgt-cluster", Name: "business", Kind: "cluster", KubeconfigPath: "/tmp/business-kubeconfig",
	}}
	executor := &fakeExecutor{result: kube.ExecutionResult{Summary: "executed"}}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version: "test", InternalToken: testInternalToken, SessionSigner: sessionSigner,
		Targets: targets, Executor: executor,
	})
	return handler, repo, targets, executor, sessionSigner
}

func operationFromMCP(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var envelope rpcEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode rpc envelope: %v", err)
	}
	if envelope.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", envelope.Error)
	}
	var result toolResult
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	structured, _ := json.Marshal(result.StructuredContent)
	var value map[string]any
	if err := json.Unmarshal(structured, &value); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	return value
}

func TestMCPWriteToolsAreListedWithDestructiveHint(t *testing.T) {
	handler, _, _, _, _ := newWriteMCP(t)
	response := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var envelope struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnlyHint    bool `json:"readOnlyHint"`
					DestructiveHint bool `json:"destructiveHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := map[string]bool{}
	for _, tool := range envelope.Result.Tools {
		if operations.IsWriteTool(tool.Name) {
			found[tool.Name] = tool.Annotations.DestructiveHint && !tool.Annotations.ReadOnlyHint
		}
	}
	for _, tool := range []string{"scale_workload", "restart_workload", "delete_pod", "rollback_workload", "exec_in_pod"} {
		if !found[tool] {
			t.Fatalf("tool %s missing or has incorrect annotations: %+v", tool, found[tool])
		}
	}
}

func TestMCPWriteCreatesPendingOperation(t *testing.T) {
	handler, repo, _, executor, _ := newWriteMCP(t)
	body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"scale_workload","arguments":{"target_id":"tgt-cluster","incident_id":"inc-1","namespace":"business","workload":"api","replicas":2}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusPendingApproval || value["operation_id"] == "" {
		t.Fatalf("unexpected response: %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "scale_workload" || operation.Status != operations.StatusPendingApproval ||
		!operation.HighRisk || operation.Risk != operations.RiskHigh ||
		operation.GuardrailStatus != operations.GuardrailPassed ||
		operation.TargetID != "tgt-cluster" || operation.IncidentID == nil || *operation.IncidentID != "inc-1" {
		t.Fatalf("pending operation mismatch: %+v", operation)
	}
	if len(executor.requests) != 0 {
		t.Fatal("pending operation must not execute")
	}
}

func TestMCPWhitelistAutoExecutesMatchingWrite(t *testing.T) {
	handler, repo, _, executor, _ := newWriteMCP(t)
	repo.settings = store.AutoExecution{
		Enabled: true,
		Whitelist: []store.WhitelistRule{{
			ID:           "wl-restart-api",
			Tool:         "restart_workload",
			ParamPattern: "namespace=business;workload=api",
			Enabled:      true,
		}},
	}
	body := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-cluster","namespace":"business","workload":"api"}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusSucceeded || value["requires_approval"] != false {
		t.Fatalf("auto response = %+v", value)
	}
	operation := latestOperation(t, repo)
	if !operation.Auto || operation.Status != operations.StatusSucceeded || operation.Approval != nil {
		t.Fatalf("auto operation = %+v", operation)
	}
	if len(executor.requests) != 1 {
		t.Fatalf("executor requests = %d, want 1", len(executor.requests))
	}
}

func TestMCPWhitelistMismatchStillRequiresApproval(t *testing.T) {
	handler, repo, _, executor, _ := newWriteMCP(t)
	repo.settings = store.AutoExecution{
		Enabled: true,
		Whitelist: []store.WhitelistRule{{
			ID:           "wl-restart-api",
			Tool:         "restart_workload",
			ParamPattern: "namespace=business;workload=api",
			Enabled:      true,
		}},
	}
	body := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-cluster","namespace":"business","workload":"web"}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusPendingApproval || value["requires_approval"] != true {
		t.Fatalf("pending response = %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Auto || operation.Status != operations.StatusPendingApproval {
		t.Fatalf("pending operation = %+v", operation)
	}
	if len(executor.requests) != 0 {
		t.Fatal("mismatched whitelist operation executed")
	}
}

func TestMCPProtectedAndInvalidWritesDoNotCreateOperations(t *testing.T) {
	tests := []struct {
		name    string
		tool    string
		payload string
		want    string
	}{
		{"kube-system", "restart_workload", `{"namespace":"kube-system","workload":"dns"}`, operations.ProtectedReason},
		{"monitoring", "delete_pod", `{"namespace":"monitoring","pod":"prometheus"}`, operations.ProtectedReason},
		{"invalid", "scale_workload", `{"namespace":"business","workload":"api","replicas":-1}`, "replicas"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, repo, _, _, _ := newWriteMCP(t)
			body := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"` + tt.tool + `","arguments":` + tt.payload + `}}`
			response := performMCP(t, handler, testInternalToken, body)
			var envelope rpcEnvelope
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			var result toolResult
			if err := json.Unmarshal(envelope.Result, &result); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if !result.IsError || !strings.Contains(result.Content[0]["text"].(string), tt.want) {
				t.Fatalf("unexpected result: %+v", result)
			}
			if repo.operationSeq != 0 {
				t.Fatalf("operation created for rejected call: %+v", repo.operations)
			}
		})
	}
}

func TestMCPDiagnoseWritePersistsFailedWithoutExecution(t *testing.T) {
	handler, repo, _, executor, signer := newWriteMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{ConversationID: "conv-dx", UserID: "user-1", Mode: auth.SessionModeDiagnose})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_pod","arguments":{"target_id":"tgt-cluster","namespace":"business","pod":"api-x"}}}`
	response := performMCP(t, handler, token, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusFailed {
		t.Fatalf("unexpected response: %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Status != operations.StatusFailed || operation.Initiator != "agent:conv-dx" {
		t.Fatalf("failed operation mismatch: %+v", operation)
	}
	if operation.Result == nil || operation.Result.Error == "" {
		t.Fatal("failed operation result missing")
	}
	if len(executor.requests) != 0 {
		t.Fatal("diagnose rejection executed cluster write")
	}
}

func TestMCPInternalExecutorRunsApprovedOperation(t *testing.T) {
	handler, repo, _, executor, _ := newWriteMCP(t)
	seeded := store.Operation{ID: "op-approved", Tool: "restart_workload", Params: json.RawMessage(`{"namespace":"business","workload":"api"}`), Status: operations.StatusApproved, TargetID: "tgt-cluster"}
	repo.operations[seeded.ID] = seeded
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/op-approved/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("execute status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(executor.requests) != 1 || executor.requests[0].Kubeconfig != "/tmp/business-kubeconfig" {
		t.Fatalf("executor requests = %+v", executor.requests)
	}
	operation := repo.operations[seeded.ID]
	if operation.Status != operations.StatusSucceeded || operation.Result == nil || operation.Result.Summary != "executed" {
		t.Fatalf("completed operation mismatch: %+v", operation)
	}
}

func TestMCPInternalExecutorRechecksGuardrailBeforeExecution(t *testing.T) {
	handler, repo, _, executor, _ := newWriteMCP(t)
	seeded := store.Operation{ID: "op-mutated", Tool: "delete_pod", Params: json.RawMessage(`{"namespace":"kube-system","pod":"dns"}`), Status: operations.StatusApproved, TargetID: "tgt-cluster"}
	repo.operations[seeded.ID] = seeded
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/op-mutated/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("execute status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(executor.requests) != 0 {
		t.Fatal("protected namespace reached cluster executor")
	}
	operation := repo.operations[seeded.ID]
	if operation.Status != operations.StatusFailed || operation.Result == nil || operation.Result.Error == "" {
		t.Fatalf("guardrail failure mismatch: %+v", operation)
	}
}

func TestMCPInternalExecutorRejectsRace(t *testing.T) {
	handler, repo, _, _, _ := newWriteMCP(t)
	seeded := store.Operation{ID: "op-race", Tool: "restart_workload", Params: json.RawMessage(`{"namespace":"business","workload":"api"}`), Status: operations.StatusExecuting, TargetID: "tgt-cluster"}
	repo.operations[seeded.ID] = seeded
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/op-race/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("execute status = %d, want %d", response.Code, http.StatusConflict)
	}
}
