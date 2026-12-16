package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition was not met within %s", timeout)
}

func seedIncident(t *testing.T, repo *store.Postgres, title, status, severity string) store.Incident {
	t.Helper()
	observedAt := time.Now().UTC()
	incident, _, err := repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-" + title,
		Name:        "KubePodCrashLooping",
		Summary:     title,
		Message:     "Pod 反复重启，最近事件为 Back-off restarting failed container。",
		Severity:    severity,
		Status:      "firing",
		GroupKey:    "business/test",
		Namespace:   "business",
		Workload:    "checkout-api",
		TargetID:    "tgt-business",
		StartsAt:    observedAt,
		LastSeen:    observedAt,
	}, "business/test", nil, observedAt)
	if err != nil {
		t.Fatalf("create incident: %v", err)
	}
	if status == "diagnosed" {
		if _, err := repo.UpsertDiagnosis(context.Background(), store.Diagnosis{
			IncidentID: incident.ID,
			Source:     "rules",
			Summary:    title,
		}); err != nil {
			t.Fatalf("upsert diagnosis: %v", err)
		}
	}
	return incident
}

func TestConversationOwnershipAndMessageRestore(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	admin := loginToken(t, router, "admin@example.invalid", "correct-password")

	created := performRequest(router, http.MethodPost, "/api/v1/conversations", viewer, `{"title":"巡检排查","mode":"chat"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d, body = %s", created.Code, created.Body.String())
	}
	var conversation store.Conversation
	if err := json.Unmarshal(created.Body.Bytes(), &conversation); err != nil {
		t.Fatalf("decode conversation: %v", err)
	}
	if conversation.ID == "" || conversation.Mode != "chat" || conversation.UserID == "" {
		t.Fatalf("unexpected conversation: %+v", conversation)
	}

	owner := performRequest(router, http.MethodGet, "/api/v1/conversations/"+conversation.ID, viewer, "")
	if owner.Code != http.StatusOK {
		t.Fatalf("owner get status = %d", owner.Code)
	}
	other := performRequest(router, http.MethodGet, "/api/v1/conversations/"+conversation.ID, admin, "")
	if other.Code != http.StatusNotFound {
		t.Fatalf("other user status = %d, want 404", other.Code)
	}
}

func TestConversationModeMismatchReturnsConflictWithoutSideEffects(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	created := performRequest(router, http.MethodPost, "/api/v1/conversations", viewer, `{
		"title":"诊断会话",
		"mode":"diagnose",
		"scope":{"target_id":"tgt-business","namespace":"business"}
	}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create diagnose conversation status = %d, body = %s", created.Code, created.Body.String())
	}
	var conversation store.Conversation
	if err := json.Unmarshal(created.Body.Bytes(), &conversation); err != nil {
		t.Fatalf("decode diagnose conversation: %v", err)
	}

	attempt := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"conversation_id":"`+conversation.ID+`",
		"mode":"chat",
		"prompt":"误用诊断会话",
		"scope":{"target_id":"tgt-business","namespace":"other"}
	}`)
	if attempt.Code != http.StatusConflict {
		t.Fatalf("mode mismatch status = %d, want 409, body = %s", attempt.Code, attempt.Body.String())
	}
	var failure struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(attempt.Body.Bytes(), &failure); err != nil {
		t.Fatalf("decode mode mismatch error: %v", err)
	}
	if failure.Error.Code != "conversation_mode_mismatch" || failure.Error.Message == "" {
		t.Fatalf("unexpected mode mismatch error: %+v", failure)
	}

	after := performRequest(router, http.MethodGet, "/api/v1/conversations/"+conversation.ID, viewer, "")
	if after.Code != http.StatusOK {
		t.Fatalf("get conversation status = %d, body = %s", after.Code, after.Body.String())
	}
	var unchanged store.Conversation
	if err := json.Unmarshal(after.Body.Bytes(), &unchanged); err != nil {
		t.Fatalf("decode unchanged conversation: %v", err)
	}
	if unchanged.Mode != "diagnose" || unchanged.Scope == nil ||
		unchanged.Scope.TargetID != "tgt-business" || unchanged.Scope.Namespace != "business" ||
		unchanged.ActiveRunID != "" || unchanged.MessageCount != 0 {
		t.Fatalf("mode mismatch changed conversation: %+v", unchanged)
	}

	messages := performRequest(router, http.MethodGet, "/api/v1/conversations/"+conversation.ID+"/messages", viewer, "")
	if messages.Code != http.StatusOK {
		t.Fatalf("list messages status = %d, body = %s", messages.Code, messages.Body.String())
	}
	var page store.MessagePage
	if err := json.Unmarshal(messages.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("mode mismatch wrote messages: %+v", page)
	}
}

func TestChatRunCreatesAndReusesConversation(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	first := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"mode":"chat",
		"prompt":"第一轮聊天"
	}`)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first chat run status = %d, body = %s", first.Code, first.Body.String())
	}
	var firstRun store.AgentRun
	if err := json.Unmarshal(first.Body.Bytes(), &firstRun); err != nil {
		t.Fatalf("decode first chat run: %v", err)
	}
	if firstRun.ConversationID == "" || firstRun.Mode != "chat" {
		t.Fatalf("unexpected first chat run: %+v", firstRun)
	}
	waitFor(t, 2*time.Second, func() bool {
		response := performRequest(router, http.MethodGet, "/api/v1/runs/"+firstRun.ID, viewer, "")
		if response.Code != http.StatusOK {
			return false
		}
		var current store.AgentRun
		if err := json.Unmarshal(response.Body.Bytes(), &current); err != nil {
			return false
		}
		return current.Status != "running" && current.Status != "queued"
	})

	second := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"conversation_id":"`+firstRun.ConversationID+`",
		"mode":"chat",
		"prompt":"第二轮聊天"
	}`)
	if second.Code != http.StatusAccepted {
		t.Fatalf("reused chat run status = %d, body = %s", second.Code, second.Body.String())
	}
	var secondRun store.AgentRun
	if err := json.Unmarshal(second.Body.Bytes(), &secondRun); err != nil {
		t.Fatalf("decode reused chat run: %v", err)
	}
	if secondRun.ConversationID != firstRun.ConversationID || secondRun.Mode != "chat" {
		t.Fatalf("unexpected reused chat run: %+v", secondRun)
	}

	fetched := performRequest(router, http.MethodGet, "/api/v1/runs/"+secondRun.ID, viewer, "")
	if fetched.Code != http.StatusOK {
		t.Fatalf("get reused chat run status = %d, body = %s", fetched.Code, fetched.Body.String())
	}
	var persisted store.AgentRun
	if err := json.Unmarshal(fetched.Body.Bytes(), &persisted); err != nil {
		t.Fatalf("decode persisted chat run: %v", err)
	}
	if persisted.ConversationID != firstRun.ConversationID || persisted.Mode != "chat" {
		t.Fatalf("unexpected persisted chat run: %+v", persisted)
	}
}

func TestAgentRunPersistsEventsMessagesAndReplaysSSE(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	incident := seedIncident(t, harness.repo, "checkout-api CrashLoopBackOff", "diagnosed", "critical")
	harness.agentClient.stream = strings.Join([]string{
		`event: tool.started`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__list_incidents","params":{"status":"open"},"status":"running","risk":"read","requires_approval":false}`,
		``,
		`event: tool.finished`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__list_incidents","params":{"status":"open"},"status":"executed","summary":"返回 2 个故障","requires_approval":false}`,
		``,
		`event: message.delta`,
		`data: {"message_id":"run-assistant","delta":"当前"}`,
		``,
		`event: run.completed`,
		`data: {"message":{"id":"msg-fake","conversation_id":"conv-fake","role":"assistant","content":"当前有两个故障。","status":"complete","created_at":"2026-12-12T10:00:00Z"},"summary":"当前有两个故障。"}`,
		``,
	}, "\n")

	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	start := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"现在有什么故障？","incident_id":"`+incident.ID+`","page_context":{"route":"/incidents/`+incident.ID+`","page_title":"故障详情","incident_id":"`+incident.ID+`","summary":"当前故障详情"}}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", start.Code, start.Body.String())
	}
	var run store.AgentRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if len(harness.agentClient.starts) != 1 {
		t.Fatalf("agent starts = %d, want 1", len(harness.agentClient.starts))
	}
	agentRequest := harness.agentClient.starts[0]
	validateContractJSON(t, loadContractSchemas(t), "AgentRunRequest", mustContractJSON(t, agentRequest))
	sessionIdentity, err := harness.sessionSigner.Verify(agentRequest.MCPToken)
	if err != nil {
		t.Fatalf("verify MCP token: %v", err)
	}
	if sessionIdentity.UserID != harness.users.viewer.ID || sessionIdentity.Mode != auth.SessionModeChat || sessionIdentity.ConversationID == "" {
		t.Fatalf("unexpected MCP token identity: %+v", sessionIdentity)
	}
	if sessionIdentity.Scope.TargetID != "tgt-business" || sessionIdentity.Scope.Namespace != "business" || sessionIdentity.Scope.IncidentID != incident.ID {
		t.Fatalf("unexpected MCP token scope: %+v", sessionIdentity.Scope)
	}
	if agentRequest.Scope == nil || agentRequest.Scope.TargetID != "tgt-business" || agentRequest.Scope.Namespace != "business" {
		t.Fatalf("unexpected run scope: %+v", agentRequest.Scope)
	}
	if agentRequest.Context == nil || len(agentRequest.Context.Targets) != 1 ||
		agentRequest.Context.Targets[0].ID != "tgt-business" || agentRequest.Context.Targets[0].Name != "business" {
		t.Fatalf("unexpected target context: %+v", agentRequest.Context)
	}
	if len(agentRequest.Context.Namespaces) != 1 || agentRequest.Context.Namespaces[0] != "business" {
		t.Fatalf("unexpected namespace context: %+v", agentRequest.Context)
	}
	if agentRequest.Context.Incident == nil || agentRequest.Context.Incident.ID != incident.ID || agentRequest.Context.Incident.Summary == "" {
		t.Fatalf("unexpected incident context: %+v", agentRequest.Context.Incident)
	}

	waitForRunEvent(t, harness.repo, run.ID, "run.completed", func(event store.StoredRunEvent) bool {
		completed, _ := harness.repo.GetAgentRunInternal(context.Background(), run.ID)
		return completed.Status == "completed"
	})
	messages, err := harness.repo.ListConversationHistory(context.Background(), run.ConversationID, 20)
	if err != nil {
		t.Fatalf("list history: %v", err)
	}
	if len(messages) != 3 {
		t.Fatalf("messages = %d, want user + tool + assistant", len(messages))
	}
	if messages[0].Role != "user" || messages[1].Role != "tool" || messages[2].Role != "assistant" {
		t.Fatalf("unexpected message roles: %s/%s/%s", messages[0].Role, messages[1].Role, messages[2].Role)
	}
	if messages[1].ToolCall == nil || messages[1].ToolCall.Tool != "list_incidents" || messages[1].ToolCall.ID != "tc-1" {
		t.Fatalf("unexpected tool message: %+v", messages[1])
	}

	events := performRequest(router, http.MethodGet, "/api/v1/runs/"+run.ID+"/events", token, "")
	if events.Code != http.StatusOK {
		t.Fatalf("events status = %d", events.Code)
	}
	body := events.Body.String()
	for _, expected := range []string{"event: run.status", "event: tool.started", "event: tool.finished", "event: run.completed", "id: 0"} {
		if !strings.Contains(body, expected) {
			t.Fatalf("SSE body missing %q: %s", expected, body)
		}
	}
}

