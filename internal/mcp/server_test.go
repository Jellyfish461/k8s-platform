package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
	"k8s-platform/internal/teststore"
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

func TestMCPListIncidentsDiagnosisSummaryKeepsIDs(t *testing.T) {
	handler, repo, signer, _ := newTestMCP(t)
	ctx := context.Background()
	observedAt := time.Now().UTC()
	seededIDs := make([]string, 0, 20)
	for index := 0; index < 20; index++ {
		groupKey := fmt.Sprintf("business/long-incident-%02d", index)
		incident, _, err := repo.CreateIncidentWithSignal(ctx, store.AlertInput{
			Fingerprint: fmt.Sprintf("fp-long-incident-%02d", index),
			Kind:        "alert",
			Source:      "alertmanager",
			Name:        fmt.Sprintf("LongIncidentAlert-%02d", index),
			Summary:     fmt.Sprintf("故障标题-%02d ", index) + strings.Repeat("长摘要", 700),
			Message:     strings.Repeat("信号消息", 150),
			Severity:    "warning",
			Status:      "firing",
			GroupKey:    groupKey,
			Namespace:   "business",
			Workload:    fmt.Sprintf("workload-%02d", index),
			TargetID:    "tgt-business",
			StartsAt:    observedAt,
			LastSeen:    observedAt,
		}, groupKey, nil, observedAt)
		if err != nil {
			t.Fatalf("create long incident %d: %v", index, err)
		}
		seededIDs = append(seededIDs, incident.ID)
	}
	token, _, err := signer.Sign(auth.SessionIdentity{
		ConversationID: "conv-list-summary",
		UserID:         "user-1",
		Mode:           auth.SessionModeDiagnose,
		Scope:          auth.SessionScope{TargetID: "tgt-business"},
	})
	if err != nil {
		t.Fatalf("sign diagnose session: %v", err)
	}
	call := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"list_incidents","arguments":{"page_size":100}}}`)
	result := decodeToolResult(t, call)
	if result.IsError {
		t.Fatalf("list_incidents failed: %+v", result.Content)
	}
	var summary struct {
		Total    int      `json:"total"`
		Returned int      `json:"returned"`
		Names    []string `json:"names"`
		Hint     string   `json:"hint"`
	}
	if err := json.Unmarshal(toolData(t, result), &summary); err != nil {
		t.Fatalf("decode compact incident summary: %v", err)
	}
	if summary.Total < len(seededIDs) || summary.Returned != summary.Total {
		t.Fatalf("unexpected compact incident counts: %+v", summary)
	}
	if len(summary.Names) != summary.Returned {
		t.Fatalf("compact incident summary has %d names for %d items", len(summary.Names), summary.Returned)
	}
	names := make(map[string]struct{}, len(summary.Names))
	for _, name := range summary.Names {
		if strings.TrimSpace(name) == "" {
			t.Fatalf("compact incident summary contains an empty name: %+v", summary.Names)
		}
		names[name] = struct{}{}
	}
	for _, id := range seededIDs {
		if _, ok := names[id]; !ok {
			t.Fatalf("compact incident summary dropped incident %s: %+v", id, summary.Names)
		}
	}
	if !strings.Contains(summary.Hint, "不要重复查询") {
		t.Fatalf("unexpected compact incident hint: %q", summary.Hint)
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
	for _, required := range []string{
		"k8s_get", "k8s_list", "promql_query", "logql_query", "middleware_status",
		"list_incidents", "get_incident", "search_knowledge",
	} {
		if !names[required] {
			t.Fatalf("tools/list missing %s: %+v", required, toolsResult.Tools)
		}
	}
	for _, removed := range []string{
		"get_resource", "describe_resource", "list_resources", "get_events",
		"query_metrics", "query_logs", "get_target_status", "list_targets",
		"get_target_profile", "list_metric_templates", "list_remediation_definitions",
		"get_operation", "list_changes", "list_inspection_reports", "get_knowledge_entry",
	} {
		if names[removed] {
			t.Fatalf("deprecated tool %s still listed: %+v", removed, toolsResult.Tools)
		}
	}
	if names["submit_diagnosis"] {
		t.Fatalf("submit_diagnosis must not be exposed in chat mode: %+v", toolsResult.Tools)
	}
}

func TestMCPLegacyToolNamesReturnRenameHints(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	before, err := repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 200})
	if err != nil {
		t.Fatalf("list operations before legacy calls: %v", err)
	}
	cases := []struct {
		name    string
		message string
	}{
		{"get_resource", "k8s_get"},
		{"query_metrics", "promql_query"},
		{"get_target_status", "middleware_status"},
		{"list_targets", "已下线"},
		{"list_inspection_reports", "list_incidents"},
	}
	for index, item := range cases {
		call := performMCP(t, handler, testInternalToken, fmt.Sprintf(
			`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":{}}}`,
			index+1, item.name,
		))
		result := decodeToolResult(t, call)
		if !result.IsError || len(result.Content) == 0 ||
			!strings.Contains(result.Content[0]["text"].(string), item.message) {
			t.Fatalf("%s did not return rename hint: %+v", item.name, result)
		}
	}
	after, err := repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 200})
	if err != nil {
		t.Fatalf("list operations after legacy calls: %v", err)
	}
	if after.Total != before.Total {
		t.Fatalf("legacy tool hints created audit operations: before=%d after=%d", before.Total, after.Total)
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
	middlewareTarget, err := repo.CreateTarget(context.Background(), store.TargetInput{
		Name:      "mysql-owner-test",
		Kind:      "middleware",
		Type:      "mysql",
		ClusterID: "tgt-business",
	})
	if err != nil {
		t.Fatalf("create middleware target: %v", err)
	}

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"promql_query","arguments":{"query":"up","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z","step":"30s","target_id":"`+middlewareTarget.ID+`"}}}`)
	if call.Code != http.StatusOK {
		t.Fatalf("promql_query status = %d, body = %s", call.Code, call.Body.String())
	}
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode promql_query result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected promql_query error: %+v", result.Content)
	}
	if received.Get("query") != "up" || received.Get("step") != "30s" {
		t.Fatalf("unexpected Prometheus query: %s", received.Encode())
	}
	operation := latestOperation(t, repo)
	if operation.Tool != "promql_query" || operation.Status != "succeeded" {
		t.Fatalf("unexpected operation: %+v", operation)
	}
}

func TestMCPQueryMetricsAndLogsResolveIncidentTarget(t *testing.T) {
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	t.Cleanup(prometheus.Close)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	t.Cleanup(loki.Close)
	handler, repo, _, _ := newTestMCPObservability(t, prometheus.URL, loki.URL)
	opened := time.Now().UTC().Add(-5 * time.Minute)
	incident, _, err := repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-metrics-incident-target", Kind: "alert", Source: "alertmanager",
		Name: "KubePodCrashLooping", Severity: "critical", Status: "active",
		GroupKey: "business/checkout-api", Namespace: "business", Workload: "checkout-api",
		TargetID: "tgt-business",
	}, "business/checkout-api", nil, opened)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}

	metricsCall := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"promql_query","arguments":{"incident_id":"`+incident.ID+`","query":"up","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z","step":"30s"}}}`)
	metricsResult := decodeToolResult(t, metricsCall)
	if metricsResult.IsError {
		t.Fatalf("promql_query with incident_id failed: %+v", metricsResult.Content)
	}

	logsCall := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"logql_query","arguments":{"incident_id":"`+incident.ID+`","query":"{namespace=\"business\"}","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z"}}}`)
	logsResult := decodeToolResult(t, logsCall)
	if logsResult.IsError {
		t.Fatalf("logql_query with incident_id failed: %+v", logsResult.Content)
	}
}

func TestMCPToolCallRecordsOperations(t *testing.T) {
	handler, repo, sessionSigner, _ := newTestMCP(t)
	incidentID := repo.incident.ID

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
	if len(result.Content) == 0 || !strings.Contains(result.Content[0]["text"].(string), incidentID) {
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
	get := performMCP(t, handler, token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"`+incidentID+`"}}}`)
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
	if operation.IncidentID == nil || *operation.IncidentID != incidentID {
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

}

