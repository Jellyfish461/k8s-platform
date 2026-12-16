package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
)

type pagedDynamicClient struct {
	dynamic.Interface
	items     []unstructured.Unstructured
	listCalls int
}

func (c *pagedDynamicClient) Resource(_ schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	return &pagedResourceClient{client: c}
}

type pagedResourceClient struct {
	dynamic.NamespaceableResourceInterface
	client *pagedDynamicClient
}

func (r *pagedResourceClient) Namespace(_ string) dynamic.ResourceInterface {
	return r
}

func (r *pagedResourceClient) List(_ context.Context, options metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	r.client.listCalls++
	start := 0
	if options.Continue != "" {
		parsed, err := strconv.Atoi(options.Continue)
		if err != nil {
			return nil, err
		}
		start = parsed
	}
	limit := len(r.client.items)
	if options.Limit > 0 && int(options.Limit) < limit {
		limit = int(options.Limit)
	}
	end := start + limit
	if end > len(r.client.items) {
		end = len(r.client.items)
	}
	result := &unstructured.UnstructuredList{
		Items: append([]unstructured.Unstructured(nil), r.client.items[start:end]...),
	}
	if end < len(r.client.items) {
		result.SetContinue(strconv.Itoa(end))
	}
	return result, nil
}

type dynamicResourceProvider struct {
	client dynamic.Interface
}

func (p dynamicResourceProvider) DynamicClient(_ string, _ ...string) (dynamic.Interface, error) {
	return p.client, nil
}

type fakeResourceProvider struct {
	getCalled      bool
	describeCalled bool
	describeErr    error
	describeResult *kube.ResourceDescription
	kubeconfig     string
	listResult     kube.ResourceList
}

func (f *fakeResourceProvider) GetResource(_ context.Context, kubeconfigPath, _, _, _ string, _ ...string) (kube.ResourceResult, error) {
	f.getCalled = true
	f.kubeconfig = kubeconfigPath
	return kube.ResourceResult{APIVersion: "v1", Kind: "Pod", Metadata: map[string]any{"name": "checkout-api-1"}}, nil
}

func (f *fakeResourceProvider) DescribeResource(_ context.Context, kubeconfigPath, _, _, _ string, _ ...string) (kube.ResourceDescription, error) {
	f.describeCalled = true
	f.kubeconfig = kubeconfigPath
	if f.describeErr != nil {
		return kube.ResourceDescription{}, f.describeErr
	}
	if f.describeResult != nil {
		return *f.describeResult, nil
	}
	return kube.ResourceDescription{
		Resource:    kube.ResourceResult{Kind: "Deployment", Metadata: map[string]any{"name": "checkout-api"}},
		RelatedPods: []kube.ResourceResult{{Kind: "Pod", Metadata: map[string]any{"name": "checkout-api-1"}}},
		Events:      []kube.ResourceResult{{Kind: "Event", Metadata: map[string]any{"name": "backoff"}}},
	}, nil
}

func (f *fakeResourceProvider) ListResources(_ context.Context, _, _, _, _ string, _ ...string) (kube.ResourceList, error) {
	return f.listResult, nil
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
		Knowledge:     knowledge.NewService(repo, nil, time.Second),
	})
	return handler, repo, resources, signer
}

func newDynamicResourceMCP(t *testing.T, client dynamic.Interface) (http.Handler, *mcpFixture) {
	t.Helper()
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	repo := &mcpFixture{Postgres: repository}
	signer, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: signer,
		Targets:       repository,
		Resources:     kube.NewResourceService(dynamicResourceProvider{client: client}),
		Knowledge:     knowledge.NewService(repo, nil, time.Second),
	})
	return handler, repo
}