func TestConversationScopeFollowsNewIncidentTarget(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	if err := harness.repo.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-second", Name: "second", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure second target: %v", err)
	}
	now := time.Now().UTC()
	incident, _, err := harness.repo.CreateIncidentWithSignal(context.Background(), store.AlertInput{
		Fingerprint: "fp-second", Name: "KubePodCrashLooping", Summary: "second cluster crash",
		Message: "second cluster pod restarting", Severity: "warning", Status: "firing",
		GroupKey: "second/business/checkout-api", Namespace: "business", Workload: "checkout-api",
		TargetID: "tgt-second", StartsAt: now, LastSeen: now,
	}, "second/business/checkout-api", nil, now)
	if err != nil {
		t.Fatalf("seed second incident: %v", err)
	}

	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	created := performRequest(router, http.MethodPost, "/api/v1/conversations", viewer, `{"title":"scoped","mode":"chat","scope":{"target_id":"tgt-business"}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d, body = %s", created.Code, created.Body.String())
	}
	var conversation store.Conversation
	if err := json.Unmarshal(created.Body.Bytes(), &conversation); err != nil {
		t.Fatalf("decode conversation: %v", err)
	}

	start := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"conversation_id":"`+conversation.ID+`",
		"mode":"chat",
		"prompt":"这个新故障属于哪个集群？",
		"incident_id":"`+incident.ID+`",
		"page_context":{"route":"/incidents/`+incident.ID+`","page_title":"故障详情","incident_id":"`+incident.ID+`"}
	}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", start.Code, start.Body.String())
	}
	if len(harness.agentClient.starts) != 1 {
		t.Fatalf("agent starts = %d, want 1", len(harness.agentClient.starts))
	}
	if scope := harness.agentClient.starts[0].Scope; scope == nil || scope.TargetID != "tgt-second" {
		t.Fatalf("new incident did not override saved scope: %+v", scope)
	}
}

func TestPageTargetOutranksExplicitChatScope(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	if err := harness.repo.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-second", Name: "second", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure second target: %v", err)
	}
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	start := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"mode":"chat",
		"prompt":"比较两个集群",
		"scope":{"target_id":"tgt-second","namespace":"business"},
		"page_context":{"route":"/targets/tgt-business","page_title":"目标管理","target_id":"tgt-business"}
	}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", start.Code, start.Body.String())
	}
	if len(harness.agentClient.starts) != 1 {
		t.Fatalf("agent starts = %d, want 1", len(harness.agentClient.starts))
	}
	scope := harness.agentClient.starts[0].Scope
	if scope == nil || scope.TargetID != "tgt-business" || scope.Namespace != "" {
		t.Fatalf("page target did not outrank explicit scope: %+v", scope)
	}
}

func TestExplicitTargetDropsMismatchedIncident(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	if err := harness.repo.EnsureClusterTarget(context.Background(), store.BootstrapClusterTarget{
		ID: "tgt-second", Name: "second", KubeconfigPath: "/tmp/second-kubeconfig",
	}); err != nil {
		t.Fatalf("ensure second target: %v", err)
	}
	incident := seedIncident(t, harness.repo, "checkout-api crash", "open", "critical")
	viewer := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	start := performRequest(router, http.MethodPost, "/api/v1/runs", viewer, `{
		"mode":"chat",
		"prompt":"切换到第二个集群",
		"scope":{"target_id":"tgt-second","namespace":"business"},
		"incident_id":"`+incident.ID+`",
		"page_context":{"route":"/incidents/`+incident.ID+`","page_title":"故障详情","incident_id":"`+incident.ID+`"}
	}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start run status = %d, body = %s", start.Code, start.Body.String())
	}
	agentRequest := harness.agentClient.starts[0]
	scope := agentRequest.Scope
	if scope == nil || scope.TargetID != "tgt-second" || scope.IncidentID != "" || scope.Namespace != "business" {
		t.Fatalf("mismatched incident leaked into explicit target scope: %+v", scope)
	}
	if agentRequest.IncidentID != "" {
		t.Fatalf("mismatched incident leaked into agent request: %q", agentRequest.IncidentID)
	}
	if agentRequest.PageContext == nil || agentRequest.PageContext.IncidentID != "" || agentRequest.PageContext.TargetID != "tgt-second" {
		t.Fatalf("mismatched incident leaked into page context: %+v", agentRequest.PageContext)
	}
	if agentRequest.Context == nil || agentRequest.Context.Incident != nil {
		t.Fatalf("mismatched incident leaked into agent context: %+v", agentRequest.Context)
	}
}