func TestMCPListIncidentsFiltersClosed(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)
	closedAt := time.Now().UTC()
	closed, _, err := repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-closed", Kind: "alert", Source: "alertmanager", Name: "Closed",
		Severity: "warning", Status: "active", GroupKey: "business/closed-api",
		Namespace: "business", Workload: "closed-api", TargetID: "tgt-business",
	}, "business/closed-api", nil, closedAt)
	if err != nil {
		t.Fatalf("create closed incident: %v", err)
	}
	if _, err := repo.CloseIncident(context.Background(), closed.ID, "resolved"); err != nil {
		t.Fatalf("close incident: %v", err)
	}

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
	if !strings.Contains(text, closed.ID) || strings.Contains(text, repo.incident.ID) {
		t.Fatalf("unexpected filtered content: %s", text)
	}
}

func TestCatalogListedReadToolsAreDispatchable(t *testing.T) {
	handler, repository, _, _ := newTestMCP(t)

	list := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	listResponse := decodeRPC(t, list)
	var toolsResult struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listResponse.Result, &toolsResult); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	listed := make(map[string]bool)
	descriptions := make(map[string]string)
	for _, tool := range toolsResult.Tools {
		listed[tool.Name] = true
		descriptions[tool.Name] = tool.Description
	}

	for _, definition := range operations.Catalog() {
		if definition.Name == "submit_diagnosis" {
			continue
		}
		if !listed[definition.Name] {
			t.Fatalf("catalog tool %s is missing from tools/list", definition.Name)
		}
		if descriptions[definition.Name] != definition.Description {
			t.Fatalf("tools/list description for %s does not match the catalog definition", definition.Name)
		}
		if definition.Write {
			continue
		}
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": definition.Name, "arguments": schemaArguments(definition)},
		})
		if err != nil {
			t.Fatalf("marshal %s: %v", definition.Name, err)
		}
		call := performMCP(t, handler, testInternalToken, string(payload))
		response := decodeRPC(t, call)
		var result toolResult
		if err := json.Unmarshal(response.Result, &result); err != nil {
			t.Fatalf("decode %s result: %v", definition.Name, err)
		}
		operation := latestOperation(t, repository)
		if operation.Tool != definition.Name {
			t.Fatalf("listed tool %s dispatched %s instead", definition.Name, operation.Tool)
		}
	}
}

