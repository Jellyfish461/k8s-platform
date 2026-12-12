package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/incidents"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
)

const latestProtocolVersion = "2025-06-18"

var supportedProtocolVersions = map[string]struct{}{
	"2025-06-18": {},
	"2025-03-26": {},
	"2024-11-05": {},
}

type Repository interface {
	ListIncidents(ctx context.Context, filter store.IncidentFilter) (store.IncidentPage, error)
	GetIncident(ctx context.Context, id string) (store.IncidentDetail, error)
	ListEvents(ctx context.Context, filter store.EventFilter) (store.EventPage, error)
	ListInspectionReports(ctx context.Context, filter store.InspectionReportFilter) (store.InspectionReportPage, error)
	GetInspectionReport(ctx context.Context, id string) (store.InspectionReportDetail, error)
	SearchKnowledge(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
	CreateOperation(ctx context.Context, input store.OperationInput) (store.Operation, error)
	CompleteOperation(ctx context.Context, id, status, result string) (store.Operation, error)
	GetOperation(ctx context.Context, id string) (store.Operation, error)
	GetAutoExecution(ctx context.Context) (store.AutoExecution, error)
	TransitionOperation(ctx context.Context, id, from, to string, result *string, structuredResult *store.OperationResult) (store.Operation, error)
	SetOperationResult(ctx context.Context, id, status string, result store.OperationResult) (store.Operation, error)
}

type Options struct {
	Version       string
	InternalToken string
	SessionSigner *auth.SessionSigner
	Observability *obs.Service
	Targets       TargetProvider
	TargetStatus  TargetStatusProvider
	Resources     ResourceProvider
	Knowledge     KnowledgeSearcher
	Executor      kube.OperationExecutor
	Logger        *slog.Logger
	RateLimitRPM  int
	RateLimiter   RateLimiter
}

type TargetProvider interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
}

type TargetStatusProvider interface {
	Status(ctx context.Context, id string) (store.TargetStatus, error)
}

type ResourceProvider interface {
	GetResource(ctx context.Context, kubeconfigPath, namespace, kind, name string) (kube.ResourceResult, error)
	DescribeResource(ctx context.Context, kubeconfigPath, namespace, kind, name string) (kube.ResourceDescription, error)
}

type KnowledgeSearcher interface {
	Search(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
}

type Server struct {
	repo Repository
	opts Options
	log  *slog.Logger
}

func NewServer(repo Repository, opts Options) http.Handler {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.RateLimitRPM <= 0 {
		opts.RateLimitRPM = 60
	}
	if opts.RateLimiter == nil {
		opts.RateLimiter = newLocalRateLimiter()
	}
	s := &Server{repo: repo, opts: opts, log: opts.Logger}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.Handle("/mcp", s.cors(s.authenticate(http.HandlerFunc(s.handleMCP))))
	mux.Handle("/internal/operations/", s.authenticate(http.HandlerFunc(s.handleInternalExecute)))
	return mux
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "mcp-server",
		"version": s.opts.Version,
	})
}

type principal struct {
	Initiator      string
	Mode           auth.SessionMode
	ConversationID string
}

