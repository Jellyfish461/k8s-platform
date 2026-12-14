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
	"k8s-platform/internal/policy"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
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

func newWriteMCP(t *testing.T) (http.Handler, *mcpFixture, *fakeExecutor, *auth.SessionSigner) {
	t.Helper()
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	repo := &mcpFixture{Postgres: repository}
	executor := &fakeExecutor{result: kube.ExecutionResult{Summary: "executed"}}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version: "test", InternalToken: testInternalToken, SessionSigner: sessionSigner,
		Targets: repository, Executor: executor,
	})
	return handler, repo, executor, sessionSigner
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
	handler, _, _, _ := newWriteMCP(t)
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

func TestMCPWriteToolsDeclareAndPersistDiagnosisReferences(t *testing.T) {
	handler, repo, _, _ := newWriteMCP(t)
	response := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var envelope struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	for _, tool := range envelope.Result.Tools {
		if !operations.IsWriteTool(tool.Name) {
			continue
		}
		if tool.InputSchema.Properties["diagnosis_id"] == nil || tool.InputSchema.Properties["remediation_index"] == nil {
			t.Fatalf("tool %s does not declare diagnosis references: %+v", tool.Name, tool.InputSchema)
		}
	}

	incident, _, err := repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "diagnosis-reference", Name: "Probe", Message: "probe",
		Severity: "warning", Status: "firing", Labels: map[string]string{},
	}, "diagnosis-reference", nil, time.Now())
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	diagnosis, err := repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
		IncidentID: incident.ID, Source: "rules", Summary: "rule diagnosis",
		RootCauses:  []store.RootCauseCandidate{{Cause: "probe", Confidence: 1, Evidence: []store.RootCauseEvidence{}}},
		Steps:       []store.DiagnosisStep{{Order: 1, Title: "probe", Status: "skipped"}},
		Remediation: []store.Remediation{{Description: "restart", Tool: "restart_workload", RequiresApproval: true, Status: "proposed"}},
	})
	if err != nil {
		t.Fatalf("create diagnosis: %v", err)
	}
	arguments := map[string]any{
		"target_id": "tgt-business", "incident_id": incident.ID, "diagnosis_id": diagnosis.ID,
		"remediation_index": 0, "namespace": "business", "workload": "api",
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "restart_workload", "arguments": arguments},
	})
	response = performMCP(t, handler, testInternalToken, string(payload))
	if value := operationFromMCP(t, response); value["status"] != operations.StatusPendingApproval {
		t.Fatalf("diagnostic remediation response = %+v", value)
	}
	operation, err := repo.GetOperation(context.Background(), latestOperation(t, repo).ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if operation.IncidentID == nil || *operation.IncidentID != incident.ID ||
		operation.DiagnosisID != diagnosis.ID || operation.RemediationIndex == nil || *operation.RemediationIndex != 0 {
		t.Fatalf("diagnosis references mismatch: %+v", operation)
	}
}

