package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/store"
)

const testInternalToken = "mcp-internal-test-token"

func TestMCPRequiresToken(t *testing.T) {
	handler, _, _, _ := newTestMCP(t)
	request := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`

	missing := performMCP(t, handler, "", request)
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", missing.Code)
	}
	wrong := performMCP(t, handler, "wrong-token", request)
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", wrong.Code)
	}
}

func TestMCPInitializeAndToolsList(t *testing.T) {
	handler, _, _, _ := newTestMCP(t)

	initialize := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	if initialize.Code != http.StatusOK {
		t.Fatalf("initialize status = %d, body = %s", initialize.Code, initialize.Body.String())
	}
	if initialize.Header().Get("Mcp-Session-Id") == "" {
		t.Fatal("initialize response missing Mcp-Session-Id")
	}
	response := decodeRPC(t, initialize)
	var initResult struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(response.Result, &initResult); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if initResult.ProtocolVersion != "2025-06-18" || initResult.ServerInfo.Name == "" {
		t.Fatalf("unexpected initialize result: %s", response.Result)
	}

	list := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if list.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d", list.Code)
	}
	listResponse := decodeRPC(t, list)
	var toolsResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listResponse.Result, &toolsResult); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make(map[string]bool)
	for _, tool := range toolsResult.Tools {
		names[tool.Name] = true
	}
	if !names["list_incidents"] || !names["get_incident"] || !names["get_events"] || !names["query_metrics"] || !names["query_logs"] {
		t.Fatalf("tools/list missing required tools: %+v", toolsResult.Tools)
	}
}

func TestMCPQueryMetricsSuccessAndAudit(t *testing.T) {
	var received url.Values
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received = r.URL.Query()
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{"pod":"checkout-api-1"},"values":[["1","2"],["2","4"]]}]}}`))
	}))
	t.Cleanup(prometheus.Close)
	handler, repo, _, _ := newTestMCPObservability(t, prometheus.URL, "")

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"query_metrics","arguments":{"query":"up","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z","step":"30s","target_id":"tgt-test-cluster"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("query_metrics status = %d, body = %s", call.Code, call.Body.String())
	}
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode query_metrics result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected query_metrics error: %+v", result.Content)
	}
	if received.Get("query") != "up" || received.Get("step") != "30s" {
		t.Fatalf("unexpected Prometheus query: %s", received.Encode())
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "query_metrics" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
}

func TestMCPToolCallRecordsOperations(t *testing.T) {
	handler, repo, sessionSigner, _ := newTestMCP(t)

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_incidents","arguments":{}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, body = %s", call.Code, call.Body.String())
	}
	callResponse := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(callResponse.Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result.Content)
	}
	if len(result.Content) == 0 || !strings.Contains(result.Content[0]["text"].(string), "inc-test-1") {
		t.Fatalf("unexpected tool content: %+v", result.Content)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "list_incidents" || operation.Initiator != "system" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
	if operation.ResultSummary == nil || !strings.Contains(*operation.ResultSummary, "返回 1 个故障") {
		t.Fatalf("unexpected operation result summary: %+v", operation.ResultSummary)
	}

	token, _, err := sessionSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-42",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign session token: %v", err)
	}
	get := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"inc-test-1"}}}`)
	if get.Code != http.StatusOK {
		t.Fatalf("get_incident status = %d, body = %s", get.Code, get.Body.String())
	}
	getResponse := decodeRPC(t, get)
	var getResult toolResult
	if err := json.Unmarshal(getResponse.Result, &getResult); err != nil {
		t.Fatalf("decode get_incident result: %v", err)
	}
	if getResult.IsError {
		t.Fatalf("unexpected get_incident error: %+v", getResult.Content)
	}
	operation = latestOperation(t, repo)
	if operation.Tool != "get_incident" || operation.Initiator != "agent:conv-42" || operation.Status != "succeeded" {
		t.Fatalf("unexpected agent operation: %+v", operation)
	}
	if operation.IncidentID == nil || *operation.IncidentID != "inc-test-1" {
		t.Fatalf("operation incident_id = %+v", operation.IncidentID)
	}

	missing := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"missing"}}}`)
	if missing.Code != http.StatusOK {
		t.Fatalf("missing incident status = %d", missing.Code)
	}
	missingResponse := decodeRPC(t, missing)
	var missingResult toolResult
	if err := json.Unmarshal(missingResponse.Result, &missingResult); err != nil {
		t.Fatalf("decode missing result: %v", err)
	}
	if !missingResult.IsError {
		t.Fatal("expected tool error for missing incident")
	}
	operation = latestOperation(t, repo)
	if operation.Status != "failed" {
		t.Fatalf("missing incident operation status = %q, want failed", operation.Status)
	}

	events := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_events","arguments":{"namespace":"business","pod":"checkout-api-1"}}}`)
	if events.Code != http.StatusOK {
		t.Fatalf("get_events status = %d, body = %s", events.Code, events.Body.String())
	}
	eventsResponse := decodeRPC(t, events)
	var eventsResult toolResult
	if err := json.Unmarshal(eventsResponse.Result, &eventsResult); err != nil {
		t.Fatalf("decode get_events result: %v", err)
	}
	if eventsResult.IsError || len(eventsResult.Content) == 0 ||
		!strings.Contains(eventsResult.Content[0]["text"].(string), "BackOff") {
		t.Fatalf("unexpected get_events result: %+v", eventsResult)
	}
	operation = latestOperation(t, repo)
	if operation.Tool != "get_events" || operation.Status != "succeeded" {
		t.Fatalf("unexpected get_events operation: %+v", operation)
	}
}

