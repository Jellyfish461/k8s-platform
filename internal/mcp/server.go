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
	"reflect"
	"strings"
	"sync"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/policy"
	"k8s-platform/internal/remediation"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targetresolve"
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
	ListChanges(ctx context.Context, filter store.ChangeFilter) (store.ChangePage, error)
	ListInspectionReports(ctx context.Context, filter store.InspectionReportFilter) (store.InspectionReportPage, error)
	GetInspectionReport(ctx context.Context, id string) (store.InspectionReportDetail, error)
	SearchKnowledge(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
	RecordIncidentKnowledgeRefs(ctx context.Context, incidentID string, entryIDs []string, source string) error
	CreateOperation(ctx context.Context, input store.OperationInput) (store.Operation, error)
	CompleteOperation(ctx context.Context, id, status, result string) (store.Operation, error)
	GetOperation(ctx context.Context, id string) (store.Operation, error)
	GetAutoExecution(ctx context.Context) (store.AutoExecution, error)
	TransitionOperation(ctx context.Context, id, from, to string, result *string, structuredResult *store.OperationResult) (store.Operation, error)
	SetOperationResult(ctx context.Context, id, status string, result store.OperationResult) (store.Operation, error)
	SetOperationEffectiveness(ctx context.Context, id, effectiveness string, detail map[string]any) (store.Operation, error)
	GetChangePolicy(ctx context.Context) (policy.ChangePolicy, error)
}

type Options struct {
	Version            string
	Commit             string
	InternalToken      string
	SessionSigner      *auth.SessionSigner
	Observability      *obs.Service
	Targets            TargetProvider
	TargetStatus       TargetStatusProvider
	Resources          ResourceProvider
	Knowledge          KnowledgeSearcher
	Executor           kube.OperationExecutor
	Logger             *slog.Logger
	RateLimitRPM       int
	RateLimiter        RateLimiter
	EffectivenessClock remediation.Clock
	EffectivenessPoll  time.Duration
	Notifier           notify.Notifier
}

type TargetProvider interface {
	GetTarget(ctx context.Context, id string) (store.Target, error)
	ListTargets(ctx context.Context, filter store.TargetFilter) (store.TargetPage, error)
}

type TargetStatusProvider interface {
	Status(ctx context.Context, id string) (store.TargetStatus, error)
}

type ResourceProvider interface {
	GetResource(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (kube.ResourceResult, error)
	DescribeResource(ctx context.Context, kubeconfigPath, namespace, kind, name string, contextName ...string) (kube.ResourceDescription, error)
	ListResources(ctx context.Context, kubeconfigPath, namespace, kind, labelSelector string, contextName ...string) (kube.ResourceList, error)
}

type KnowledgeSearcher interface {
	Search(ctx context.Context, filter store.KnowledgeFilter) (store.KnowledgePage, error)
	Get(ctx context.Context, id string) (store.KnowledgeEntry, error)
}

type Server struct {
	repo           Repository
	opts           Options
	log            *slog.Logger
	slotsMu        sync.Mutex
	namespaceSlots map[string]chan struct{}
}

func NewServer(repo Repository, opts Options) http.Handler {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Commit == "" {
		opts.Commit = "unknown"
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
	s := &Server{repo: repo, opts: opts, log: opts.Logger, namespaceSlots: map[string]chan struct{}{}}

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
		"commit":  s.opts.Commit,
	})
}

type principal struct {
	Initiator      operations.Initiator
	Mode           auth.SessionMode
	ConversationID string
	Scope          auth.SessionScope
}

type principalContextKey struct{}

func scopeFromContext(ctx context.Context) auth.SessionScope {
	current, _ := ctx.Value(principalContextKey{}).(principal)
	return current.Scope
}

func (s *Server) effectiveTargetID(ctx context.Context, requested string) string {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		return requested
	}
	return strings.TrimSpace(scopeFromContext(ctx).TargetID)
}

func targetresolveCandidates(err error) []map[string]string {
	candidates, ok := targetresolve.CandidateTargets(err)
	if !ok {
		return nil
	}
	result := make([]map[string]string, 0, len(candidates))
	for _, candidate := range candidates {
		result = append(result, map[string]string{
			"id":   candidate.ID,
			"name": candidate.Name,
			"kind": candidate.Kind,
		})
	}
	return result
}

type needsTargetResult struct {
	Status     string              `json:"status"`
	Message    string              `json:"message"`
	Candidates []map[string]string `json:"candidates"`
}

type targetResolution struct {
	TargetID  string
	Candidate any
	Summary   string
}

func (resolution targetResolution) NeedsTarget() bool {
	return resolution.Candidate != nil
}