type principalContextKey struct{}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			abortUnauthorized(w)
			return
		}

		var current principal
		switch {
		case auth.MatchInternalToken(s.opts.InternalToken, token):
			current = principal{Initiator: "system", Mode: auth.SessionModeChat}
		case s.opts.SessionSigner != nil:
			identity, err := s.opts.SessionSigner.Verify(token)
			if err != nil {
				abortUnauthorized(w)
				return
			}
			current = principal{
				Initiator:      "agent:" + identity.ConversationID,
				Mode:           identity.Mode,
				ConversationID: identity.ConversationID,
			}
		default:
			abortUnauthorized(w)
			return
		}

		ctx := context.WithValue(r.Context(), principalContextKey{}, current)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id, Mcp-Protocol-Version")
		w.Header().Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r)
	case http.MethodGet:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "SSE stream is not enabled; use POST", http.StatusMethodNotAllowed)
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeRPCError(w, nil, -32700, "无法读取请求")
		return
	}

	var request rpcRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writeRPCError(w, nil, -32700, "JSON-RPC 解析失败")
		return
	}
	if request.JSONRPC != "2.0" || request.Method == "" {
		writeRPCError(w, request.ID, -32600, "无效的 JSON-RPC 请求")
		return
	}

	notification := len(request.ID) == 0 || string(request.ID) == "null"
	switch request.Method {
	case "initialize":
		s.handleInitialize(w, request, notification)
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		if notification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCResult(w, request.ID, map[string]any{})
	case "tools/list":
		if notification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		current, _ := r.Context().Value(principalContextKey{}).(principal)
		writeRPCResult(w, request.ID, map[string]any{"tools": toolsForMode(current.Mode)})
	case "tools/call":
		if notification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		current, _ := r.Context().Value(principalContextKey{}).(principal)
		if allowed, retryAfter := s.allowToolCall(r.Context(), current); !allowed {
			s.rejectRateLimited(w, request.ID, retryAfter)
			return
		}
		s.handleToolCall(w, r, request)
		return
	default:
		if notification {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCError(w, request.ID, -32601, "未知方法")
	}
}

func (s *Server) handleInitialize(w http.ResponseWriter, request rpcRequest, notification bool) {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(request.Params, &params)
	version := params.ProtocolVersion
	if _, ok := supportedProtocolVersions[version]; !ok {
		version = latestProtocolVersion
	}

	w.Header().Set("Mcp-Session-Id", sessionID())
	w.Header().Set("Mcp-Protocol-Version", version)
	if notification {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPCResult(w, request.ID, map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    "k8s-platform-mcp-server",
			"version": s.opts.Version,
		},
		"instructions": "KubeSignal 只读工具面。所有调用都会写入操作审计。",
	})
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError"`
}

func (s *Server) handleToolCall(w http.ResponseWriter, r *http.Request, request rpcRequest) {
	var params toolCallParams
	if err := json.Unmarshal(request.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
		writeRPCError(w, request.ID, -32602, "tools/call 参数无效")
		return
	}
	arguments := params.Arguments
	if len(arguments) == 0 || string(arguments) == "null" {
		arguments = json.RawMessage(`{}`)
	}

	current, _ := r.Context().Value(principalContextKey{}).(principal)
	if operations.IsWriteTool(params.Name) {
		s.handleWriteToolCall(w, r, request.ID, current, params.Name, arguments)
		return
	}
	incidentID := incidentIDFromArguments(params.Name, arguments)
	operation, err := s.repo.CreateOperation(r.Context(), store.OperationInput{
		Tool:       params.Name,
		Params:     arguments,
		Target:     json.RawMessage(`{}`),
		Initiator:  current.Initiator,
		IncidentID: incidentID,
		Status:     operations.StatusExecuting,
	})
	if err != nil {
		s.log.Error("record MCP operation", "tool", params.Name, "error", err)
		writeRPCError(w, request.ID, -32603, "无法记录操作审计")
		return
	}

	result, summary := s.executeTool(r.Context(), current, params.Name, arguments, operation.ID)
	status := operations.StatusSucceeded
	if result.IsError {
		status = operations.StatusFailed
	}
	result = attachOperationID(result, operation.ID)
	if _, err := s.repo.CompleteOperation(r.Context(), operation.ID, status, truncate(summary, 500)); err != nil {
		s.log.Error("complete MCP operation", "tool", params.Name, "operation", operation.ID, "error", err)
		writeRPCError(w, request.ID, -32603, "工具已执行，但操作审计结果写入失败")
		return
	}

	writeRPCResult(w, request.ID, result)
}