func TestMCPListIncidentsFiltersClosed(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	closedAt := time.Now().UTC()
	repo.incidents = append(repo.incidents, store.Incident{
		ID:           "inc-test-closed",
		Title:        "closed incident",
		Status:       "closed",
		Severity:     "warning",
		GroupKey:     "business/closed-api",
		Namespace:    "business",
		Workload:     "closed-api",
		OpenedAt:     time.Now().UTC(),
		LastSignalAt: time.Now().UTC(),
		ClosedAt:     &closedAt,
		CloseMethod:  "manual",
	})

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"list_incidents","arguments":{"status":["closed"]}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, body = %s", call.Code, call.Body.String())
	}
	response := decodeRPC(t, call)
	var result struct {
		Content []map[string]any `json:"content"`
		IsError bool             `json:"isError"`
	}
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result.Content)
	}
	text := result.Content[0]["text"].(string)
	if !strings.Contains(text, "inc-test-closed") || strings.Contains(text, "inc-test-1") {
		t.Fatalf("unexpected filtered content: %s", text)
	}
}

func TestMCPListInspectionReportsAuthAndAudit(t *testing.T) {
	handler, repo, sessionSigner, _ := newTestMCP(t)
	startedAt := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	repo.reports = []store.InspectionReport{{
		ID:                 "insp-mcp-1",
		TargetID:           "tgt-mysql",
		TargetName:         "order-mysql",
		TargetType:         "mysql",
		Status:             "warn",
		StartedAt:          startedAt,
		FinishedAt:         startedAt.Add(time.Second),
		CheckCount:         1,
		FindingsCount:      1,
		DurationMS:         1000,
		RetentionExpiresAt: startedAt.Add(90 * 24 * time.Hour),
		Checks:             []store.InspectionCheck{{ID: "chk-mcp-1", Key: "mysql.slow_query_count", Name: "MySQL 慢查询", Status: "warn"}},
	}}
	repo.reportFindings = []store.Signal{{ID: "sig-mcp-1", Kind: "finding", Source: "inspection"}}

	unauthorized := performMCP(t, handler, "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_inspection_reports","arguments":{}}}`)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated MCP status = %d, want 401", unauthorized.Code)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_inspection_reports","arguments":{"target_id":"tgt-mysql","status":["warn"]}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, body = %s", call.Code, call.Body.String())
	}
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected MCP error: %+v", result.Content)
	}
	if len(result.Content) == 0 {
		t.Fatalf("missing MCP content: %+v", result)
	}
	text, _ := result.Content[0]["text"].(string)
	var page store.InspectionReportPage
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatalf("decode report content %q: %v", text, err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != "insp-mcp-1" {
		t.Fatalf("unexpected report page: %+v", page)
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "list_inspection_reports" || operation.Initiator != "system" || operation.Status != "succeeded" {
		t.Fatalf("operation = %+v", operation)
	}
	if operation.ResultSummary == nil || !strings.Contains(*operation.ResultSummary, "返回 1 份巡检报告") {
		t.Fatalf("operation result summary = %+v", operation.ResultSummary)
	}

	token, _, err := sessionSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-inspection",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeDiagnose,
	})
	if err != nil {
		t.Fatalf("sign session token: %v", err)
	}
	diagnose := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if diagnose.Code != http.StatusOK {
		t.Fatalf("tools/list status = %d", diagnose.Code)
	}
	toolsResponse := decodeRPC(t, diagnose)
	var tools struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(toolsResponse.Result, &tools); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := false
	for _, tool := range tools.Tools {
		found = found || tool.Name == "list_inspection_reports"
	}
	if !found {
		t.Fatalf("diagnose tools missing list_inspection_reports: %+v", tools.Tools)
	}
}

func TestMCPGetIncidentReturnsRuleDiagnosis(t *testing.T) {
	handler, _, _, _ := newTestMCP(t)

	get := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"inc-test-1"}}}`)
	if get.Code != http.StatusOK {
		t.Fatalf("get_incident status = %d, body = %s", get.Code, get.Body.String())
	}
	response := decodeRPC(t, get)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode get_incident result: %v", err)
	}
	if result.IsError || len(result.Content) == 0 {
		t.Fatalf("unexpected get_incident error: %+v", result)
	}
	text, ok := result.Content[0]["text"].(string)
	if !ok {
		t.Fatalf("get_incident content is not text: %+v", result.Content)
	}
	var detail store.IncidentDetail
	if err := json.Unmarshal([]byte(text), &detail); err != nil {
		t.Fatalf("decode incident detail: %v", err)
	}
	if detail.Incident.Status != "diagnosed" {
		t.Fatalf("incident status = %q, want diagnosed", detail.Incident.Status)
	}
	if len(detail.Diagnoses) != 1 {
		t.Fatalf("diagnoses = %d, want 1", len(detail.Diagnoses))
	}
	if len(detail.Signals) != 2 || !detail.Signals[1].Suppressed ||
		detail.Signals[1].SuppressedBy == nil || *detail.Signals[1].SuppressedBy != "sig-node-1" {
		t.Fatalf("suppressed signal not returned: %+v", detail.Signals)
	}
	diagnosis := detail.Diagnoses[0]
	if diagnosis.Source != "rules" || len(diagnosis.RootCauses) != 1 {
		t.Fatalf("unexpected diagnosis: %+v", diagnosis)
	}
	if diagnosis.RootCauses[0].Confidence != 0.82 {
		t.Fatalf("confidence = %v, want 0.82", diagnosis.RootCauses[0].Confidence)
	}
}