func needsTargetResolution(err error) targetResolution {
	message, ambiguous := targetresolve.CandidateMessage(err)
	if !ambiguous {
		return targetResolution{}
	}
	return targetResolution{
		Candidate: needsTargetResult{
			Status:     "needs_target",
			Message:    message,
			Candidates: targetresolveCandidates(err),
		},
		Summary: message,
	}
}

func (s *Server) resolveTargetArgument(ctx context.Context, requested string) targetResolution {
	targetID := s.effectiveTargetID(ctx, requested)
	if targetID == "" && s.opts.Targets != nil {
		target, err := resolveClusterTarget(ctx, s.opts.Targets, "")
		if err == nil {
			targetID = target.ID
		} else if resolution := needsTargetResolution(err); resolution.NeedsTarget() {
			return resolution
		}
	}
	return targetResolution{TargetID: targetID}
}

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
			current = principal{Initiator: operations.SystemInitiator, Mode: auth.SessionModeChat}
		case s.opts.SessionSigner != nil:
			identity, err := s.opts.SessionSigner.Verify(token)
			if err != nil {
				abortUnauthorized(w)
				return
			}
			current = principal{
				Initiator:      operations.AgentInitiator(identity.ConversationID),
				Mode:           identity.Mode,
				ConversationID: identity.ConversationID,
				Scope:          identity.Scope,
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

type toolResult = operations.ToolResult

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
	if message, renamed := legacyToolRename(params.Name); renamed {
		writeRPCResult(w, request.ID, toolError(message))
		return
	}

	current, _ := r.Context().Value(principalContextKey{}).(principal)
	if operations.IsWriteTool(params.Name) {
		if definition, found := operations.LookupTool(params.Name); found {
			if err := definition.Decode(arguments); err != nil {
				writeRPCResult(w, request.ID, toolError(err.Error()))
				return
			}
		}
		s.handleWriteToolCall(w, r, request.ID, current, params.Name, arguments)
		return
	}
	incidentID := incidentIDFromArguments(params.Name, arguments)
	operation, err := s.repo.CreateOperation(r.Context(), store.OperationInput{
		Tool:       params.Name,
		Params:     arguments,
		Target:     json.RawMessage(`{}`),
		Initiator:  current.Initiator.String(),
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

var toolArgumentTypes = map[string]reflect.Type{}

func registerToolHandler[T any](name string, handler func(*Server, context.Context, T, string) (any, string, error)) {
	toolArgumentTypes[name] = reflect.TypeFor[T]()
	operations.AttachToolHandler(name, func(ctx context.Context, runtime any, arguments json.RawMessage, operationID string) (operations.ToolResult, string, error) {
		server, ok := runtime.(*Server)
		if !ok {
			return operations.ToolResult{}, "", fmt.Errorf("mcp runtime type mismatch")
		}
		var args T
		if err := json.Unmarshal(arguments, &args); err != nil {
			return operations.ToolResult{}, "", fmt.Errorf("参数格式不正确")
		}
		value, summary, err := handler(server, ctx, args, operationID)
		if err != nil {
			return operations.ToolResult{}, "", err
		}
		if !operations.IsWriteTool(name) && name != "get_knowledge_entry" {
			current, _ := ctx.Value(principalContextKey{}).(principal)
			mode := current.Mode
			if mode == "" {
				mode = auth.SessionModeChat
			}
			if audited, ok := value.(auditedResourceResult); ok {
				audited.Data = shapeReadResultForMode(audited.Data, arguments, mode)
				value = audited
			} else {
				value = shapeReadResultForMode(value, arguments, mode)
			}
		}
		return toolSuccess(value), summary, nil
	})
}

func init() {
	registerToolHandler("k8s_get", func(s *Server, ctx context.Context, args resourceToolArguments, operationID string) (any, string, error) {
		return s.readResource(ctx, "k8s_get", args, operationID)
	})
	registerToolHandler("k8s_list", (*Server).listResourcesToolCall)
	registerToolHandler("promql_query", (*Server).queryMetricsToolCall)
	registerToolHandler("logql_query", (*Server).queryLogsToolCall)
	registerToolHandler("middleware_status", (*Server).getTargetStatusToolCall)
	registerToolHandler("list_incidents", (*Server).listIncidentsToolCall)
	registerToolHandler("get_incident", (*Server).getIncident)
	registerToolHandler("search_knowledge", (*Server).searchKnowledge)
	registerToolHandler("submit_diagnosis", (*Server).submitDiagnosis)
}

func legacyToolRename(name string) (string, bool) {
	replacements := map[string]string{
		"get_resource":                 "k8s_get",
		"describe_resource":            "k8s_get",
		"list_resources":               "k8s_list",
		"get_events":                   "k8s_list",
		"query_metrics":                "promql_query",
		"query_logs":                   "logql_query",
		"get_target_status":            "middleware_status",
		"get_knowledge_entry":          "search_knowledge",
		"get_operation":                "get_incident",
		"list_changes":                 "get_incident",
		"list_inspection_reports":      "list_incidents",
		"list_targets":                 "上下文",
		"get_target_profile":           "上下文",
		"list_metric_templates":        "上下文",
		"list_remediation_definitions": "上下文",
	}
	replacement, renamed := replacements[name]
	if !renamed {
		return "", false
	}
	if replacement == "上下文" {
		return "工具 " + name + " 已下线；对应信息已放入运行上下文，无需调用，请直接使用上下文中的内容。", true
	}
	return "工具 " + name + " 已改名，请使用 " + replacement + "。", true
}

func (s *Server) listRemediationDefinitions(_ context.Context, _ string) (any, string, error) {
	definitions := remediation.Catalog()
	return map[string]any{"items": definitions}, fmt.Sprintf("返回 %d 个处置定义", len(definitions)), nil
}

func (s *Server) executeTool(ctx context.Context, current principal, name string, arguments json.RawMessage, operationID string) (toolResult, string) {
	definition, found := operations.LookupTool(name)
	if !found {
		message := "未知工具 " + name
		return toolError(message), message
	}
	if err := definition.Decode(arguments); err != nil {
		return toolError(err.Error()), err.Error()
	}
	result, summary, err := definition.Handler(ctx, s, arguments, operationID)
	if err != nil {
		var queryError *obs.QueryError
		if errors.As(err, &queryError) {
			return observabilityToolError(err), summary
		}
		return toolError(err.Error()), err.Error()
	}
	return result, summary
}

func (s *Server) targetStatus(ctx context.Context, args targetStatusArguments) (store.TargetStatus, string, error) {
	targetID := s.effectiveTargetID(ctx, args.TargetID)
	if targetID == "" {
		if s.opts.Targets == nil {
			return store.TargetStatus{}, "target_id 必填", fmt.Errorf("target_id 必填")
		}
		target, err := resolveClusterTarget(ctx, s.opts.Targets, "")
		if err != nil {
			return store.TargetStatus{}, err.Error(), err
		}
		targetID = target.ID
	} else if s.opts.Targets != nil {
		target, err := s.opts.Targets.GetTarget(ctx, targetID)
		if errors.Is(err, store.ErrNotFound) {
			return store.TargetStatus{}, "目标不存在", fmt.Errorf("目标不存在")
		}
		if err != nil {
			return store.TargetStatus{}, "读取目标失败", fmt.Errorf("读取目标失败")
		}
		targetID = target.ID
	}
	status, err := s.opts.TargetStatus.Status(ctx, targetID)
	if errors.Is(err, store.ErrNotFound) {
		return store.TargetStatus{}, "目标不存在", fmt.Errorf("目标不存在")
	}
	if err != nil {
		return store.TargetStatus{}, "读取目标状态失败", fmt.Errorf("读取目标状态失败")
	}
	summary := fmt.Sprintf("目标 %s 状态为 %s，包含 %d 项检查", status.TargetID, status.Status, len(status.Checks))
	return status, summary, nil
}

func (s *Server) listIncidents(ctx context.Context, args listIncidentsArguments) (store.IncidentPage, error) {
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
		TargetID:   s.effectiveTargetID(ctx, args.TargetID),
		Query:      strings.TrimSpace(args.Query),
		Sort:       strings.TrimSpace(args.Sort),
	})
}

func (s *Server) getEvents(ctx context.Context, args getEventsArguments) (store.EventPage, error) {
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
		TargetID:  s.effectiveTargetID(ctx, args.TargetID),
		From:      from,
		To:        to,
		Limit:     args.Limit,
	})
}