func (s *Server) executeTool(ctx context.Context, current principal, name string, arguments json.RawMessage, operationID string) (toolResult, string) {
	switch name {
	case "get_operation":
		var args struct {
			OperationID string `json:"operation_id"`
		}
		if err := json.Unmarshal(arguments, &args); err != nil || strings.TrimSpace(args.OperationID) == "" {
			return toolError("operation_id 必填"), "operation_id 必填"
		}
		operation, err := s.repo.GetOperation(ctx, strings.TrimSpace(args.OperationID))
		if errors.Is(err, store.ErrNotFound) {
			return toolError("操作不存在"), "操作不存在"
		}
		if err != nil {
			return toolError("读取操作失败"), "读取操作失败"
		}
		return toolSuccess(operation), fmt.Sprintf("操作 %s 状态为 %s", operation.ID, operation.Status)
	case "list_incidents":
		page, err := s.listIncidents(ctx, arguments)
		if err != nil {
			return toolError(err.Error()), err.Error()
		}
		return toolSuccess(page), fmt.Sprintf("返回 %d 个故障（共 %d 个）", len(page.Items), page.Total)
	case "get_incident":
		var args struct {
			IncidentID string `json:"incident_id"`
		}
		if err := json.Unmarshal(arguments, &args); err != nil {
			return toolError("参数格式不正确"), "参数格式不正确"
		}
		args.IncidentID = strings.TrimSpace(args.IncidentID)
		if args.IncidentID == "" {
			return toolError("incident_id 必填"), "incident_id 必填"
		}
		detail, err := s.repo.GetIncident(ctx, args.IncidentID)
		if errors.Is(err, store.ErrNotFound) {
			return toolError("故障不存在"), "故障不存在"
		}
		if err != nil {
			return toolError("读取故障失败"), "读取故障失败"
		}
		return toolSuccess(detail), fmt.Sprintf(
			"故障 %s：%d 条信号，%d 条操作",
			detail.Incident.ID,
			len(detail.Signals),
			len(detail.Operations),
		)
	case "get_events":
		page, err := s.getEvents(ctx, arguments)
		if err != nil {
			return toolError(err.Error()), err.Error()
		}
		return toolSuccess(page), fmt.Sprintf("返回 %d 条 Kubernetes 事件（共 %d 条）", len(page.Items), page.Total)
	case "search_knowledge":
		var args struct {
			Query          string `json:"q"`
			Type           string `json:"type"`
			Tag            string `json:"tag"`
			MiddlewareType string `json:"middleware_type"`
			IncidentRef    string `json:"incident_ref"`
			Page           int    `json:"page"`
			PageSize       int    `json:"page_size"`
		}
		if err := json.Unmarshal(arguments, &args); err != nil {
			return toolError("参数格式不正确"), "参数格式不正确"
		}
		args.Query = strings.TrimSpace(args.Query)
		if args.Query == "" {
			return toolError("q 必填"), "q 必填"
		}
		if args.Page < 1 {
			args.Page = 1
		}
		if args.PageSize < 1 {
			args.PageSize = 20
		}
		if args.PageSize > 100 {
			args.PageSize = 100
		}
		if s.opts.Knowledge == nil {
			return toolError("知识检索服务未配置"), "知识检索服务未配置"
		}
		page, err := s.opts.Knowledge.Search(ctx, store.KnowledgeFilter{
			Query:          args.Query,
			Type:           args.Type,
			Tag:            args.Tag,
			MiddlewareType: args.MiddlewareType,
			IncidentRef:    args.IncidentRef,
			Status:         "published",
			Role:           "system",
			Page:           args.Page,
			PageSize:       args.PageSize,
		})
		if err != nil {
			return toolError("知识检索失败"), "知识检索失败"
		}
		return toolSuccess(page), fmt.Sprintf("返回 %d 个知识条目", len(page.Items))
	case "list_inspection_reports":
		page, summary, err := s.listInspectionReports(ctx, arguments)
		if err != nil {
			return toolError(err.Error()), summary
		}
		return toolSuccess(page), summary
	case "query_metrics":
		result, summary, err := s.queryMetrics(ctx, arguments)
		if err != nil {
			return observabilityToolError(err), summary
		}
		return toolSuccess(result), summary
	case "query_logs":
		result, summary, err := s.queryLogs(ctx, arguments)
		if err != nil {
			return observabilityToolError(err), summary
		}
		return toolSuccess(result), summary
	case "get_target_status":
		if s.opts.TargetStatus == nil {
			return toolError("目标状态服务未配置"), "目标状态服务未配置"
		}
		status, summary, err := s.targetStatus(ctx, arguments)
		if err != nil {
			return toolError(err.Error()), summary
		}
		return toolSuccess(status), summary
	case "get_resource", "describe_resource":
		if s.opts.Targets == nil || s.opts.Resources == nil {
			return toolError("集群资源查询服务未配置"), "集群资源查询服务未配置"
		}
		result, summary, err := s.readClusterResource(ctx, name, arguments)
		if err != nil {
			return toolError(err.Error()), summary
		}
		result.OperationID = operationID
		return toolSuccess(result), summary
	default:
		message := "未知工具 " + name
		return toolError(message), message
	}
}