func TestMCPToolCallReportsAuditCompletionFailure(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	repo.failCompletion = true

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_incidents","arguments":{}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("tools/call status = %d, body = %s", call.Code, call.Body.String())
	}
	var response rpcEnvelope
	if err := json.Unmarshal(call.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode JSON-RPC response: %v; body = %s", err, call.Body.String())
	}
	if response.Error == nil || !strings.Contains(response.Error.Message, "审计结果写入失败") {
		t.Fatalf("expected audit completion error, got %+v", response)
	}
	operation := latestOperation(t, repo)
	if operation.Status != "executing" {
		t.Fatalf("operation status = %q, want executing after failed completion", operation.Status)
	}
}

func TestMCPQueryMetricsInvalidPromQL(t *testing.T) {
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"invalid parameter \"query\": parse error"}`))
	}))
	t.Cleanup(prometheus.Close)
	handler, repo, _, _ := newTestMCPObservability(t, prometheus.URL, "")

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"query_metrics","arguments":{"query":"up{","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:01:00Z","step":"30s"}}}`)
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode invalid metrics result: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected invalid PromQL to be a tool error")
	}
	structured, ok := result.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structured error missing: %+v", result.StructuredContent)
	}
	errValue := structured["error"].(map[string]any)
	if errValue["code"] != "invalid_query" || !strings.Contains(errValue["message"].(string), "parse error") {
		t.Fatalf("unexpected structured error: %+v", errValue)
	}
	if operation := latestOperation(t, repo); operation.Status != "failed" {
		t.Fatalf("operation status = %q, want failed", operation.Status)
	}
}