func TestAgentRunConcurrencyAndAbort(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	harness.agentClient.stream = ""
	harness.agentClient.holdOpen = true
	harness.agentClient.release = make(chan struct{})
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")

	first := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"第一轮"}`)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first run status = %d, body = %s", first.Code, first.Body.String())
	}
	var run store.AgentRun
	if err := json.Unmarshal(first.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode first run: %v", err)
	}

	second := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"第二轮"}`)
	if second.Code != http.StatusConflict {
		t.Fatalf("second run status = %d, body = %s", second.Code, second.Body.String())
	}

	abort := performRequest(router, http.MethodPost, "/api/v1/runs/"+run.ID+"/abort", token, "")
	if abort.Code != http.StatusAccepted {
		t.Fatalf("abort status = %d, body = %s", abort.Code, abort.Body.String())
	}
	if len(harness.agentClient.aborts) != 1 || harness.agentClient.aborts[0] != run.ID {
		t.Fatalf("agent aborts = %+v", harness.agentClient.aborts)
	}

	_, _ = harness.repo.FinishAgentRun(context.Background(), run.ID, "aborted", "", "已中止运行")
	finished := performRequest(router, http.MethodPost, "/api/v1/runs/"+run.ID+"/abort", token, "")
	if finished.Code != http.StatusConflict {
		t.Fatalf("finished abort status = %d, want 409", finished.Code)
	}
}