func TestMCPGetResourceNotFoundReturnsReadableResult(t *testing.T) {
	handler, repo, resources, _ := newResourceMCP(t)
	resources.describeErr = fmt.Errorf("read Kubernetes resource: %w", kube.ErrResourceNotFound)

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":93,"method":"tools/call","params":{"name":"k8s_get","arguments":{"kind":"Pod","namespace":"business","name":"fault-bad-env-old"}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("missing resource should be a readable result, got error: %+v", result.Content)
	}
	var notFound struct {
		Found     bool   `json:"found"`
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(toolData(t, result), &notFound); err != nil {
		t.Fatalf("decode missing resource result: %v", err)
	}
	if notFound.Found || notFound.Kind != "Pod" || notFound.Namespace != "business" ||
		notFound.Name != "fault-bad-env-old" || !strings.Contains(notFound.Message, "不存在") {
		t.Fatalf("unexpected missing resource result: %+v", notFound)
	}
	if operation := latestOperation(t, repo); operation.Status != "succeeded" {
		t.Fatalf("missing resource lookup should be audited as succeeded: %+v", operation)
	}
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
	if !found["k8s_get"] || !found["k8s_list"] {
		t.Fatalf("resource tools missing: %+v", listResult.Tools)
	}
	if found["get_resource"] || found["describe_resource"] || found["list_resources"] {
		t.Fatalf("deprecated resource tools still listed: %+v", listResult.Tools)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"k8s_get","arguments":{"target_id":"tgt-business","incident_id":"inc-test-1","namespace":"business","kind":"pod","name":"checkout-api-1"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("k8s_get status = %d", call.Code)
	}
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected k8s_get error: %+v", result.Content)
	}
	var audited struct {
		OperationID string `json:"operation_id"`
		Data        struct {
			Resource struct {
				Kind string `json:"kind"`
			} `json:"resource"`
			RelatedPods []map[string]any `json:"related_pods"`
			Events      []map[string]any `json:"events"`
		} `json:"data"`
	}
	if err := json.Unmarshal(mustRawJSON(t, result.StructuredContent), &audited); err != nil {
		t.Fatalf("decode structured content: %v", err)
	}
	if audited.Data.Resource.Kind != "Deployment" || len(audited.Data.RelatedPods) != 1 ||
		len(audited.Data.Events) != 1 || audited.OperationID == "" {
		t.Fatalf("unexpected structured result: %+v", audited)
	}
	if !resources.describeCalled || resources.kubeconfig != "/tmp/business-kubeconfig" {
		t.Fatalf("resource provider was not called correctly: %+v", resources)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "k8s_get" || operation.Status != "succeeded" || operation.ID != audited.OperationID ||
		operation.IncidentID == nil || *operation.IncidentID != "inc-test-1" {
		t.Fatalf("operation audit mismatch: %+v / %+v", operation, audited)
	}
}

func TestMCPListResourcesPaginatesPastTwoHundred(t *testing.T) {
	items := make([]unstructured.Unstructured, 0, 205)
	for index := 0; index < 205; index++ {
		items = append(items, unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      fmt.Sprintf("pod-%03d", index),
				"namespace": "business",
			},
			"status": map[string]any{"phase": "Running"},
		}})
	}
	client := &pagedDynamicClient{items: items}
	handler, _ := newDynamicResourceMCP(t, client)
	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":205,"method":"tools/call","params":{"name":"k8s_list","arguments":{"kind":"pods","namespace":"business","full":true}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("k8s_list failed: %+v", result.Content)
	}
	var list kube.ResourceList
	if err := json.Unmarshal(toolData(t, result), &list); err != nil {
		t.Fatalf("decode paginated resource list: %v", err)
	}
	if list.Total != 205 || len(list.Items) != 205 {
		t.Fatalf("paginated k8s_list returned total=%d items=%d, want 205", list.Total, len(list.Items))
	}
	if list.Items[0].Name != "pod-000" || list.Items[204].Name != "pod-204" {
		t.Fatalf("paginated k8s_list lost rows: first=%q last=%q", list.Items[0].Name, list.Items[204].Name)
	}
	if client.listCalls < 2 {
		t.Fatalf("fake cluster observed %d list calls, want at least 2", client.listCalls)
	}
}