func TestMCPQueryMetricsTimeout(t *testing.T) {
	release := make(chan struct{})
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	t.Cleanup(func() { close(release); prometheus.Close() })
	handler, _, _, _ := newTestMCPObservability(t, prometheus.URL, "", obs.WithTimeout(10*time.Millisecond))

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"query_metrics","arguments":{"query":"up","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:01:00Z","step":"30s"}}}`)
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode timeout result: %v", err)
	}
	if !result.IsError || !strings.Contains(result.Content[0]["text"].(string), "查询超时") {
		t.Fatalf("expected timeout, got %+v", result)
	}
	if result.StructuredContent == nil {
		t.Fatal("expected structured timeout error")
	}
}

func TestMCPQueryLogsSuccessInvalidLogQLAndUnreachable(t *testing.T) {
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("query") != `{job="pods",namespace="business",pod="checkout-api-1"}` {
			t.Fatalf("unexpected Loki query: %q", r.URL.Query().Get("query"))
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"stream":{"pod":"checkout-api-1","namespace":"business"},"values":[["1733712000000000000","ready"]]}]}}`))
	}))
	t.Cleanup(loki.Close)
	handler, repo, _, _ := newTestMCPObservability(t, "", loki.URL)

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"query_logs","arguments":{"query":"{job=\"pods\"}","namespace":"business","pod":"checkout-api-1","from":"2026-12-09T00:00:00Z","to":"2026-12-09T00:10:00Z","limit":100}}}`)
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode query_logs result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected query_logs error: %+v", result.Content)
	}
	if operation := latestOperation(t, repo); operation.Status != "succeeded" {
		t.Fatalf("operation status = %q, want succeeded", operation.Status)
	}

	invalid := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"query_logs","arguments":{"query":"sum(rate({job=\"pods\"}[5m]))","namespace":"business","from":"2026-12-09T00:00:00Z","to":"2026-12-09T00:10:00Z"}}}`)
	invalidResponse := decodeRPC(t, invalid)
	var invalidResult toolResult
	if err := json.Unmarshal(invalidResponse.Result, &invalidResult); err != nil {
		t.Fatalf("decode invalid LogQL result: %v", err)
	}
	if !invalidResult.IsError {
		t.Fatal("expected invalid LogQL to be a tool error")
	}
	if invalidResult.StructuredContent == nil {
		t.Fatal("expected structured LogQL error")
	}

	unreachable, _, _, _ := newTestMCPObservability(t, "", "")
	unreachableCall := performMCP(t, unreachable, testInternalToken, `{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"query_logs","arguments":{"query":"{job=\"pods\"}","from":"2026-12-09T00:00:00Z","to":"2026-12-09T00:10:00Z"}}}`)
	unreachableResponse := decodeRPC(t, unreachableCall)
	var unreachableResult toolResult
	if err := json.Unmarshal(unreachableResponse.Result, &unreachableResult); err != nil {
		t.Fatalf("decode unavailable result: %v", err)
	}
	if !unreachableResult.IsError || !strings.Contains(unreachableResult.Content[0]["text"].(string), "未配置 Loki") {
		t.Fatalf("expected readable unavailable error, got %+v", unreachableResult)
	}
}

func TestMCPRejectsExpiredAndTamperedSessionTokens(t *testing.T) {
	handler, _, _, _ := newTestMCP(t)

	expiredSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", -time.Minute)
	if err != nil {
		t.Fatalf("new expired signer: %v", err)
	}
	expired, _, err := expiredSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-expired",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	expiredResponse := performMCP(t, handler, expired, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if expiredResponse.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401", expiredResponse.Code)
	}

	validSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new valid signer: %v", err)
	}
	valid, _, err := validSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-valid",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign valid token: %v", err)
	}
	tamperedResponse := performMCP(t, handler, valid+"x", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if tamperedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("tampered token status = %d, want 401", tamperedResponse.Code)
	}

	otherSigner, err := auth.NewSessionSigner(strings.Repeat("u", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new other signer: %v", err)
	}
	foreign, _, err := otherSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-foreign",
		UserID:         "viewer-1",
		Mode:           auth.SessionModeChat,
	})
	if err != nil {
		t.Fatalf("sign foreign token: %v", err)
	}
	foreignResponse := performMCP(t, handler, foreign, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if foreignResponse.Code != http.StatusUnauthorized {
		t.Fatalf("foreign token status = %d, want 401", foreignResponse.Code)
	}
}