func TestAgentDiagnoseParsesContractAndWritesBack(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	incident := seedIncident(t, harness.repo, "checkout-api CrashLoopBackOff", "open", "critical")
	operation, err := harness.repo.CreateOperation(context.Background(), store.OperationInput{
		Tool:       "describe_resource",
		Params:     json.RawMessage(`{"namespace":"business","kind":"deployment","name":"checkout-api"}`),
		Target:     json.RawMessage(`{}`),
		Initiator:  "agent:conv-test",
		IncidentID: mcpStringPointerValue(incident.ID),
	})
	if err != nil {
		t.Fatalf("create operation: %v", err)
	}
	_, _ = harness.repo.CompleteOperation(context.Background(), operation.ID, "succeeded", "描述 Deployment")
	contract := map[string]any{
		"root_causes": []any{map[string]any{
			"cause":      "Deployment 模板引用了无效配置",
			"confidence": 0.82,
			"evidence":   []any{map[string]any{"kind": "resource", "summary": "Deployment 环境变量异常"}},
		}},
		"steps_taken": []any{map[string]any{
			"order": 1, "title": "读取 Deployment", "tool": "describe_resource",
			"tool_call_id": "tc-1", "operation_id": operation.ID, "status": "completed",
		}},
		"remediation": []any{map[string]any{
			"title": "回滚 Deployment", "description": "回滚到上一个稳定版本",
			"tool": "rollback_workload", "params": map[string]any{"namespace": "business", "name": "checkout-api"},
		}},
		"summary": "Deployment 配置异常导致容器启动失败",
	}
	contractRaw, _ := json.Marshal(contract)
	payload, _ := json.Marshal(map[string]any{
		"message": map[string]any{
			"id": "msg-fake", "conversation_id": "conv-fake", "role": "assistant",
			"content": string(contractRaw), "status": "complete", "created_at": "2026-12-12T10:00:00Z",
		},
		"contract": json.RawMessage(contractRaw),
		"summary":  "Deployment 配置异常导致容器启动失败",
	})
	harness.agentClient.stream = strings.Join([]string{
		`event: tool.started`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__describe_resource","params":{"namespace":"business"},"status":"running","risk":"read","requires_approval":false}`,
		``,
		`event: tool.finished`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__describe_resource","params":{"namespace":"business"},"status":"executed","summary":"描述 Deployment","operation_id":"` + operation.ID + `","requires_approval":false}`,
		``,
		`event: run.completed`,
		`data: ` + string(payload),
		``,
	}, "\n")

	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token, `{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start diagnose status = %d, body = %s", start.Code, start.Body.String())
	}
	var run store.AgentRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	waitForRunEvent(t, harness.repo, run.ID, "run.completed", nil)
	detail, err := harness.repo.GetIncident(context.Background(), incident.ID)
	if err != nil {
		t.Fatalf("get incident: %v", err)
	}
	if detail.Incident.Status != "diagnosed" || len(detail.Diagnoses) != 1 {
		t.Fatalf("unexpected incident/detail: %+v %+v", detail.Incident, detail.Diagnoses)
	}
	diagnosis := detail.Diagnoses[0]
	if diagnosis.Source != "agent" || diagnosis.RunID != run.ID || diagnosis.Summary != "Deployment 配置异常导致容器启动失败" {
		t.Fatalf("unexpected diagnosis: %+v", diagnosis)
	}
	if len(diagnosis.Steps) != 1 || diagnosis.Steps[0].OperationID != operation.ID || diagnosis.Steps[0].Tool != "describe_resource" {
		t.Fatalf("diagnosis steps do not match operation audit: %+v", diagnosis.Steps)
	}
	if len(diagnosis.Remediation) != 1 || !diagnosis.Remediation[0].RequiresApproval || diagnosis.Remediation[0].Risk != "high_risk" {
		t.Fatalf("remediation was not forced into proposal state: %+v", diagnosis.Remediation)
	}
	events, err := harness.repo.ListRunEventsAfter(context.Background(), run.ID, -1)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	found := false
	for _, event := range events {
		var completed runCompletedData
		if event.Type == "run.completed" && json.Unmarshal(event.Payload, &completed) == nil && completed.Diagnosis != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("run.completed diagnosis event missing: %+v", events)
	}
}

func TestAgentDiagnoseInvalidContractFailsExplicitly(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	incident := seedIncident(t, harness.repo, "invalid contract", "open", "warning")
	harness.agentClient.stream = strings.Join([]string{
		`event: run.completed`,
		`data: {"message":{"id":"msg-invalid","conversation_id":"conv-invalid","role":"assistant","content":"not json","status":"complete","created_at":"2026-12-12T10:00:00Z"},"summary":"not json"}`,
		``,
	}, "\n")
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token, `{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start diagnose status = %d", start.Code)
	}
	var run store.AgentRun
	if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	waitForRunEvent(t, harness.repo, run.ID, "run.failed", func(event store.StoredRunEvent) bool {
		finished, _ := harness.repo.GetAgentRunInternal(context.Background(), run.ID)
		return finished.Status == "failed" && finished.Error == "diagnosis_contract_invalid" &&
			strings.Contains(string(event.Payload), "diagnosis_contract_invalid")
	})
	detail, _ := harness.repo.GetIncident(context.Background(), incident.ID)
	if len(detail.Diagnoses) != 0 || detail.Incident.Status != "open" {
		t.Fatalf("invalid contract wrote diagnosis: %+v", detail)
	}
	events, _ := harness.repo.ListRunEventsAfter(context.Background(), run.ID, -1)
	if len(events) == 0 || !strings.Contains(string(events[len(events)-1].Payload), "不是合法 JSON") {
		t.Fatalf("explicit failure event missing: %+v", events)
	}
}