func (s *Server) targetStatus(ctx context.Context, arguments json.RawMessage) (store.TargetStatus, string, error) {
	var args struct {
		TargetID string `json:"target_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return store.TargetStatus{}, "参数格式不正确", fmt.Errorf("参数格式不正确")
	}
	args.TargetID = strings.TrimSpace(args.TargetID)
	if args.TargetID == "" {
		return store.TargetStatus{}, "target_id 必填", fmt.Errorf("target_id 必填")
	}
	status, err := s.opts.TargetStatus.Status(ctx, args.TargetID)
	if errors.Is(err, store.ErrNotFound) {
		return store.TargetStatus{}, "目标不存在", fmt.Errorf("目标不存在")
	}
	if err != nil {
		return store.TargetStatus{}, "读取目标状态失败", fmt.Errorf("读取目标状态失败")
	}
	summary := fmt.Sprintf("目标 %s 状态为 %s，包含 %d 项检查", status.TargetID, status.Status, len(status.Checks))
	return status, summary, nil
}

func (s *Server) listIncidents(ctx context.Context, arguments json.RawMessage) (store.IncidentPage, error) {
	var args struct {
		Page      int      `json:"page"`
		PageSize  int      `json:"page_size"`
		Status    []string `json:"status"`
		Severity  []string `json:"severity"`
		Namespace []string `json:"namespace"`
		From      string   `json:"from"`
		To        string   `json:"to"`
		Query     string   `json:"q"`
		Sort      string   `json:"sort"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return store.IncidentPage{}, fmt.Errorf("参数格式不正确")
	}
	from, err := parseTime(args.From)
	if err != nil {
		return store.IncidentPage{}, fmt.Errorf("from 必须是 RFC3339 时间")
	}
	to, err := parseTime(args.To)
	if err != nil {
		return store.IncidentPage{}, fmt.Errorf("to 必须是 RFC3339 时间")
	}
	return s.repo.ListIncidents(ctx, store.IncidentFilter{
		Page:       args.Page,
		PageSize:   args.PageSize,
		From:       from,
		To:         to,
		Statuses:   args.Status,
		Severities: args.Severity,
		Namespaces: args.Namespace,
		Query:      strings.TrimSpace(args.Query),
		Sort:       strings.TrimSpace(args.Sort),
	})
}

func (s *Server) getEvents(ctx context.Context, arguments json.RawMessage) (store.EventPage, error) {
	var args struct {
		Namespace string `json:"namespace"`
		Pod       string `json:"pod"`
		From      string `json:"from"`
		To        string `json:"to"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return store.EventPage{}, fmt.Errorf("参数格式不正确")
	}
	from, err := parseTime(args.From)
	if err != nil {
		return store.EventPage{}, fmt.Errorf("from 必须是 RFC3339 时间")
	}
	to, err := parseTime(args.To)
	if err != nil {
		return store.EventPage{}, fmt.Errorf("to 必须是 RFC3339 时间")
	}
	if from != nil && to != nil && from.After(*to) {
		return store.EventPage{}, fmt.Errorf("from 不能晚于 to")
	}
	return s.repo.ListEvents(ctx, store.EventFilter{
		Namespace: strings.TrimSpace(args.Namespace),
		Pod:       strings.TrimSpace(args.Pod),
		From:      from,
		To:        to,
		Limit:     args.Limit,
	})
}

func (s *Server) listInspectionReports(ctx context.Context, arguments json.RawMessage) (store.InspectionReportPage, string, error) {
	var args struct {
		Page     int      `json:"page"`
		PageSize int      `json:"page_size"`
		TargetID string   `json:"target_id"`
		Status   []string `json:"status"`
		From     string   `json:"from"`
		To       string   `json:"to"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return store.InspectionReportPage{}, "参数格式不正确", fmt.Errorf("参数格式不正确")
	}
	from, err := parseTime(args.From)
	if err != nil {
		return store.InspectionReportPage{}, "from 必须是 RFC3339 时间", fmt.Errorf("from 必须是 RFC3339 时间")
	}
	to, err := parseTime(args.To)
	if err != nil {
		return store.InspectionReportPage{}, "to 必须是 RFC3339 时间", fmt.Errorf("to 必须是 RFC3339 时间")
	}
	page, err := s.repo.ListInspectionReports(ctx, store.InspectionReportFilter{
		Page:     args.Page,
		PageSize: args.PageSize,
		TargetID: strings.TrimSpace(args.TargetID),
		Statuses: args.Status,
		From:     from,
		To:       to,
	})
	if err != nil {
		return store.InspectionReportPage{}, "读取巡检报告失败", fmt.Errorf("读取巡检报告失败")
	}
	return page, fmt.Sprintf("返回 %d 份巡检报告（共 %d 份）", len(page.Items), page.Total), nil
}