func newTestMCP(t *testing.T) (http.Handler, *fakeMCPRepository, *auth.SessionSigner, string) {
	t.Helper()
	repo := &fakeMCPRepository{
		incidents: []store.Incident{{
			ID:              "inc-test-1",
			Title:           "checkout-api 持续 CrashLoopBackOff",
			Status:          "diagnosed",
			Severity:        "critical",
			GroupKey:        "business/checkout-api",
			Namespace:       "business",
			Workload:        "checkout-api",
			SignalCount:     1,
			DiagnosisCount:  1,
			RootCauseTags:   []string{},
			LinksToPrevious: []string{},
			OpenedAt:        time.Now().UTC().Add(-time.Minute),
			LastSignalAt:    time.Now().UTC(),
		}},
		signals: map[string][]store.Signal{"inc-test-1": {
			{
				ID:          "sig-test-1",
				IncidentID:  "inc-test-1",
				Kind:        "alert",
				Source:      "alertmanager",
				Fingerprint: "fp-test",
				Name:        "KubePodCrashLooping",
				Message:     "Pod 在 10 分钟内重启 12 次",
				Severity:    "critical",
				Status:      "active",
				Count:       1,
				Labels:      map[string]string{"alertname": "KubePodCrashLooping"},
				FirstSeen:   time.Now().UTC().Add(-time.Minute),
				LastSeen:    time.Now().UTC(),
				CreatedAt:   time.Now().UTC().Add(-time.Minute),
			},
			{
				ID:                "sig-test-2",
				IncidentID:        "inc-test-1",
				Kind:              "alert",
				Source:            "alertmanager",
				Fingerprint:       "fp-suppressed",
				Name:              "KubePodNotReady",
				Severity:          "warning",
				Status:            "active",
				Count:             1,
				Suppressed:        true,
				SuppressedBy:      mcpStringPointer("sig-node-1"),
				SuppressionReason: "节点 NotReady 是上游根因",
				FirstSeen:         time.Now().UTC().Add(-time.Minute),
				LastSeen:          time.Now().UTC(),
				CreatedAt:         time.Now().UTC().Add(-time.Minute),
			},
		}},
		events: []store.Signal{{
			ID:          "sig-event-1",
			IncidentID:  "inc-test-1",
			Kind:        "event",
			Source:      "kubernetes",
			Fingerprint: "event-fp-test",
			Name:        "BackOff",
			Message:     "Back-off restarting failed container",
			Severity:    "warning",
			Status:      "active",
			Count:       2,
			Namespace:   "business",
			Pod:         "checkout-api-1",
			FirstSeen:   time.Now().UTC().Add(-time.Minute),
			LastSeen:    time.Now().UTC(),
			CreatedAt:   time.Now().UTC().Add(-time.Minute),
		}},
		diagnoses: map[string][]store.Diagnosis{"inc-test-1": {{
			ID:         "diag-rules-1",
			IncidentID: "inc-test-1",
			Source:     "rules",
			Summary:    "应用容器持续崩溃重启",
			RootCauses: []store.RootCauseCandidate{{
				Cause:      "Pod 容器反复退出，触发 CrashLoopBackOff",
				Confidence: 0.82,
				Evidence: []store.RootCauseEvidence{{
					Kind:    "signal",
					Summary: "告警 KubePodCrashLooping",
					Ref:     "sig-test-1",
				}},
			}},
			Steps: []store.DiagnosisStep{{
				Order:  1,
				Title:  "查看容器退出码与最后日志",
				Status: "skipped",
			}},
			Remediation: []store.Remediation{{
				Title:            "回滚最近一次工作负载变更",
				Description:      "回滚到上一个稳定 revision",
				RequiresApproval: false,
				Status:           "proposed",
			}},
			KBRefs:    []string{"SOP-CrashLoop"},
			CreatedAt: time.Now().UTC(),
		}}},
		operations: map[string]store.Operation{},
	}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: sessionSigner,
	})
	return handler, repo, sessionSigner, testInternalToken
}

type fakeMCPRepository struct {
	incidents      []store.Incident
	signals        map[string][]store.Signal
	diagnoses      map[string][]store.Diagnosis
	events         []store.Signal
	reports        []store.InspectionReport
	reportFindings []store.Signal
	operations     map[string]store.Operation
	operationSeq   int
	settings       store.AutoExecution
	failCompletion bool
}

type fakeTargetProvider struct {
	target store.Target
}

func (f *fakeTargetProvider) GetTarget(_ context.Context, id string) (store.Target, error) {
	if f.target.ID != "" && f.target.ID == id {
		return f.target, nil
	}
	return store.Target{}, store.ErrNotFound
}