func TestAgentDiagnoseDowngradesUnverifiedRemediationDefinition(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	incident := seedIncident(t, harness.repo, "invalid remediation definition", "open", "warning")
	token := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	cases := []struct {
		name         string
		remediation  string
		wantTool     string
		wantApproval bool
	}{
		{
			name:         "unknown definition",
			remediation:  `{"id":"missing-definition","title":"重启","description":"重启工作负载","tool":"restart_workload"}`,
			wantTool:     "restart_workload",
			wantApproval: true,
		},
		{
			name:         "mismatched tool",
			remediation:  `{"id":"restart-and-verify","title":"扩容","description":"扩容工作负载","tool":"scale_workload"}`,
			wantTool:     "scale_workload",
			wantApproval: true,
		},
		{
			name:         "unsupported tool",
			remediation:  `{"id":"update-configmap","title":"修改配置","description":"修改 ConfigMap","tool":"update_configmap","params":{"name":"demo"},"risk":"high_risk"}`,
			wantTool:     "",
			wantApproval: false,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			contractRaw := `{"root_causes":[{"cause":"原因未知","confidence":0.1,"evidence":[]}],"steps_taken":[],"remediation":[` +
				testCase.remediation + `],"summary":"invalid remediation"}`
			payload, _ := json.Marshal(map[string]any{
				"message": map[string]any{
					"id": "msg-bad-definition", "conversation_id": "conv-bad", "role": "assistant",
					"content": contractRaw, "status": "complete", "created_at": "2026-12-12T10:00:00Z",
				},
				"contract": json.RawMessage(contractRaw),
				"summary":  "invalid remediation",
			})
			harness.agentClient.stream = "event: run.completed\ndata: " + string(payload) + "\n\n"
			start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", token,
				`{"mode":"diagnose","prompt":"诊断","incident_id":"`+incident.ID+`"}`)
			if start.Code != http.StatusAccepted {
				t.Fatalf("start diagnose status = %d, body = %s", start.Code, start.Body.String())
			}
			var run store.AgentRun
			if err := json.Unmarshal(start.Body.Bytes(), &run); err != nil {
				t.Fatalf("decode run: %v", err)
			}
			waitForRunEvent(t, harness.repo, run.ID, "run.completed", nil)
			detail, _ := harness.repo.GetIncident(context.Background(), incident.ID)
			if len(detail.Diagnoses) != 1 || detail.Incident.Status != "diagnosed" {
				t.Fatalf("diagnosis was not retained: %+v", detail)
			}
			remediation := detail.Diagnoses[0].Remediation
			if len(remediation) != 1 || remediation[0].ID != "" {
				t.Fatalf("unverified remediation definition was not downgraded: %+v", remediation)
			}
			if remediation[0].Tool != testCase.wantTool ||
				remediation[0].RequiresApproval != testCase.wantApproval {
				t.Fatalf("unexpected normalized remediation: %+v", remediation[0])
			}
		})
	}
}