func TestMCPWriteCreatesPendingOperation(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"scale_workload","arguments":{"target_id":"tgt-business","incident_id":"inc-1","namespace":"business","workload":"api","replicas":2}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusPendingApproval || value["operation_id"] == "" {
		t.Fatalf("unexpected response: %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "scale_workload" || operation.Status != operations.StatusPendingApproval ||
		!operation.HighRisk || operation.Risk != operations.RiskHigh ||
		operation.GuardrailStatus != operations.GuardrailPassed ||
		operation.TargetID != "tgt-business" || operation.IncidentID == nil || *operation.IncidentID != "inc-1" {
		t.Fatalf("pending operation mismatch: %+v", operation)
	}
	if len(executor.requests) != 0 {
		t.Fatal("pending operation must not execute")
	}
}

func TestMCPWhitelistAutoExecutesMatchingWrite(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	settings := store.AutoExecution{
		Enabled: true,
		Whitelist: []store.WhitelistRule{{
			ID:           "wl-restart-api",
			Tool:         "restart_workload",
			ParamPattern: "namespace=business;workload=api",
			Enabled:      true,
		}},
	}
	if _, err := repo.SaveAutoExecution(context.Background(), settings); err != nil {
		t.Fatalf("save auto execution: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"business","workload":"api"}}}`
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
	handler, repo, executor, _ := newWriteMCP(t)
	settings := store.AutoExecution{
		Enabled: true,
		Whitelist: []store.WhitelistRule{{
			ID:           "wl-restart-api",
			Tool:         "restart_workload",
			ParamPattern: "namespace=business;workload=api",
			Enabled:      true,
		}},
	}
	if _, err := repo.SaveAutoExecution(context.Background(), settings); err != nil {
		t.Fatalf("save auto execution: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"business","workload":"web"}}}`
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

func TestMCPFreezeWindowForcesApprovalAndAnnotates(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	if _, err := repo.SaveAutoExecution(context.Background(), store.AutoExecution{
		Enabled: true,
		Whitelist: []store.WhitelistRule{{
			ID: "wl-restart-api", Tool: "restart_workload",
			ParamPattern: "namespace=business;workload=api", Enabled: true,
		}},
	}); err != nil {
		t.Fatalf("save auto execution: %v", err)
	}
	now := time.Now().UTC()
	if _, err := repo.SaveChangePolicy(context.Background(), policy.ChangePolicy{
		NamespaceConcurrency: 2,
		FreezeWindows: []policy.FreezeWindow{{
			ID: "freeze-1", TargetID: "tgt-business", Namespace: "business",
			StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), Reason: "封板",
		}},
	}, ""); err != nil {
		t.Fatalf("save change policy: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"business","workload":"api"}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusPendingApproval || value["auto"] != false {
		t.Fatalf("freeze response = %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.PolicyNote != "冻结期：封板" {
		t.Fatalf("policy note = %q", operation.PolicyNote)
	}
	if len(executor.requests) != 0 {
		t.Fatal("frozen auto operation executed")
	}
}

func TestNamespaceSlotQueuesBeyondLimit(t *testing.T) {
	server := &Server{namespaceSlots: map[string]chan struct{}{}}
	release, queued, err := server.acquireNamespaceSlot(context.Background(), "business", 1)
	if err != nil || queued {
		t.Fatalf("first acquire = %v, %v", queued, err)
	}
	result := make(chan struct {
		queued bool
		err    error
	}, 1)
	go func() {
		_, waited, acquireErr := server.acquireNamespaceSlot(context.Background(), "business", 1)
		result <- struct {
			queued bool
			err    error
		}{queued: waited, err: acquireErr}
	}()
	select {
	case <-result:
		t.Fatal("second acquire did not wait for the namespace slot")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case value := <-result:
		if value.err != nil || !value.queued {
			t.Fatalf("second acquire = %+v", value)
		}
	case <-time.After(time.Second):
		t.Fatal("second acquire did not resume")
	}
}

func TestMCPInvalidWriteDoesNotCreateOperation(t *testing.T) {
	handler, repo, _, _ := newWriteMCP(t)
	body := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"scale_workload","arguments":{"namespace":"business","workload":"api","replicas":-1}}}`
	response := performMCP(t, handler, testInternalToken, body)
	var envelope rpcEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode rpc envelope: %v", err)
	}
	var result toolResult
	if err := json.Unmarshal(envelope.Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if !result.IsError || !strings.Contains(result.Content[0]["text"].(string), "replicas") {
		t.Fatalf("invalid response = %+v", result)
	}
	page, err := repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 1})
	if err != nil {
		t.Fatalf("list operations: %v", err)
	}
	if page.Total != 0 {
		t.Fatalf("operation created for invalid params: %+v", page)
	}
}

func TestMCPProtectedWritePersistsBlockedReason(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"restart_workload","arguments":{"target_id":"tgt-business","namespace":"kube-system","workload":"dns"}}}`
	response := performMCP(t, handler, testInternalToken, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusFailed || value["guardrail_status"] != operations.GuardrailBlocked {
		t.Fatalf("blocked response = %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Status != operations.StatusFailed || operation.GuardrailStatus != operations.GuardrailBlocked ||
		operation.GuardrailReason == "" || !strings.Contains(operation.GuardrailReason, operations.ProtectedReason) {
		t.Fatalf("blocked operation = %+v", operation)
	}
	if len(executor.requests) != 0 {
		t.Fatal("blocked operation executed")
	}
}

func TestMCPDiagnoseWritePersistsFailedWithoutExecution(t *testing.T) {
	handler, repo, executor, signer := newWriteMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{ConversationID: "conv-dx", UserID: "user-1", Mode: auth.SessionModeDiagnose})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_pod","arguments":{"target_id":"tgt-business","namespace":"business","pod":"api-x"}}}`
	response := performMCP(t, handler, token, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusFailed {
		t.Fatalf("unexpected response: %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Status != operations.StatusFailed || operation.Initiator != "agent:conv-dx" ||
		operation.GuardrailStatus != operations.GuardrailRejected || operation.GuardrailReason == "" {
		t.Fatalf("failed operation mismatch: %+v", operation)
	}
	if operation.Result == nil || operation.Result.Error == "" {
		t.Fatal("failed operation result missing")
	}
	if len(executor.requests) != 0 {
		t.Fatal("diagnose rejection executed cluster write")
	}
}

func TestMCPResearchWritePersistsFailedWithoutExecution(t *testing.T) {
	handler, repo, executor, signer := newWriteMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-research",
		UserID:         "user-1",
		Mode:           auth.SessionModeResearch,
	})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_pod","arguments":{"target_id":"tgt-business","namespace":"business","pod":"api-x"}}}`
	response := performMCP(t, handler, token, body)
	value := operationFromMCP(t, response)
	if value["status"] != operations.StatusFailed {
		t.Fatalf("unexpected response: %+v", value)
	}
	operation := latestOperation(t, repo)
	if operation.Status != operations.StatusFailed || operation.Initiator != "agent:conv-research" ||
		operation.GuardrailStatus != operations.GuardrailRejected ||
		!strings.Contains(operation.GuardrailReason, "research") {
		t.Fatalf("failed operation mismatch: %+v", operation)
	}
	if operation.Result == nil || operation.Result.Error == "" {
		t.Fatal("failed operation result missing")
	}
	if len(executor.requests) != 0 {
		t.Fatal("research rejection executed cluster write")
	}
}

func TestMCPInternalExecutorRunsApprovedOperation(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	seeded, err := repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "restart_workload", Params: json.RawMessage(`{"namespace":"business","workload":"api"}`),
		Initiator: "user:test", Status: operations.StatusApproved, Risk: operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed, TargetID: "tgt-business", TargetName: "business",
	})
	if err != nil {
		t.Fatalf("seed approved operation: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/"+seeded.ID+"/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("execute status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(executor.requests) != 1 || executor.requests[0].Kubeconfig != "/tmp/business-kubeconfig" {
		t.Fatalf("executor requests = %+v", executor.requests)
	}
	operation, err := repo.GetOperation(context.Background(), seeded.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if operation.Status != operations.StatusSucceeded || operation.Result == nil || operation.Result.Summary != "executed" {
		t.Fatalf("completed operation mismatch: %+v", operation)
	}
}

func TestMCPInternalExecutorRechecksGuardrailBeforeExecution(t *testing.T) {
	handler, repo, executor, _ := newWriteMCP(t)
	seeded, err := repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "delete_pod", Params: json.RawMessage(`{"namespace":"kube-system","pod":"dns"}`),
		Initiator: "user:test", Status: operations.StatusApproved, Risk: operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed, TargetID: "tgt-business", TargetName: "business",
	})
	if err != nil {
		t.Fatalf("seed approved operation: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/"+seeded.ID+"/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("execute status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(executor.requests) != 0 {
		t.Fatal("protected namespace reached cluster executor")
	}
	operation, err := repo.GetOperation(context.Background(), seeded.ID)
	if err != nil {
		t.Fatalf("get operation: %v", err)
	}
	if operation.Status != operations.StatusFailed || operation.Result == nil || operation.Result.Error == "" {
		t.Fatalf("guardrail failure mismatch: %+v", operation)
	}
}

func TestMCPInternalExecutorRejectsRace(t *testing.T) {
	handler, repo, _, _ := newWriteMCP(t)
	seeded, err := repo.CreateOperation(context.Background(), store.OperationInput{
		Tool: "restart_workload", Params: json.RawMessage(`{"namespace":"business","workload":"api"}`),
		Initiator: "user:test", Status: operations.StatusExecuting, Risk: operations.RiskHigh,
		GuardrailStatus: operations.GuardrailPassed, TargetID: "tgt-business", TargetName: "business",
	})
	if err != nil {
		t.Fatalf("seed executing operation: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/internal/operations/"+seeded.ID+"/execute", nil)
	request.Header.Set("Authorization", "Bearer "+testInternalToken)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("execute status = %d, want %d", response.Code, http.StatusConflict)
	}
}
