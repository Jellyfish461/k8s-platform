package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/store"
)

type conversationRequest struct {
	Title       string             `json:"title"`
	Mode        string             `json:"mode"`
	PageContext *store.PageContext `json:"page_context"`
}

type createRunRequest struct {
	ConversationID string             `json:"conversation_id"`
	Mode           string             `json:"mode" binding:"required"`
	Prompt         string             `json:"prompt" binding:"required"`
	PageContext    *store.PageContext `json:"page_context"`
	IncidentID     string             `json:"incident_id"`
}

type eventEnvelope struct {
	RunID string          `json:"run_id"`
	Seq   int64           `json:"seq"`
	At    string          `json:"at"`
	Type  string          `json:"type"`
	Data  json.RawMessage `json:"data"`
}

type toolStartedData struct {
	ToolCallID       string          `json:"tool_call_id"`
	Tool             string          `json:"tool"`
	Params           json.RawMessage `json:"params"`
	Status           string          `json:"status"`
	Risk             string          `json:"risk"`
	RequiresApproval bool            `json:"requires_approval"`
}

type toolFinishedData struct {
	ToolCallID  string          `json:"tool_call_id"`
	Tool        string          `json:"tool"`
	Params      json.RawMessage `json:"params"`
	Status      string          `json:"status"`
	Summary     string          `json:"summary"`
	OperationID string          `json:"operation_id"`
	Error       string          `json:"error"`
}

type runCompletedData struct {
	Message *store.Message `json:"message"`
	Summary string         `json:"summary"`
}

type runAbortedData struct {
	Reason string `json:"reason"`
}