func (f *fakeTargetProvider) ListTargets(_ context.Context, filter store.TargetFilter) (store.TargetPage, error) {
	if filter.Kind != "cluster" {
		return store.TargetPage{}, nil
	}
	return store.TargetPage{Items: []store.Target{f.target}, Total: 1, Page: 1, PageSize: 20}, nil
}

func (f *fakeTargetProvider) GetIncident(context.Context, string) (store.IncidentDetail, error) {
	return store.IncidentDetail{}, store.ErrNotFound
}

func newTestMCPObservability(
	t *testing.T,
	prometheusURL string,
	lokiURL string,
	options ...obs.Option,
) (http.Handler, *fakeMCPRepository, *fakeTargetProvider, *obs.Service) {
	t.Helper()
	repo := &fakeMCPRepository{operations: map[string]store.Operation{}}
	targets := &fakeTargetProvider{target: store.Target{
		ID:            "tgt-test-cluster",
		Name:          "business",
		Kind:          "cluster",
		PrometheusURL: prometheusURL,
		LokiURL:       lokiURL,
	}}
	observability := obs.NewService(targets, targets, options...)
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: sessionSigner,
		Observability: observability,
	})
	return handler, repo, targets, observability
}

func (f *fakeMCPRepository) ListIncidents(_ context.Context, filter store.IncidentFilter) (store.IncidentPage, error) {
	items := make([]store.Incident, 0, len(f.incidents))
	for _, incident := range f.incidents {
		if len(filter.Statuses) > 0 && !containsString(filter.Statuses, incident.Status) {
			continue
		}
		if len(filter.Severities) > 0 && !containsString(filter.Severities, incident.Severity) {
			continue
		}
		if len(filter.Namespaces) > 0 && !containsString(filter.Namespaces, incident.Namespace) {
			continue
		}
		items = append(items, incident)
	}
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	return store.IncidentPage{
		Items:     items,
		Total:     len(items),
		Page:      page,
		PageSize:  pageSize,
		ServerNow: time.Now().UTC(),
	}, nil
}

func (f *fakeMCPRepository) GetIncident(_ context.Context, id string) (store.IncidentDetail, error) {
	for _, incident := range f.incidents {
		if incident.ID == id {
			return store.IncidentDetail{
				Incident:   incident,
				Signals:    f.signals[id],
				Diagnoses:  append([]store.Diagnosis{}, f.diagnoses[id]...),
				Timeline:   []store.IncidentTimelineEntry{},
				Operations: []store.Operation{},
			}, nil
		}
	}
	return store.IncidentDetail{}, store.ErrNotFound
}

func (f *fakeMCPRepository) ListEvents(_ context.Context, filter store.EventFilter) (store.EventPage, error) {
	items := make([]store.Signal, 0)
	for _, event := range f.events {
		if filter.Namespace != "" && event.Namespace != filter.Namespace {
			continue
		}
		if filter.Pod != "" && event.Pod != filter.Pod {
			continue
		}
		if filter.From != nil && event.LastSeen.Before(*filter.From) {
			continue
		}
		if filter.To != nil && event.LastSeen.After(*filter.To) {
			continue
		}
		items = append(items, event)
	}
	limit := filter.Limit
	if limit < 1 || limit > 500 {
		limit = 100
	}
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return store.EventPage{Items: items, Total: total}, nil
}

func (f *fakeMCPRepository) ListInspectionReports(
	_ context.Context,
	filter store.InspectionReportFilter,
) (store.InspectionReportPage, error) {
	items := append([]store.InspectionReport{}, f.reports...)
	if filter.TargetID != "" {
		filtered := make([]store.InspectionReport, 0)
		for _, report := range items {
			if report.TargetID == filter.TargetID {
				filtered = append(filtered, report)
			}
		}
		items = filtered
	}
	if len(filter.Statuses) > 0 {
		wanted := make(map[string]bool, len(filter.Statuses))
		for _, status := range filter.Statuses {
			wanted[status] = true
		}
		filtered := make([]store.InspectionReport, 0)
		for _, report := range items {
			if wanted[report.Status] {
				filtered = append(filtered, report)
			}
		}
		items = filtered
	}
	page, pageSize := filter.Page, filter.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return store.InspectionReportPage{
		Items:    items[start:end],
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	}, nil
}

func (f *fakeMCPRepository) GetInspectionReport(_ context.Context, id string) (store.InspectionReportDetail, error) {
	for _, report := range f.reports {
		if report.ID == id {
			return store.InspectionReportDetail{InspectionReport: report, Findings: f.reportFindings}, nil
		}
	}
	return store.InspectionReportDetail{}, store.ErrNotFound
}