func mcpStringPointerValue(value string) *string {
	return &value
}

func waitForRunEvent(t *testing.T, repo *store.Postgres, runID, eventType string, condition func(store.StoredRunEvent) bool) {
	t.Helper()
	var found bool
	waitFor(t, time.Second, func() bool {
		events, _ := repo.ListRunEventsAfter(context.Background(), runID, -1)
		for _, event := range events {
			if event.Type == eventType && (condition == nil || condition(event)) {
				found = true
			}
		}
		return found
	})
	_ = found
}

func TestAgentRunRejectsFifthConcurrentRun(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	users := []string{
		harness.users.admin.ID,
		harness.users.approver.ID,
		harness.users.viewer.ID,
	}
	extraUser := addUser(t, harness.repo, "fourth-user@example.invalid", "第四用户", auth.RoleViewer, "fourth-password")
	users = append(users, extraUser.ID)
	for index := range 4 {
		userConversation, err := harness.repo.CreateConversation(context.Background(), store.ConversationInput{UserID: users[index], Mode: "chat", Title: "other"})
		if err != nil {
			t.Fatalf("create conversation %d: %v", index, err)
		}
		if _, err := harness.repo.CreateAgentRun(context.Background(), userConversation.ID, users[index], "chat", "", "other"); err != nil {
			t.Fatalf("create run %d: %v", index, err)
		}
	}

	response := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"第五个运行"}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("fifth run status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestMiddlewareIncidentScopeResolvesToOwningCluster(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	ctx := context.Background()
	middleware, err := harness.repo.CreateTarget(ctx, store.TargetInput{
		Name: "order-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql.middleware", Port: 3306, ClusterID: "tgt-business",
		SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"mysql-password"},
		},
	})
	if err != nil {
		t.Fatalf("create middleware target: %v", err)
	}
	observedAt := time.Now().UTC()
	incident, _, err := harness.repo.CreateIncidentWithSignal(ctx, store.AlertInput{
		Fingerprint: "fp-middleware-scope",
		Name:        "MySQLSlowQueries",
		Summary:     "MySQL 慢查询",
		Message:     "MySQL 慢查询数量超过阈值。",
		Severity:    "warning",
		Status:      "firing",
		GroupKey:    "middleware/order-mysql",
		Namespace:   "middleware",
		Workload:    "order-mysql",
		TargetID:    middleware.ID,
		StartsAt:    observedAt,
		LastSeen:    observedAt,
	}, "middleware/order-mysql", nil, observedAt)
	if err != nil {
		t.Fatalf("create middleware incident: %v", err)
	}

	viewer := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", viewer, `{
		"mode":"diagnose",
		"prompt":"诊断 MySQL 慢查询",
		"incident_id":"`+incident.ID+`",
		"page_context":{"route":"/incidents/`+incident.ID+`","page_title":"故障详情","incident_id":"`+incident.ID+`"}
	}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start diagnose status = %d, body = %s", start.Code, start.Body.String())
	}
	if len(harness.agentClient.starts) != 1 {
		t.Fatalf("agent starts = %d, want 1", len(harness.agentClient.starts))
	}
	request := harness.agentClient.starts[0]
	if request.Scope == nil || request.Scope.TargetID != "tgt-business" ||
		request.Scope.IncidentID != incident.ID || request.Scope.Namespace != "middleware" {
		t.Fatalf("middleware incident scope was not resolved to cluster: %+v", request.Scope)
	}
	identity, err := harness.sessionSigner.Verify(request.MCPToken)
	if err != nil {
		t.Fatalf("verify MCP token: %v", err)
	}
	if identity.Scope.TargetID != "tgt-business" || identity.Scope.IncidentID != incident.ID {
		t.Fatalf("unexpected MCP token scope: %+v", identity.Scope)
	}
}

