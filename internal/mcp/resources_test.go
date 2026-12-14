package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type fakeResourceProvider struct {
	getCalled      bool
	describeCalled bool
	kubeconfig     string
}

func (f *fakeResourceProvider) GetResource(_ context.Context, kubeconfigPath, _, _, _ string, _ ...string) (kube.ResourceResult, error) {
	f.getCalled = true
	f.kubeconfig = kubeconfigPath
	return kube.ResourceResult{APIVersion: "v1", Kind: "Pod", Metadata: map[string]any{"name": "checkout-api-1"}}, nil
}

func (f *fakeResourceProvider) DescribeResource(_ context.Context, kubeconfigPath, _, _, _ string, _ ...string) (kube.ResourceDescription, error) {
	f.describeCalled = true
	f.kubeconfig = kubeconfigPath
	return kube.ResourceDescription{
		Resource:    kube.ResourceResult{Kind: "Deployment", Metadata: map[string]any{"name": "checkout-api"}},
		RelatedPods: []kube.ResourceResult{{Kind: "Pod", Metadata: map[string]any{"name": "checkout-api-1"}}},
		Events:      []kube.ResourceResult{{Kind: "Event", Metadata: map[string]any{"name": "backoff"}}},
	}, nil
}

func newResourceMCP(t *testing.T) (http.Handler, *mcpFixture, *fakeResourceProvider, *auth.SessionSigner) {
	t.Helper()
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	repo := &mcpFixture{Postgres: repository}
	resources := &fakeResourceProvider{}
	signer, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		Targets:       repository,
		Resources:     resources,
	})
	return handler, repo, resources, signer
}

func TestMCPResourceToolsListAndCallAudit(t *testing.T) {
	handler, repo, resources, _ := newResourceMCP(t)

	list := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var listResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(decodeRPC(t, list).Result, &listResult); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := map[string]bool{}
	for _, tool := range listResult.Tools {
		found[tool.Name] = true
	}
	if !found["get_resource"] || !found["describe_resource"] {
		t.Fatalf("resource tools missing: %+v", listResult.Tools)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_resource","arguments":{"target_id":"tgt-business","incident_id":"inc-test-1","namespace":"business","kind":"pod","name":"checkout-api-1"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("get_resource status = %d", call.Code)
	}
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected get_resource error: %+v", result.Content)
	}
	var audited struct {
		OperationID string `json:"operation_id"`
		Data        struct {
			Kind string `json:"kind"`
		} `json:"data"`
	}
	if err := json.Unmarshal(mustRawJSON(t, result.StructuredContent), &audited); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	if audited.Data.Kind != "Pod" || audited.OperationID == "" {
		t.Fatalf("unexpected structured result: %+v", audited)
	}
	if !resources.getCalled || resources.kubeconfig != "/tmp/business-kubeconfig" {
		t.Fatalf("resource provider was not called correctly: %+v", resources)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "get_resource" || operation.Status != "succeeded" || operation.ID != audited.OperationID ||
		operation.IncidentID == nil || *operation.IncidentID != "inc-test-1" {
		t.Fatalf("operation audit mismatch: %+v / %+v", operation, audited)
	}

	describe := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"describe_resource","arguments":{"namespace":"business","kind":"deployment","name":"checkout-api"}}}`)
	if describe.Code != http.StatusOK {
		t.Fatalf("describe_resource status = %d", describe.Code)
	}
	if !resources.describeCalled {
		t.Fatal("describe_resource provider was not called")
	}
	if operation := latestOperation(t, repo); operation.Status != "succeeded" {
		t.Fatalf("describe operation = %+v", operation)
	}
}

func TestMCPDiagnoseModeRejectsWriteTool(t *testing.T) {
	handler, repo, _, signer := newResourceMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-diagnose", UserID: "viewer-1", Mode: auth.SessionModeDiagnose,
	})
	if err != nil {
		t.Fatalf("sign diagnose token: %v", err)
	}

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_pod","arguments":{"namespace":"business","pod":"checkout-api-1"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("write call status = %d", call.Code)
	}
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode write result: %v", err)
	}
	if !result.IsError || !strings.Contains(result.Content[0]["text"].(string), "diagnose 模式禁止调用写入工具") {
		t.Fatalf("unexpected write result: %+v", result)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "delete_pod" || operation.Status != "failed" || operation.Initiator != "agent:conv-diagnose" ||
		operation.GuardrailStatus != operations.GuardrailRejected || operation.GuardrailReason == "" {
		t.Fatalf("rejected write audit mismatch: %+v", operation)
	}
}

func TestMCPResourceToolUsesSessionScopeWhenTargetOmitted(t *testing.T) {
	handler, _, resources, signer := newResourceMCP(t)
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-scoped",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeChat,
		Scope:          auth.SessionScope{TargetID: "tgt-business", Namespace: "business"},
	})
	if err != nil {
		t.Fatalf("sign scoped token: %v", err)
	}

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"get_resource","arguments":{"kind":"pod","name":"checkout-api-1","namespace":"business"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("get_resource status = %d", call.Code)
	}
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode scoped tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("scoped get_resource failed: %+v", result.Content)
	}
	if !resources.getCalled || resources.kubeconfig != "/tmp/business-kubeconfig" {
		t.Fatalf("scope target was not used: %+v", resources)
	}
}

func TestMCPResourceToolReturnsCandidatesWhenScopeIsAmbiguous(t *testing.T) {
	handler, repo, _, signer := newResourceMCP(t)
	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second target: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-unscoped", UserID: "viewer-1", Mode: auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign unscoped token: %v", err)
	}

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"get_resource","arguments":{"kind":"pod","name":"checkout-api-1","namespace":"business"}}}`)
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode ambiguous result: %v", err)
	}
	if result.IsError {
		t.Fatalf("candidate result should not be an error: %+v", result.Content)
	}
	var scoped struct {
		Data struct {
			Status     string              `json:"status"`
			Candidates []map[string]string `json:"candidates"`
		} `json:"data"`
	}
	if err := json.Unmarshal(mustRawJSON(t, result.StructuredContent), &scoped); err != nil {
		t.Fatalf("decode candidate data: %v", err)
	}
	if scoped.Data.Status != "needs_target" || len(scoped.Data.Candidates) != 2 {
		t.Fatalf("unexpected candidate result: %+v", scoped)
	}
	ids := map[string]bool{}
	for _, candidate := range scoped.Data.Candidates {
		ids[candidate["id"]] = true
	}
	if !ids["tgt-business"] {
		t.Fatalf("candidate list missing scoped target: %+v", scoped.Data.Candidates)
	}
}

func mustRawJSON(t *testing.T, value any) []byte {
	t.Helper()
	if value == nil {
		t.Fatal("structured content is empty")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	return raw
}