func TestCatalogHandlerArgumentsMatchSchema(t *testing.T) {
	for _, definition := range operations.Catalog() {
		if definition.Write {
			if definition.Executor == nil {
				t.Fatalf("write tool %s has no executor", definition.Name)
			}
			continue
		}
		if definition.Handler == nil {
			t.Fatalf("read tool %s has no handler", definition.Name)
		}
		argumentType, found := toolArgumentTypes[definition.Name]
		if !found {
			t.Fatalf("read tool %s has no typed handler arguments", definition.Name)
		}
		if argumentType.Kind() != reflect.Struct {
			t.Fatalf("%s handler argument is %s, not struct", definition.Name, argumentType)
		}
		handlerFields := make(map[string]bool)
		for index := range argumentType.NumField() {
			field := argumentType.Field(index)
			tag := field.Tag.Get("json")
			if tag == "" || tag == "-" {
				t.Fatalf("%s handler field %s has no JSON contract", definition.Name, field.Name)
			}
			name := strings.Split(tag, ",")[0]
			if handlerFields[name] {
				t.Fatalf("%s handler repeats JSON field %s", definition.Name, name)
			}
			handlerFields[name] = true
		}
		for _, parameter := range definition.Parameters {
			if !handlerFields[parameter.Name] {
				t.Fatalf("%s schema field %s is absent from handler", definition.Name, parameter.Name)
			}
			delete(handlerFields, parameter.Name)
		}
		for name := range handlerFields {
			t.Fatalf("%s handler field %s is absent from schema", definition.Name, name)
		}
	}
}

func schemaArguments(definition operations.ToolDefinition) map[string]any {
	arguments := make(map[string]any)
	for _, parameter := range definition.Parameters {
		if parameter.Default != nil {
			arguments[parameter.Name] = parameter.Default
			continue
		}
		arguments[parameter.Name] = schemaValue(parameter)
	}
	return arguments
}