func (s *Server) listInspectionReports(ctx context.Context, args listInspectionReportsArguments) (store.InspectionReportPage, string, error) {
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
		TargetID: s.effectiveTargetID(ctx, args.TargetID),
		Statuses: args.Status,
		From:     from,
		To:       to,
	})
	if err != nil {
		return store.InspectionReportPage{}, "读取巡检报告失败", fmt.Errorf("读取巡检报告失败")
	}
	return page, fmt.Sprintf("返回 %d 份巡检报告（共 %d 份）", len(page.Items), page.Total), nil
}

func (s *Server) queryMetrics(ctx context.Context, args queryMetricsArguments) (obs.MetricsResult, string, error) {
	if s.opts.Observability == nil {
		return obs.MetricsResult{}, "可观测查询服务未配置", obs.Unavailable("可观测查询服务未配置")
	}
	start, err := parseTime(args.Start)
	if err != nil || start == nil {
		err := obs.InvalidQuery(`start 必须是 RFC3339 时间，例如 "2026-12-14T00:00:00Z"`)
		return obs.MetricsResult{}, err.Error(), err
	}
	end, err := parseTime(args.End)
	if err != nil || end == nil {
		err := obs.InvalidQuery(`end 必须是 RFC3339 时间，例如 "2026-12-14T00:10:00Z"`)
		return obs.MetricsResult{}, err.Error(), err
	}
	step, err := time.ParseDuration(args.Step)
	if err != nil {
		err := obs.InvalidQuery(`step 必须是 duration，例如 "30s" 或 "1m"`)
		return obs.MetricsResult{}, err.Error(), err
	}
	result, err := s.opts.Observability.QueryMetrics(ctx, s.effectiveTargetID(ctx, args.TargetID), args.Query, *start, *end, step)
	if err != nil {
		if message, ambiguous := targetresolve.CandidateMessage(err); ambiguous {
			return obs.MetricsResult{}, message, fmt.Errorf("%s", message)
		}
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

func (s *Server) queryLogs(ctx context.Context, args queryLogsArguments) (obs.LogsResult, string, error) {
	if s.opts.Observability == nil {
		return obs.LogsResult{}, "可观测查询服务未配置", obs.Unavailable("可观测查询服务未配置")
	}
	from, err := parseTime(args.Start)
	if err != nil || from == nil {
		err := obs.InvalidQuery(`start 必须是 RFC3339 时间，例如 "2026-12-14T00:00:00Z"`)
		return obs.LogsResult{}, err.Error(), err
	}
	to, err := parseTime(args.End)
	if err != nil || to == nil {
		err := obs.InvalidQuery(`end 必须是 RFC3339 时间，例如 "2026-12-14T00:10:00Z"`)
		return obs.LogsResult{}, err.Error(), err
	}
	result, err := s.opts.Observability.QueryLogs(ctx, obs.LogQuery{
		TargetID:  s.effectiveTargetID(ctx, args.TargetID),
		Query:     args.Query,
		From:      *from,
		To:        *to,
		Limit:     args.Limit,
		Namespace: args.Namespace,
		Pod:       args.Pod,
		Container: args.Container,
	})
	if err != nil {
		if message, ambiguous := targetresolve.CandidateMessage(err); ambiguous {
			return obs.LogsResult{}, message, fmt.Errorf("%s", message)
		}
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

func (s *Server) readClusterResource(ctx context.Context, tool string, args resourceToolArguments) (auditedResourceResult, string, error) {
	args.Kind = strings.TrimSpace(args.Kind)
	args.Name = strings.TrimSpace(args.Name)
	if args.Kind == "" || args.Name == "" {
		return auditedResourceResult{}, "kind 和 name 必填", fmt.Errorf("kind 和 name 必填")
	}
	resolved := s.resolveTargetArgument(ctx, args.TargetID)
	if resolved.NeedsTarget() {
		return auditedResourceResult{Data: resolved.Candidate}, resolved.Summary, nil
	}
	args.TargetID = resolved.TargetID
	target, err := resolveClusterTarget(ctx, s.opts.Targets, args.TargetID)
	if err != nil {
		return auditedResourceResult{}, err.Error(), err
	}
	result, err := s.opts.Resources.DescribeResource(ctx, target.KubeconfigPath, args.Namespace, args.Kind, args.Name, target.KubeContext)
	if err != nil {
		return auditedResourceResult{}, "描述 Kubernetes 资源失败", err
	}
	return auditedResourceResult{Data: result}, fmt.Sprintf(
		"读取 %s/%s %s（%d 个相关 Pod，%d 条事件）",
		args.Namespace, args.Kind, args.Name, len(result.RelatedPods), len(result.Events),
	), nil
}

func resolveClusterTarget(ctx context.Context, provider TargetProvider, targetID string) (store.Target, error) {
	return targetresolve.Cluster(ctx, provider, targetID)
}

func toolsForMode(mode auth.SessionMode) []map[string]any {
	catalog := operations.Catalog()
	tools := make([]map[string]any, 0, len(catalog))
	for _, definition := range catalog {
		if definition.Name == "submit_diagnosis" && mode != auth.SessionModeDiagnose {
			continue
		}
		if mode.ReadOnly() {
			if definition.Write {
				continue
			}
		}
		tools = append(tools, definition.Descriptor())
	}
	return tools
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
	definition, found := operations.LookupTool(tool)
	if !found {
		return nil
	}
	if _, ok := definition.LookupParameter("incident_id"); !ok {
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