func TestMCPListResourcesRendersEventFields(t *testing.T) {
	client := &pagedDynamicClient{items: []unstructured.Unstructured{{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Event",
			"metadata": map[string]any{
				"name":      "checkout-backoff",
				"namespace": "business",
			},
			"involvedObject": map[string]any{
				"kind":      "Pod",
				"namespace": "business",
				"name":      "checkout-api-1",
			},
			"type":          "Warning",
			"reason":        "BackOff",
			"message":       "Back-off restarting failed container",
			"count":         int64(4),
			"lastTimestamp": time.Now().UTC().Format(time.RFC3339),
		},
	}}}
	handler, _ := newDynamicResourceMCP(t, client)

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":206,"method":"tools/call","params":{"name":"k8s_list","arguments":{"kind":"events","namespace":"business"}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("k8s_list events failed: %+v", result.Content)
	}
	var list kube.ResourceList
	if err := json.Unmarshal(toolData(t, result), &list); err != nil {
		t.Fatalf("decode event list: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("event list returned %d rows, want 1", len(list.Items))
	}
	row := list.Items[0]
	if row.Status != "Warning" || row.Reason != "BackOff" ||
		row.Object != "Pod/business/checkout-api-1" ||
		row.Message != "Back-off restarting failed container" || row.Count != 4 {
		t.Fatalf("unexpected event row: %+v", row)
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

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"k8s_get","arguments":{"kind":"pod","name":"checkout-api-1","namespace":"business"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("k8s_get status = %d", call.Code)
	}
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, call).Result, &result); err != nil {
		t.Fatalf("decode scoped tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("scoped k8s_get failed: %+v", result.Content)
	}
	if !resources.describeCalled || resources.kubeconfig != "/tmp/business-kubeconfig" {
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

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"k8s_get","arguments":{"kind":"pod","name":"checkout-api-1","namespace":"business"}}}`)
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

func TestMCPListToolsApplySessionScope(t *testing.T) {
	handler, repo, _, signer := newResourceMCP(t)
	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second target: %v", err)
	}
	now := time.Now().UTC()
	for _, input := range []store.AlertInput{
		{Kind: store.SignalAlert, Fingerprint: "a-alert", Name: "AlertA", Summary: "A alert", Severity: "warning", GroupKey: "grp-a", Namespace: "business", TargetID: "tgt-business", StartsAt: now, LastSeen: now},
		{Kind: store.SignalAlert, Fingerprint: "b-alert", Name: "AlertB", Summary: "B alert", Severity: "warning", GroupKey: "grp-b", Namespace: "business", TargetID: "tgt-second", StartsAt: now, LastSeen: now},
		{Kind: store.SignalEvent, Source: "kubernetes", Fingerprint: "a-event", Name: "EventA", Message: "A event", Severity: "warning", GroupKey: "grp-a-event", Namespace: "business", Pod: "pod-a", TargetID: "tgt-business", StartsAt: now, LastSeen: now},
		{Kind: store.SignalEvent, Source: "kubernetes", Fingerprint: "b-event", Name: "EventB", Message: "B event", Severity: "warning", GroupKey: "grp-b-event", Namespace: "business", Pod: "pod-b", TargetID: "tgt-second", StartsAt: now, LastSeen: now},
	} {
		if _, _, err := repo.CreateIncidentWithSignal(context.Background(), input, input.GroupKey, nil, now); err != nil {
			t.Fatalf("seed %s: %v", input.Fingerprint, err)
		}
	}
	secondID := ""
	page, err := repo.ListTargets(context.Background(), store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("list targets: %v", err)
	}
	for _, target := range page.Items {
		if target.Name == "second" {
			secondID = target.ID
		}
	}
	if secondID == "" {
		t.Fatal("second target id missing")
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-scoped-list", UserID: "viewer-1", Mode: auth.SessionModeChat,
		Scope: auth.SessionScope{TargetID: "tgt-business"},
	})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"list_incidents","arguments":{"page_size":50}}}`)
	result := decodeToolResult(t, call)
	var incidents struct {
		Items []struct {
			TargetID string `json:"target_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(toolData(t, result), &incidents); err != nil {
		t.Fatalf("decode incidents: %v", err)
	}
	if len(incidents.Items) == 0 {
		t.Fatal("scoped list_incidents returned no items")
	}
	for _, item := range incidents.Items {
		if item.TargetID != "tgt-business" {
			t.Fatalf("list_incidents leaked target %s", item.TargetID)
		}
	}

	if secondID == "" {
		t.Fatal("second target was not seeded")
	}
}

func TestMCPTargetReadToolsReturnCandidatesWhenScopeIsAmbiguous(t *testing.T) {
	handler, repo, _, signer := newResourceMCP(t)
	if _, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "second", Kind: "cluster", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("create second target: %v", err)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-ambiguous-read", UserID: "viewer-1", Mode: auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	for _, payload := range []string{
		`{"jsonrpc":"2.0","id":40,"method":"tools/call","params":{"name":"promql_query","arguments":{"query":"up","start":"2026-12-14T00:00:00Z","end":"2026-12-14T00:10:00Z","step":"30s"}}}`,
		`{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"logql_query","arguments":{"query":"{}","start":"2026-12-14T00:00:00Z","end":"2026-12-14T00:10:00Z"}}}`,
		`{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"list_incidents","arguments":{"page_size":10}}}`,
		`{"jsonrpc":"2.0","id":43,"method":"tools/call","params":{"name":"k8s_list","arguments":{"kind":"events"}}}`,
		`{"jsonrpc":"2.0","id":45,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"q":"Redis"}}}`,
		`{"jsonrpc":"2.0","id":46,"method":"tools/call","params":{"name":"middleware_status","arguments":{}}}`,
	} {
		call := performMCP(t, handler, token, payload)
		result := decodeToolResult(t, call)
		if result.IsError {
			t.Fatalf("candidate result should not be an error: %+v", result.Content)
		}
		var candidate struct {
			Status     string              `json:"status"`
			Candidates []map[string]string `json:"candidates"`
		}
		if err := json.Unmarshal(toolData(t, result), &candidate); err != nil {
			t.Fatalf("decode candidate result: %v", err)
		}
		if candidate.Status != "needs_target" || len(candidate.Candidates) != 2 {
			t.Fatalf("unexpected candidate result: %+v", candidate)
		}
	}
}

func decodeToolResult(t *testing.T, response *httptest.ResponseRecorder) toolResult {
	t.Helper()
	var result toolResult
	if err := json.Unmarshal(decodeRPC(t, response).Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	return result
}

func toolData(t *testing.T, result toolResult) json.RawMessage {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(mustRawJSON(t, result.StructuredContent), &envelope); err != nil {
		t.Fatalf("decode tool envelope: %v", err)
	}
	return envelope.Data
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