type runFailedData struct {
	Error     string `json:"error"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type agentEventEnvelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func (s *server) buildAgentRunContext(ctx context.Context, request createRunRequest) *agentclient.RunContext {
	runContext := &agentclient.RunContext{
		PageContext: request.PageContext,
	}

	targets, err := s.opts.Targets.List(ctx, store.TargetFilter{Page: 1, PageSize: 100})
	if err == nil {
		runContext.Targets = make([]string, 0, len(targets.Items))
		for _, target := range targets.Items {
			runContext.Targets = append(runContext.Targets, target.Name)
		}
	}

	incidents, err := s.repo.ListIncidents(ctx, store.IncidentFilter{Page: 1, PageSize: 100})
	if err == nil {
		namespaceSet := make(map[string]struct{}, len(incidents.Items))
		runContext.Namespaces = make([]string, 0)
		for _, incident := range incidents.Items {
			if incident.Namespace == "" {
				continue
			}
			if _, ok := namespaceSet[incident.Namespace]; ok {
				continue
			}
			namespaceSet[incident.Namespace] = struct{}{}
			runContext.Namespaces = append(runContext.Namespaces, incident.Namespace)
		}
	}

	incidentID := request.IncidentID
	if incidentID == "" && request.PageContext != nil {
		incidentID = request.PageContext.IncidentID
	}
	if incidentID != "" {
		detail, err := s.repo.GetIncident(ctx, incidentID)
		if err == nil {
			runContext.Incident = &agentclient.IncidentPrompt{
				ID:        detail.Incident.ID,
				Title:     detail.Incident.Title,
				Status:    detail.Incident.Status,
				Severity:  detail.Incident.Severity,
				Namespace: detail.Incident.Namespace,
				Workload:  detail.Incident.Workload,
				Node:      detail.Incident.Node,
				Summary:   detail.Incident.Summary,
			}
		}
	}
	return runContext
}

func (s *server) listConversations(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	page, pageSize := pagination(c)
	result, err := s.repo.ListConversations(c.Request.Context(), identity.UserID, page, pageSize)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取会话列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) createConversation(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request conversationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	if request.Mode == "" {
		request.Mode = "chat"
	}
	conversation, err := s.repo.CreateConversation(c.Request.Context(), store.ConversationInput{
		UserID:      identity.UserID,
		Title:       request.Title,
		Mode:        request.Mode,
		PageContext: request.PageContext,
	})
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "无法创建会话")
		return
	}
	c.JSON(http.StatusCreated, conversation)
}

func (s *server) getConversation(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	conversation, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, c.Param("conversationId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
		return
	}
	c.JSON(http.StatusOK, conversation)
}

func (s *server) listConversationMessages(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	conversationID := c.Param("conversationId")
	if _, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, conversationID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "会话不存在")
			return
		}
		writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
		return
	}
	page, pageSize := pagination(c)
	result, err := s.repo.ListMessages(c.Request.Context(), identity.UserID, conversationID, page, pageSize)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取会话消息失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) startAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request createRunRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	request.Mode = strings.TrimSpace(request.Mode)
	request.Prompt = strings.TrimSpace(request.Prompt)
	request.IncidentID = strings.TrimSpace(request.IncidentID)
	if request.Mode != "chat" && request.Mode != "diagnose" {
		writeError(c, http.StatusBadRequest, "invalid_request", "mode 只能是 chat 或 diagnose")
		return
	}
	if request.Mode == "diagnose" && request.IncidentID == "" {
		writeError(c, http.StatusBadRequest, "incident_required", "diagnose 模式必须关联故障")
		return
	}

	conversationID := strings.TrimSpace(request.ConversationID)
	if conversationID == "" {
		conversation, err := s.repo.CreateConversation(c.Request.Context(), store.ConversationInput{
			UserID:      identity.UserID,
			Title:       truncateTitle(request.Prompt),
			Mode:        request.Mode,
			PageContext: request.PageContext,
		})
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "无法创建会话")
			return
		}
		conversationID = conversation.ID
	} else if _, err := s.repo.GetConversation(c.Request.Context(), identity.UserID, conversationID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusNotFound, "not_found", "会话不存在")
			return
		}
		writeError(c, http.StatusInternalServerError, "read_failed", "读取会话失败")
		return
	}

	run, err := s.repo.CreateAgentRun(c.Request.Context(), conversationID, identity.UserID, request.Mode, request.Prompt)
	if errors.Is(err, store.ErrConflict) {
		writeError(c, http.StatusConflict, "concurrency_limit", "当前 Agent 运行数已满")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "run_failed", "创建 Agent 运行失败")
		return
	}

	if _, err := s.repo.AppendMessage(c.Request.Context(), store.MessageInput{
		ConversationID: conversationID,
		RunID:          run.ID,
		Role:           "user",
		Content:        request.Prompt,
		Status:         "complete",
	}); err != nil {
		_, _ = s.repo.FinishAgentRun(c.Request.Context(), run.ID, "failed", "persist_message_failed", "")
		writeError(c, http.StatusInternalServerError, "run_failed", "保存消息失败")
		return
	}
	s.persistAndPublish(c.Request.Context(), run.ID, "run.status", mustJSON(map[string]any{"status": "running"}))

	history, _ := s.repo.ListConversationHistory(c.Request.Context(), conversationID, 40)
	previous := make([]agentclient.PreviousTurn, 0, len(history))
	for _, message := range history {
		if message.RunID != run.ID && (message.Role == "user" || message.Role == "assistant") {
			previous = append(previous, agentclient.PreviousTurn{Role: message.Role, Content: message.Content})
		}
	}
	sessionToken, _, tokenErr := s.opts.SessionSigner.Sign(auth.SessionIdentity{
		ConversationID: conversationID,
		UserID:         identity.UserID,
		Mode:           auth.SessionMode(request.Mode),
	})
	if tokenErr != nil {
		_, _ = s.repo.FinishAgentRun(c.Request.Context(), run.ID, "failed", "session_token_failed", "")
		writeError(c, http.StatusInternalServerError, "token_failed", "会话凭据签发失败")
		return
	}

	agentRequest := agentclient.RunRequest{
		RunID:          run.ID,
		ConversationID: conversationID,
		Mode:           request.Mode,
		Prompt:         request.Prompt,
		UserID:         identity.UserID,
		UserRole:       string(identity.Role),
		IncidentID:     request.IncidentID,
		PageContext:    request.PageContext,
		Context:        s.buildAgentRunContext(context.Background(), request),
		MCPToken:       sessionToken,
		Previous:       previous,
	}
	if err := s.opts.AgentClient.StartRun(c.Request.Context(), agentRequest); err != nil {
		_, _ = s.repo.FinishAgentRun(c.Request.Context(), run.ID, "failed", err.Error(), "")
		s.persistAndPublish(c.Request.Context(), run.ID, "run.failed", mustJSON(runFailedData{Error: err.Error()}))
		writeError(c, http.StatusBadGateway, "agent_unavailable", "Agent 服务暂不可用")
		return
	}
	go s.followAgentRun(run.ID)
	c.JSON(http.StatusAccepted, run)
}

func (s *server) getAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, c.Param("runId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取运行失败")
		return
	}
	c.JSON(http.StatusOK, run)
}

func (s *server) abortAgentRun(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	runID := c.Param("runId")
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, runID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "abort_failed", "中止运行失败")
		return
	}
	if run.Status != "running" {
		writeError(c, http.StatusConflict, "invalid_state", "运行已结束")
		return
	}
	if err := s.opts.AgentClient.AbortRun(c.Request.Context(), runID); err != nil {
		writeError(c, http.StatusBadGateway, "agent_unavailable", "Agent 服务暂不可用")
		return
	}
	c.JSON(http.StatusAccepted, run)
}

func (s *server) followAgentRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	stream, err := s.opts.AgentClient.StreamEvents(ctx, runID, "")
	if err != nil {
		s.finishFromPlatform(ctx, runID, "failed", err.Error(), "")
		return
	}
	defer func() { _ = stream.Close() }()
	defer cancel()

	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	eventType := ""
	var data strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if eventType != "" && data.Len() > 0 {
				payload := []byte(data.String())
				var envelope agentEventEnvelope
				if json.Unmarshal(payload, &envelope) == nil && envelope.Type != "" {
					eventType = envelope.Type
					payload = envelope.Data
				}
				s.handleAgentEvent(ctx, runID, eventType, payload)
			}
			eventType = ""
			data.Reset()
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if eventType != "" && data.Len() > 0 {
		payload := []byte(data.String())
		var envelope agentEventEnvelope
		if json.Unmarshal(payload, &envelope) == nil && envelope.Type != "" {
			eventType = envelope.Type
			payload = envelope.Data
		}
		s.handleAgentEvent(ctx, runID, eventType, payload)
	}
	if err := scanner.Err(); err != nil {
		s.finishFromPlatform(ctx, runID, "failed", err.Error(), "")
		return
	}
	run, getErr := s.repo.GetAgentRunInternal(context.Background(), runID)
	if getErr == nil && run.Status == "running" {
		s.finishFromPlatform(context.Background(), runID, "failed", "agent event stream ended", "")
	}
}

func (s *server) handleAgentEvent(ctx context.Context, runID, eventType string, data []byte) {
	switch eventType {
	case "message.delta":
		s.persistAndPublish(ctx, runID, eventType, data)
		return
	case "tool.started":
		var payload toolStartedData
		var params map[string]any
		if json.Unmarshal(data, &payload) == nil {
			_ = s.repo.IncrementRunToolCalls(ctx, runID)
			_ = json.Unmarshal(payload.Params, &params)
			if params == nil {
				params = map[string]any{}
			}
			rawParams, _ := json.Marshal(params)
			_, _ = s.repo.UpsertToolCard(ctx, runID, store.ToolCall{
				ID:               payload.ToolCallID,
				Tool:             strings.TrimPrefix(payload.Tool, "mcp__platform__"),
				Args:             rawParams,
				Status:           payload.Status,
				Risk:             payload.Risk,
				RequiresApproval: payload.RequiresApproval,
			})
		}
	case "tool.finished":
		var payload toolFinishedData
		if err := json.Unmarshal(data, &payload); err == nil {
			var params map[string]any
			_ = json.Unmarshal(payload.Params, &params)
			toolCall := store.ToolCall{
				ID:            payload.ToolCallID,
				OperationID:   payload.OperationID,
				Tool:          strings.TrimPrefix(payload.Tool, "mcp__platform__"),
				Status:        payload.Status,
				ResultSummary: payload.Summary,
				Error:         payload.Error,
			}
			if params == nil {
				params = map[string]any{}
			}
			rawParams, _ := json.Marshal(params)
			toolCall.Args = rawParams
			_, _ = s.repo.UpsertToolCard(ctx, runID, toolCall)
		}
	case "run.completed":
		var payload runCompletedData
		if err := json.Unmarshal(data, &payload); err == nil {
			run, _ := s.repo.GetAgentRunInternal(context.Background(), runID)
			content := payload.Summary
			message := payload.Message
			if message == nil {
				message = &store.Message{Role: "assistant", Content: content, Status: "complete"}
			}
			_, _ = s.repo.AppendMessage(ctx, store.MessageInput{
				ConversationID: run.ConversationID,
				RunID:          runID,
				Role:           message.Role,
				Content:        message.Content,
				Status:         "complete",
			})
			_, _ = s.repo.FinishAgentRun(ctx, runID, "completed", "", "")
			s.persistAndPublish(ctx, runID, eventType, data)
			return
		}
	case "run.aborted":
		var payload runAbortedData
		if err := json.Unmarshal(data, &payload); err == nil {
			run, _ := s.repo.GetAgentRunInternal(context.Background(), runID)
			_, _ = s.repo.AppendMessage(ctx, store.MessageInput{
				ConversationID: run.ConversationID,
				RunID:          runID,
				Role:           "assistant",
				Content:        payload.Reason,
				Status:         "complete",
			})
			_, _ = s.repo.FinishAgentRun(ctx, runID, "aborted", "", payload.Reason)
			s.persistAndPublish(ctx, runID, eventType, data)
			return
		}
	case "run.failed":
		var payload runFailedData
		if err := json.Unmarshal(data, &payload); err == nil {
			message := payload.Error
			if message == "" {
				message = payload.Message
			}
			s.finishFromPlatform(ctx, runID, "failed", message, "")
		}
	}
	if !strings.HasPrefix(eventType, "run.") {
		s.persistAndPublish(ctx, runID, eventType, data)
	}
}

func (s *server) finishFromPlatform(ctx context.Context, runID, status, errorMessage, reason string) {
	if _, err := s.repo.FinishAgentRun(ctx, runID, status, errorMessage, reason); err != nil {
		return
	}
	var eventType string
	var payload any
	switch status {
	case "completed":
		eventType = "run.completed"
		payload = runCompletedData{Summary: errorMessage}
	case "aborted":
		eventType = "run.aborted"
		payload = runAbortedData{Reason: reason}
	default:
		eventType = "run.failed"
		payload = runFailedData{Error: errorMessage}
	}
	s.persistAndPublish(ctx, runID, eventType, mustJSON(payload))
}

func (s *server) persistAndPublish(ctx context.Context, runID, eventType string, data []byte) {
	event, err := s.repo.AppendRunEvent(ctx, runID, eventType, data)
	if err != nil {
		return
	}
	s.publishRunEvent(event)
}

func (s *server) streamAgentRunEvents(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	run, err := s.repo.GetAgentRun(c.Request.Context(), identity.UserID, c.Param("runId"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "运行不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取运行失败")
		return
	}

	afterSeq := int64(-1)
	if raw := c.GetHeader("Last-Event-ID"); raw != "" {
		afterSeq, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", "Last-Event-ID 无效")
			return
		}
	}

	flusher, canFlush := c.Writer.(http.Flusher)
	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	if canFlush {
		flusher.Flush()
	}

	events := s.subscribeRun(run.ID)
	defer s.unsubscribeRun(run.ID, events)
	persisted, err := s.repo.ListRunEventsAfter(c.Request.Context(), run.ID, afterSeq)
	if err != nil {
		return
	}
	lastSeq := afterSeq
	for _, event := range persisted {
		writeSSEEvent(c.Writer, flusher, event)
		lastSeq = event.Seq
	}
	if run.Status != "running" {
		return
	}

	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-keepAlive.C:
			_, _ = fmt.Fprint(c.Writer, ": keepalive\n\n")
			if canFlush {
				flusher.Flush()
			}
		case event := <-events:
			if event.Seq <= lastSeq {
				continue
			}
			writeSSEEvent(c.Writer, flusher, event)
			lastSeq = event.Seq
			if strings.HasPrefix(event.Type, "run.") || event.Type == "diagnosis.completed" {
				return
			}
		}
	}
}

func writeSSEEvent(writer io.Writer, flusher http.Flusher, event store.StoredRunEvent) {
	envelope := eventEnvelope{
		RunID: event.RunID,
		Seq:   event.Seq,
		At:    event.At.UTC().Format(time.RFC3339Nano),
		Type:  event.Type,
		Data:  event.Payload,
	}
	payload, _ := json.Marshal(envelope)
	_, _ = fmt.Fprintf(writer, "id: %d\nevent: %s\ndata: %s\n\n", event.Seq, event.Type, payload)
	if flusher != nil {
		flusher.Flush()
	}
}

func (s *server) publishRunEvent(event store.StoredRunEvent) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	for subscriber := range s.runSubscribers[event.RunID] {
		select {
		case subscriber <- event:
		default:
		}
	}
}

func (s *server) subscribeRun(runID string) <-chan store.StoredRunEvent {
	events := make(chan store.StoredRunEvent, 128)
	s.runMu.Lock()
	if s.runSubscribers == nil {
		s.runSubscribers = map[string]map[chan store.StoredRunEvent]struct{}{}
	}
	if s.runSubscribers[runID] == nil {
		s.runSubscribers[runID] = map[chan store.StoredRunEvent]struct{}{}
	}
	s.runSubscribers[runID][events] = struct{}{}
	s.runMu.Unlock()
	return events
}

func (s *server) unsubscribeRun(runID string, events <-chan store.StoredRunEvent) {
	s.runMu.Lock()
	if subscribers := s.runSubscribers[runID]; subscribers != nil {
		for subscriber := range subscribers {
			if subscriber == events {
				delete(subscribers, subscriber)
			}
		}
		if len(subscribers) == 0 {
			delete(s.runSubscribers, runID)
		}
	}
	s.runMu.Unlock()
}

func truncateTitle(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if len(prompt) <= 80 {
		return prompt
	}
	return prompt[:80]
}

func mustJSON(value any) []byte {
	payload, _ := json.Marshal(value)
	return payload
}