func schemaValue(parameter operations.Parameter) any {
	switch parameter.Type {
	case "boolean":
		return false
	case "integer", "number":
		value := 1
		if parameter.Minimum != nil && *parameter.Minimum > value {
			value = *parameter.Minimum
		}
		if parameter.Maximum != nil && value > *parameter.Maximum {
			value = *parameter.Maximum
		}
		return value
	case "array":
		if parameter.Items == nil {
			return []any{}
		}
		return []any{schemaValue(*parameter.Items)}
	case "object":
		return map[string]any{}
	default:
		for _, value := range parameter.Enum {
			if value != "" {
				return value
			}
		}
		if len(parameter.Examples) != 0 {
			return parameter.Examples[0]
		}
		if parameter.Format == "date-time" {
			return "2026-01-01T00:00:00Z"
		}
		return "contract-probe"
	}
}

func TestMCPDiagnoseToolsIncludeSubmitDiagnosis(t *testing.T) {
	handler, _, sessionSigner, _ := newTestMCP(t)
	token, _, err := sessionSigner.Sign(auth.SessionIdentity{
		ConversationID: "conv-diagnose-tools",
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
	found := map[string]bool{}
	for _, tool := range tools.Tools {
		found[tool.Name] = true
	}
	for _, required := range []string{
		"k8s_get", "k8s_list", "promql_query", "logql_query", "middleware_status",
		"list_incidents", "get_incident", "search_knowledge", "submit_diagnosis",
	} {
		if !found[required] {
			t.Fatalf("diagnose tools missing %s: %+v", required, tools.Tools)
		}
	}
	if found["delete_pod"] || found["restart_workload"] {
		t.Fatalf("diagnose tools expose write tools: %+v", tools.Tools)
	}
}

func TestMCPGetIncidentReturnsRuleDiagnosis(t *testing.T) {
	handler, repo, _, _ := newTestMCP(t)

	get := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"get_incident","arguments":{"incident_id":"`+repo.incident.ID+`"}}}`)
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
	if len(detail.Signals) != 3 {
		t.Fatalf("suppressed signal not returned: %+v", detail.Signals)
	}
	suppressed := false
	for _, signal := range detail.Signals {
		if signal.Fingerprint == "fp-suppressed" && signal.Suppressed && signal.SuppressedBy != nil && *signal.SuppressedBy != "" {
			suppressed = true
		}
	}
	if !suppressed {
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

func TestMCPQueryMetricsInvalidPromQL(t *testing.T) {
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"invalid parameter \"query\": parse error"}`))
	}))
	t.Cleanup(prometheus.Close)
	handler, repo, _, _ := newTestMCPObservability(t, prometheus.URL, "")

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"promql_query","arguments":{"query":"up{","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:01:00Z","step":"30s"}}}`)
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

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"promql_query","arguments":{"query":"up","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:01:00Z","step":"30s"}}}`)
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

	call := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"logql_query","arguments":{"query":"{job=\"pods\"}","namespace":"business","pod":"checkout-api-1","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z","limit":100}}}`)
	response := decodeRPC(t, call)
	var result toolResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode logql_query result: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected logql_query error: %+v", result.Content)
	}
	if operation := latestOperation(t, repo); operation.Status != "succeeded" {
		t.Fatalf("operation status = %q, want succeeded", operation.Status)
	}

	invalid := performMCP(t, handler, testInternalToken, `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"logql_query","arguments":{"query":"sum(rate({job=\"pods\"}[5m]))","namespace":"business","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z"}}}`)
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
	unreachableCall := performMCP(t, unreachable, testInternalToken, `{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"logql_query","arguments":{"query":"{job=\"pods\"}","start":"2026-12-09T00:00:00Z","end":"2026-12-09T00:10:00Z"}}}`)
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

func newTestMCP(t *testing.T) (http.Handler, *mcpFixture, *auth.SessionSigner, string) {
	t.Helper()
	ctx := context.Background()
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(ctx, store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig"}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	base := time.Now().UTC().Add(-time.Minute)
	incident, signal, err := repository.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "fp-test", Kind: "alert", Source: "alertmanager",
		Name: "KubePodCrashLooping", Message: "Pod 在 10 分钟内重启 12 次",
		Severity: "critical", Status: "active", GroupKey: "business/checkout-api",
		Namespace: "business", Workload: "checkout-api", TargetID: "tgt-business",
		Labels: map[string]string{"alertname": "KubePodCrashLooping"},
	}, "business/checkout-api", nil, base)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	_, suppressed, err := repository.AttachSignalToIncident(ctx, store.AlertInput{
		Fingerprint: "fp-suppressed", Kind: "alert", Source: "alertmanager",
		Name: "KubePodNotReady", Severity: "warning", Status: "active", TargetID: "tgt-business",
	}, incident.ID, base, incident.Severity)
	if err != nil {
		t.Fatalf("attach suppressed signal: %v", err)
	}
	if _, err := repository.ApplySignalSuppressions(ctx, incident.ID, []store.SignalSuppression{{
		SignalID: suppressed.ID, SuppressedBy: signal.ID,
		Reason: "节点 NotReady 是上游根因",
	}}, func(values ...string) string {
		best := ""
		rank := map[string]int{"critical": 3, "warning": 2, "info": 1}
		for _, value := range values {
			if rank[value] > rank[best] {
				best = value
			}
		}
		return best
	}); err != nil {
		t.Fatalf("suppress signal: %v", err)
	}
	if _, _, err := repository.AttachSignalToIncident(ctx, store.AlertInput{
		Fingerprint: "event-fp-test", Kind: "event", Source: "kubernetes",
		Name: "BackOff", Message: "Back-off restarting failed container",
		Severity: "warning", Status: "active", Namespace: "business",
		Pod: "checkout-api-1", RawRef: "event-1", Count: 2, TargetID: "tgt-business",
	}, incident.ID, base, incident.Severity); err != nil {
		t.Fatalf("attach event: %v", err)
	}
	diagnosis := store.Diagnosis{
		IncidentID: incident.ID, Source: "rules", Summary: "应用容器持续崩溃重启",
		RootCauses: []store.RootCauseCandidate{{Cause: "Pod 容器反复退出，触发 CrashLoopBackOff", Confidence: 0.82,
			Evidence: []store.RootCauseEvidence{{Kind: "signal", Summary: "告警 KubePodCrashLooping", Ref: signal.ID}}}},
		Steps:       []store.DiagnosisStep{{Order: 1, Title: "查看容器退出码与最后日志", Status: "skipped"}},
		Remediation: []store.Remediation{{Title: "回滚最近一次工作负载变更", Description: "回滚到上一个稳定 revision", RequiresApproval: false, Status: "proposed"}},
		KBRefs:      []string{"SOP-CrashLoop"},
	}
	if _, err := repository.UpsertDiagnosis(ctx, diagnosis); err != nil {
		t.Fatalf("upsert diagnosis: %v", err)
	}
	repo := &mcpFixture{Postgres: repository, incident: incident}
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: sessionSigner,
		Targets:       repo,
		Knowledge:     knowledge.NewService(repo, nil, time.Second),
	})
	return handler, repo, sessionSigner, testInternalToken
}

type mcpFixture struct {
	*store.Postgres
	incident store.Incident
}

func newTestMCPObservability(
	t *testing.T,
	prometheusURL string,
	lokiURL string,
	options ...obs.Option,
) (http.Handler, *mcpFixture, *auth.SessionSigner, *obs.Service) {
	t.Helper()
	repository := teststore.Repository(t)
	if err := repository.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{ID: "tgt-business", Name: "business", KubeconfigPath: "/tmp/business-kubeconfig", PrometheusURL: prometheusURL, LokiURL: lokiURL}); err != nil {
		t.Fatalf("ensure business target: %v", err)
	}
	repo := &mcpFixture{Postgres: repository}
	observability := obs.NewService(repository, repository, options...)
	sessionSigner, err := auth.NewSessionSigner(strings.Repeat("t", 32), "k8s-platform-test", time.Hour)
	if err != nil {
		t.Fatalf("new session signer: %v", err)
	}
	handler := NewServer(repo, Options{
		Version:       "test",
		InternalToken: testInternalToken,
		SessionSigner: sessionSigner,
		Targets:       repository,
		Observability: observability,
	})
	return handler, repo, sessionSigner, observability
}

func latestOperation(t *testing.T, repo *mcpFixture) store.Operation {
	t.Helper()
	page, err := repo.ListOperations(context.Background(), store.OperationFilter{Page: 1, PageSize: 1})
	if err != nil {
		t.Fatalf("list operations: %v", err)
	}
	if page.Total == 0 || len(page.Items) == 0 {
		t.Fatal("no operation recorded")
	}
	return page.Items[0]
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