func (f *fakeMCPRepository) CreateOperation(_ context.Context, input store.OperationInput) (store.Operation, error) {
	f.operationSeq++
	now := time.Now().UTC()
	operation := store.Operation{
		ID:               fmt.Sprintf("op-test-%d", f.operationSeq),
		Tool:             input.Tool,
		Params:           input.Params,
		Target:           input.Target,
		Initiator:        input.Initiator,
		IncidentID:       input.IncidentID,
		Status:           input.Status,
		Risk:             input.Risk,
		HighRisk:         input.Risk == "high_risk",
		TargetID:         input.TargetID,
		TargetName:       input.TargetName,
		Auto:             input.Auto,
		GuardrailStatus:  input.GuardrailStatus,
		DiagnosisID:      input.DiagnosisID,
		RemediationIndex: input.RemediationIndex,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if input.Status == "" {
		operation.Status = "executing"
	}
	if input.Status == "executing" {
		startedAt := now
		operation.StartedAt = &startedAt
	}
	if input.Result != nil {
		encoded, _ := json.Marshal(input.Result)
		var result store.OperationResult
		_ = json.Unmarshal(encoded, &result)
		operation.Result = &result
		finishedAt := now
		operation.FinishedAt = &finishedAt
	}
	if operation.Status == "" {
		operation.Status = "executing"
	}
	if operation.Risk == "" {
		operation.Risk = "read"
	}
	if operation.GuardrailStatus == "" {
		operation.GuardrailStatus = "not_checked"
	}
	f.operations[operation.ID] = operation
	return operation, nil
}

func (f *fakeMCPRepository) CompleteOperation(_ context.Context, id, status, result string) (store.Operation, error) {
	if f.failCompletion {
		return store.Operation{}, fmt.Errorf("audit store unavailable")
	}
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	operation.Status = status
	operation.Result = &store.OperationResult{Summary: result}
	operation.ResultSummary = &result
	operation.UpdatedAt = time.Now().UTC()
	f.operations[id] = operation
	return operation, nil
}

func (f *fakeMCPRepository) GetOperation(_ context.Context, id string) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	return operation, nil
}

func (f *fakeMCPRepository) GetAutoExecution(_ context.Context) (store.AutoExecution, error) {
	return f.settings, nil
}

func (f *fakeMCPRepository) TransitionOperation(
	_ context.Context,
	id string,
	from string,
	to string,
	_ *string,
	_ *store.OperationResult,
) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	if operation.Status != from {
		return store.Operation{}, store.ErrConflict
	}
	operation.Status = to
	now := time.Now().UTC()
	if to == "executing" {
		operation.StartedAt = &now
	}
	f.operations[id] = operation
	return operation, nil
}

func (f *fakeMCPRepository) SetOperationResult(_ context.Context, id, status string, result store.OperationResult) (store.Operation, error) {
	operation, ok := f.operations[id]
	if !ok {
		return store.Operation{}, store.ErrNotFound
	}
	operation.Status = status
	operation.Result = &result
	summary := result.Summary
	if result.Error != "" {
		summary = result.Error
	}
	operation.ResultSummary = &summary
	now := time.Now().UTC()
	operation.FinishedAt = &now
	operation.UpdatedAt = now
	f.operations[id] = operation
	return operation, nil
}

func latestOperation(t *testing.T, repo *fakeMCPRepository) store.Operation {
	t.Helper()
	if repo.operationSeq == 0 {
		t.Fatal("no operation recorded")
	}
	operation, ok := repo.operations[fmt.Sprintf("op-test-%d", repo.operationSeq)]
	if !ok {
		t.Fatalf("latest operation op-test-%d not found", repo.operationSeq)
	}
	return operation
}

func performMCP(t *testing.T, handler http.Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeRPC(t *testing.T, response *httptest.ResponseRecorder) rpcEnvelope {
	t.Helper()
	var envelope rpcEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode JSON-RPC response: %v; body = %s", err, response.Body.String())
	}
	if envelope.JSONRPC != "2.0" {
		t.Fatalf("unexpected JSON-RPC version: %+v", envelope)
	}
	if envelope.Error != nil {
		t.Fatalf("JSON-RPC error: %+v", envelope.Error)
	}
	return envelope
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func mcpStringPointer(value string) *string {
	return &value
}