func (s *Server) queryMetrics(ctx context.Context, arguments json.RawMessage) (obs.MetricsResult, string, error) {
	if s.opts.Observability == nil {
		return obs.MetricsResult{}, "可观测查询服务未配置", obs.Unavailable("可观测查询服务未配置")
	}
	var args struct {
		Query    string `json:"query"`
		Start    string `json:"start"`
		End      string `json:"end"`
		Step     string `json:"step"`
		TargetID string `json:"target_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		err := obs.InvalidQuery("参数格式不正确")
		return obs.MetricsResult{}, err.Error(), err
	}
	start, err := parseTime(args.Start)
	if err != nil || start == nil {
		err := obs.InvalidQuery("start 必须是 RFC3339 时间")
		return obs.MetricsResult{}, err.Error(), err
	}
	end, err := parseTime(args.End)
	if err != nil || end == nil {
		err := obs.InvalidQuery("end 必须是 RFC3339 时间")
		return obs.MetricsResult{}, err.Error(), err
	}
	step, err := time.ParseDuration(args.Step)
	if err != nil {
		err := obs.InvalidQuery("step 必须是 duration，例如 30s 或 1m")
		return obs.MetricsResult{}, err.Error(), err
	}
	result, err := s.opts.Observability.QueryMetrics(ctx, args.TargetID, args.Query, *start, *end, step)
	if err != nil {
		return obs.MetricsResult{}, observabilitySummary(err), err
	}
	return result, fmt.Sprintf(
		"返回 %d 个指标序列（from %s 到 %s，step %s）",
		len(result.Series),
		result.From.Format(time.RFC3339),
		result.To.Format(time.RFC3339),
		result.Step,
	), nil
}

func (s *Server) queryLogs(ctx context.Context, arguments json.RawMessage) (obs.LogsResult, string, error) {
	if s.opts.Observability == nil {
		return obs.LogsResult{}, "可观测查询服务未配置", obs.Unavailable("可观测查询服务未配置")
	}
	var args struct {
		Query     string `json:"query"`
		Namespace string `json:"namespace"`
		Pod       string `json:"pod"`
		Container string `json:"container"`
		From      string `json:"from"`
		To        string `json:"to"`
		Limit     int    `json:"limit"`
		TargetID  string `json:"target_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		err := obs.InvalidQuery("参数格式不正确")
		return obs.LogsResult{}, err.Error(), err
	}
	from, err := parseTime(args.From)
	if err != nil || from == nil {
		err := obs.InvalidQuery("from 必须是 RFC3339 时间")
		return obs.LogsResult{}, err.Error(), err
	}
	to, err := parseTime(args.To)
	if err != nil || to == nil {
		err := obs.InvalidQuery("to 必须是 RFC3339 时间")
		return obs.LogsResult{}, err.Error(), err
	}
	result, err := s.opts.Observability.QueryLogs(
		ctx,
		args.TargetID,
		args.Query,
		*from,
		*to,
		args.Limit,
		args.Namespace,
		args.Pod,
		args.Container,
	)
	if err != nil {
		return obs.LogsResult{}, observabilitySummary(err), err
	}
	summary := fmt.Sprintf("返回 %d 条日志", len(result.Entries))
	if result.Truncated {
		summary += "（已截断）"
	}
	return result, summary, nil
}