func TestMiddlewareTargetScopeResolvesToOwningCluster(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	middleware, err := harness.repo.CreateTarget(context.Background(), store.TargetInput{
		Name: "order-mysql", Kind: "middleware", Type: "mysql",
		Address: "mysql.middleware", Port: 3306, ClusterID: "tgt-business",
		SecretRef: &store.TargetSecretRef{
			Namespace: "middleware", Name: "middleware-credentials", Keys: []string{"mysql-password"},
		},
	})
	if err != nil {
		t.Fatalf("create middleware target: %v", err)
	}
	viewer := loginToken(t, harness.router, "viewer@example.invalid", "viewer-password")
	start := performRequest(harness.router, http.MethodPost, "/api/v1/runs", viewer, `{
		"mode":"chat",
		"prompt":"查看中间件状态",
		"scope":{"target_id":"`+middleware.ID+`","namespace":"middleware"}
	}`)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start chat status = %d, body = %s", start.Code, start.Body.String())
	}
	if len(harness.agentClient.starts) != 1 {
		t.Fatalf("agent starts = %d, want 1", len(harness.agentClient.starts))
	}
	scope := harness.agentClient.starts[0].Scope
	if scope == nil || scope.TargetID != "tgt-business" || scope.Namespace != "middleware" {
		t.Fatalf("middleware target was not resolved to cluster: %+v", scope)
	}
}
