package api

import (
	"context"
	"encoding/json"
	"fmt"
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
	if conversation.ID == "" || conversation.Mode != "chat" || conversation.UserID != "viewer-1" {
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

func TestAgentRunPersistsEventsMessagesAndReplaysSSE(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	incidentStatus := "diagnosed"
	harness.repo.incidents = append(harness.repo.incidents, store.Incident{
		ID:        "inc-context",
		Title:     "checkout-api CrashLoopBackOff",
		Status:    incidentStatus,
		Severity:  "critical",
		Namespace: "business",
		Workload:  "checkout-api",
		Summary:   "Pod 反复重启，最近事件为 Back-off restarting failed container。",
	})
	harness.agentClient.stream = strings.Join([]string{
		`event: tool.started`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__list_incidents","params":{"status":"open"},"status":"running","risk":"read","requires_approval":false}`,
		``,
		`event: tool.finished`,
		`data: {"tool_call_id":"tc-1","tool":"mcp__platform__list_incidents","params":{"status":"open"},"status":"executed","summary":"返回 2 个故障"}`,
		``,
		`event: message.delta`,
		`data: {"message_id":"run-assistant","delta":"当前"}`,
		``,
		`event: run.completed`,
		`data: {"message":{"role":"assistant","content":"当前有两个故障。","status":"complete"},"summary":"当前有两个故障。"}`,
		``,
	}, "\n")

	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	start := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"现在有什么故障？","incident_id":"inc-context","page_context":{"route":"/incidents/inc-context","page_title":"故障详情","incident_id":"inc-context","summary":"当前故障详情"}}`)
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
	sessionIdentity, err := harness.sessionSigner.Verify(agentRequest.MCPToken)
	if err != nil {
		t.Fatalf("verify MCP token: %v", err)
	}
	if sessionIdentity.UserID != "viewer-1" || sessionIdentity.Mode != auth.SessionModeChat || sessionIdentity.ConversationID == "" {
		t.Fatalf("unexpected MCP token identity: %+v", sessionIdentity)
	}
	if agentRequest.Context == nil || len(agentRequest.Context.Targets) != 1 || agentRequest.Context.Targets[0] != "business" {
		t.Fatalf("unexpected target context: %+v", agentRequest.Context)
	}
	if len(agentRequest.Context.Namespaces) != 1 || agentRequest.Context.Namespaces[0] != "business" {
		t.Fatalf("unexpected namespace context: %+v", agentRequest.Context)
	}
	if agentRequest.Context.Incident == nil || agentRequest.Context.Incident.ID != "inc-context" || agentRequest.Context.Incident.Summary == "" {
		t.Fatalf("unexpected incident context: %+v", agentRequest.Context.Incident)
	}

	waitFor(t, time.Second, func() bool {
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

func TestAgentRunRejectsFifthConcurrentRun(t *testing.T) {
	harness := newTestHarness(t, time.Hour, time.Now().UTC())
	router := harness.router
	token := loginToken(t, router, "viewer@example.invalid", "viewer-password")
	created := performRequest(router, http.MethodPost, "/api/v1/conversations", token, `{"mode":"chat"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create conversation status = %d, body = %s", created.Code, created.Body.String())
	}
	var conversation store.Conversation
	if err := json.Unmarshal(created.Body.Bytes(), &conversation); err != nil {
		t.Fatalf("decode conversation: %v", err)
	}
	now := time.Now().UTC()
	for index := range 4 {
		harness.repo.runs[fmt.Sprintf("other-run-%d", index)] = store.AgentRun{
			ID:             fmt.Sprintf("other-run-%d", index),
			ConversationID: conversation.ID,
			Mode:           "chat",
			Status:         "running",
			CreatedAt:      now,
			StartedAt:      &now,
		}
	}

	response := performRequest(router, http.MethodPost, "/api/v1/runs", token, `{"mode":"chat","prompt":"第五个运行"}`)
	if response.Code != http.StatusConflict {
		t.Fatalf("fifth run status = %d, body = %s", response.Code, response.Body.String())
	}
}