type auditedResourceResult struct {
	OperationID string `json:"operation_id"`
	Data        any    `json:"data"`
}

func (s *Server) readClusterResource(ctx context.Context, tool string, arguments json.RawMessage) (auditedResourceResult, string, error) {
	var args struct {
		TargetID   string `json:"target_id"`
		IncidentID string `json:"incident_id"`
		Namespace  string `json:"namespace"`
		Kind       string `json:"kind"`
		Name       string `json:"name"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return auditedResourceResult{}, "参数格式不正确", fmt.Errorf("参数格式不正确")
	}
	args.TargetID = strings.TrimSpace(args.TargetID)
	args.Kind = strings.TrimSpace(args.Kind)
	args.Name = strings.TrimSpace(args.Name)
	if args.Kind == "" || args.Name == "" {
		return auditedResourceResult{}, "kind 和 name 必填", fmt.Errorf("kind 和 name 必填")
	}
	target, err := resolveClusterTarget(ctx, s.opts.Targets, args.TargetID)
	if err != nil {
		return auditedResourceResult{}, err.Error(), err
	}
	if tool == "get_resource" {
		result, err := s.opts.Resources.GetResource(ctx, target.KubeconfigPath, args.Namespace, args.Kind, args.Name)
		if err != nil {
			return auditedResourceResult{}, "读取 Kubernetes 资源失败", err
		}
		return auditedResourceResult{Data: result}, fmt.Sprintf("读取 %s/%s %s", args.Namespace, args.Kind, args.Name), nil
	}
	result, err := s.opts.Resources.DescribeResource(ctx, target.KubeconfigPath, args.Namespace, args.Kind, args.Name)
	if err != nil {
		return auditedResourceResult{}, "描述 Kubernetes 资源失败", err
	}
	return auditedResourceResult{Data: result}, fmt.Sprintf(
		"描述 %s/%s %s（%d 个相关 Pod，%d 条事件）",
		args.Namespace, args.Kind, args.Name, len(result.RelatedPods), len(result.Events),
	), nil
}

func resolveClusterTarget(ctx context.Context, provider TargetProvider, targetID string) (store.Target, error) {
	if provider == nil {
		return store.Target{}, fmt.Errorf("集群目标服务未配置")
	}
	if targetID != "" {
		target, err := provider.GetTarget(ctx, targetID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Target{}, fmt.Errorf("目标不存在")
		}
		if err != nil {
			return store.Target{}, fmt.Errorf("读取集群目标失败")
		}
		if target.Kind != "cluster" {
			return store.Target{}, fmt.Errorf("目标 %s 不是 cluster 类型", targetID)
		}
		return target, nil
	}
	page, err := provider.ListTargets(ctx, store.TargetFilter{Kind: "cluster", Page: 1, PageSize: 2})
	if err != nil {
		return store.Target{}, fmt.Errorf("读取集群目标失败")
	}
	if page.Total != 1 || len(page.Items) != 1 {
		return store.Target{}, fmt.Errorf("cluster 数量不唯一，必须指定 target_id")
	}
	return page.Items[0], nil
}

func toolsForMode(mode auth.SessionMode) []map[string]any {
	tools := []map[string]any{
		listIncidentsTool(),
		getIncidentTool(),
		getEventsTool(),
		queryMetricsTool(),
		queryLogsTool(),
		getTargetStatusTool(),
		listInspectionReportsTool(),
		searchKnowledgeTool(),
		getResourceTool(),
		describeResourceTool(),
		getOperationTool(),
		scaleWorkloadTool(),
		restartWorkloadTool(),
		deletePodTool(),
		rollbackWorkloadTool(),
		execInPodTool(),
	}
	if mode == auth.SessionModeDiagnose {
		filtered := tools[:0]
		for _, tool := range tools {
			if !isWriteTool(fmt.Sprint(tool["name"])) {
				filtered = append(filtered, tool)
			}
		}
		return filtered
	}
	return tools
}

func listInspectionReportsTool() map[string]any {
	return map[string]any{
		"name":        "list_inspection_reports",
		"description": "按目标、状态和时间范围分页查询中间件巡检报告。",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"page":      map[string]any{"type": "integer", "minimum": 1, "default": 1},
				"page_size": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
				"target_id": map[string]any{"type": "string"},
				"status": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string", "enum": []string{"ok", "warn", "crit"}},
				},
				"from": map[string]any{"type": "string", "format": "date-time"},
				"to":   map[string]any{"type": "string", "format": "date-time"},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func getTargetStatusTool() map[string]any {
	return map[string]any{
		"name":        "get_target_status",
		"description": "读取 Redis、Kafka、MySQL 或 Nginx 目标的只读状态与采集摘要。",
		"inputSchema": map[string]any{
			"type":                 "object",
			"required":             []string{"target_id"},
			"properties":           map[string]any{"target_id": map[string]any{"type": "string"}},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   true,
		},
	}
}

func resourceToolSchema(name string) map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"namespace", "kind", "name"},
		"properties": map[string]any{
			"namespace":   map[string]any{"type": "string", "description": "cluster-scoped 资源留空"},
			"kind":        map[string]any{"type": "string", "examples": []string{"Pod", "Deployment", "Service", "Node"}},
			"name":        map[string]any{"type": "string"},
			"target_id":   map[string]any{"type": "string", "description": "cluster 目标；仅一个 cluster 目标时可省略"},
			"incident_id": map[string]any{"type": "string", "description": "诊断时用于审计关联，可选"},
		},
		"additionalProperties": false,
	}
}

func getResourceTool() map[string]any {
	return map[string]any{
		"name":        "get_resource",
		"description": "读取 Kubernetes 资源的 API 对象（不含 Secret）。",
		"inputSchema": resourceToolSchema("get_resource"),
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   true,
		},
	}
}

func describeResourceTool() map[string]any {
	return map[string]any{
		"name":        "describe_resource",
		"description": "读取 Kubernetes 资源对象，并附带相关 Pod 与 Warning 事件摘要。",
		"inputSchema": resourceToolSchema("describe_resource"),
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   true,
		},
	}
}

func queryMetricsTool() map[string]any {
	return map[string]any{
		"name":        "query_metrics",
		"description": "执行只读 Prometheus range 查询。start/end 使用 RFC3339，step 使用 duration。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"query", "start", "end", "step"},
			"properties": map[string]any{
				"query":     map[string]any{"type": "string", "description": "PromQL 查询"},
				"start":     map[string]any{"type": "string", "format": "date-time"},
				"end":       map[string]any{"type": "string", "format": "date-time"},
				"step":      map[string]any{"type": "string", "examples": []string{"30s", "1m"}},
				"target_id": map[string]any{"type": "string", "description": "cluster 目标；仅一个 cluster 目标时可省略"},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   true,
		},
	}
}

func queryLogsTool() map[string]any {
	return map[string]any{
		"name":        "query_logs",
		"description": "执行只读 Loki range 查询，返回最多 500 条日志并支持 namespace/pod/container 约束。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"query", "from", "to"},
			"properties": map[string]any{
				"query":     map[string]any{"type": "string", "description": "LogQL 流选择器或管道查询"},
				"namespace": map[string]any{"type": "string"},
				"pod":       map[string]any{"type": "string"},
				"container": map[string]any{"type": "string"},
				"from":      map[string]any{"type": "string", "format": "date-time"},
				"to":        map[string]any{"type": "string", "format": "date-time"},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "default": 200},
				"target_id": map[string]any{"type": "string", "description": "cluster 目标；仅一个 cluster 目标时可省略"},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   true,
		},
	}
}

func getEventsTool() map[string]any {
	return map[string]any{
		"name":        "get_events",
		"description": "查询已收敛的 Kubernetes Warning 事件信号，可按 namespace、Pod 和时间范围过滤。",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace": map[string]any{"type": "string"},
				"pod":       map[string]any{"type": "string"},
				"from":      map[string]any{"type": "string", "format": "date-time"},
				"to":        map[string]any{"type": "string", "format": "date-time"},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "default": 100},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func listIncidentsTool() map[string]any {
	return map[string]any{
		"name":        "list_incidents",
		"description": "按时间、状态、严重级别、namespace 等条件分页查询平台故障。",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"page":      map[string]any{"type": "integer", "minimum": 1, "default": 1},
				"page_size": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
				"status": map[string]any{
					"type": "array",
					"items": map[string]any{"type": "string", "enum": []string{
						incidents.StatusOpen, incidents.StatusDiagnosed, incidents.StatusClosed,
					}},
				},
				"severity": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string", "enum": []string{"critical", "warning", "info"}},
				},
				"namespace": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"from":      map[string]any{"type": "string", "format": "date-time"},
				"to":        map[string]any{"type": "string", "format": "date-time"},
				"q":         map[string]any{"type": "string"},
				"sort": map[string]any{
					"type": "string",
					"enum": []string{"opened_at_desc", "opened_at_asc", "severity_desc", "last_signal_at_desc"},
				},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func getIncidentTool() map[string]any {
	return map[string]any{
		"name":        "get_incident",
		"description": "读取一个故障的详情，包含信号、诊断、时间线与相关操作。",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"incident_id"},
			"properties": map[string]any{
				"incident_id": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		"annotations": map[string]any{
			"readOnlyHint":    true,
			"destructiveHint": false,
			"idempotentHint":  true,
			"openWorldHint":   false,
		},
	}
}

func isWriteTool(name string) bool {
	return operations.IsWriteTool(name)
}

func toolSuccess(value any) toolResult {
	encoded, err := json.Marshal(value)
	if err != nil {
		return toolError("结果序列化失败")
	}
	return toolResult{
		Content: []map[string]any{
			{"type": "text", "text": string(encoded)},
		},
		StructuredContent: value,
		IsError:           false,
	}
}

func toolError(message string) toolResult {
	return toolResult{
		Content: []map[string]any{
			{"type": "text", "text": message},
		},
		IsError: true,
	}
}

func attachOperationID(result toolResult, operationID string) toolResult {
	if result.IsError || result.StructuredContent == nil {
		return result
	}
	if structured, ok := result.StructuredContent.(auditedResourceResult); ok {
		structured.OperationID = operationID
		result.StructuredContent = structured
		return result
	}
	result.StructuredContent = map[string]any{
		"operation_id": operationID,
		"data":         result.StructuredContent,
	}
	return result
}

func observabilityToolError(err error) toolResult {
	var queryError *obs.QueryError
	code := "service_unavailable"
	message := err.Error()
	if errors.As(err, &queryError) {
		code = queryError.Kind
		message = queryError.Message
	}
	return toolResult{
		Content: []map[string]any{
			{"type": "text", "text": message},
		},
		StructuredContent: map[string]any{
			"error": map[string]any{"code": code, "message": message},
		},
		IsError: true,
	}
}

func observabilitySummary(err error) string {
	var queryError *obs.QueryError
	if errors.As(err, &queryError) {
		return queryError.Message
	}
	return "可观测查询失败"
}

func incidentIDFromArguments(tool string, arguments json.RawMessage) *string {
	if tool != "get_incident" && tool != "get_resource" && tool != "describe_resource" {
		return nil
	}
	var args struct {
		IncidentID string `json:"incident_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return nil
	}
	args.IncidentID = strings.TrimSpace(args.IncidentID)
	if args.IncidentID == "" {
		return nil
	}
	return &args.IncidentID
}

func parseTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, err
	}
	utc := value.UTC()
	return &utc, nil
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func sessionID() string {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return fmt.Sprintf("mcp-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(random)
}

func abortUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeJSON(w, http.StatusUnauthorized, map[string]any{
		"error": map[string]string{
			"code":    "unauthorized",
			"message": "缺少或无效的 Bearer token",
		},
	})
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	id = rpcID(id)
	writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	id = rpcID(id)
	writeJSON(w, http.StatusOK, rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	})
}

func writeRPCErrorData(w http.ResponseWriter, id json.RawMessage, code int, message string, data any) {
	id = rpcID(id)
	writeJSON(w, http.StatusOK, rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message, Data: data},
	})
}

func rpcID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
