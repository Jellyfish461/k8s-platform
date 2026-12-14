package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/agentclient"
	"k8s-platform/internal/auth"
	"k8s-platform/internal/convergence"
	"k8s-platform/internal/inspection"
	"k8s-platform/internal/knowledge"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/obs"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/situational"
	"k8s-platform/internal/store"
	"k8s-platform/internal/targets"
)

type IncidentObservability interface {
	QueryIncidentLogs(ctx context.Context, incidentID string, request obs.IncidentLogsRequest) (obs.LogsResult, error)
	QueryIncidentMetrics(ctx context.Context, incidentID string, request obs.IncidentMetricsRequest) (obs.MetricsResult, error)
}

type OperationExecutor interface {
	ExecuteOperation(ctx context.Context, operationID string) (store.Operation, error)
}

type Options struct {
	Version                 string
	Commit                  string
	CORSOrigins             []string
	InternalToken           string
	SessionSigner           *auth.SessionSigner
	AgentClient             agentclient.Client
	Converger               *convergence.Service
	Targets                 *targets.Service
	Observability           IncidentObservability
	Inspections             store.InspectionRepository
	Knowledge               *knowledge.Service
	Situational             *situational.Service
	InspectionRun           inspection.Runner
	Executor                OperationExecutor
	OperationEvents         func() <-chan string
	OperationToolCards      func(ctx context.Context, operationID string) ([]store.Message, error)
	AllowRegistration       bool
	RegistrationDefaultRole auth.Role
	NotificationTokens      *notify.TokenSigner
	Notifier                notify.Notifier
	WorkerContext           context.Context
	DisableResearch         bool
}

type server struct {
	repo            *store.Postgres
	signer          *auth.Signer
	converger       *convergence.Service
	inspections     store.InspectionRepository
	knowledge       *knowledge.Service
	inspectionRun   inspection.Runner
	opts            Options
	runMu           sync.Mutex
	runSubscribers  map[string]map[chan store.StoredRunEvent]struct{}
	loginLimiter    *attemptLimiter
	registerLimiter *attemptLimiter
}

func NewServer(repo *store.Postgres, signer *auth.Signer, opts Options) *gin.Engine {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.Commit == "" {
		opts.Commit = "unknown"
	}
	if !opts.RegistrationDefaultRole.Valid() || opts.RegistrationDefaultRole == auth.RoleAdmin {
		opts.RegistrationDefaultRole = auth.RoleViewer
	}
	s := &server{
		repo:            repo,
		signer:          signer,
		converger:       opts.Converger,
		inspections:     opts.Inspections,
		knowledge:       opts.Knowledge,
		inspectionRun:   opts.InspectionRun,
		opts:            opts,
		loginLimiter:    newAttemptLimiter(loginFailureLimit, loginFailureWindow),
		registerLimiter: newAttemptLimiter(registerAttemptLimit, registerAttemptWindow),
	}
	if opts.OperationEvents != nil {
		go s.followOperationUpdates(opts.OperationEvents())
	}
	if opts.WorkerContext != nil && opts.Notifier != nil {
		go s.runApprovalEscalator(opts.WorkerContext)
	}

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(cors(opts.CORSOrigins))
	_ = router.SetTrustedProxies(nil)

	router.GET("/healthz", s.health)

	api := router.Group("/api/v1")
	api.POST("/auth/login", s.login)
	api.POST("/auth/register", s.register)
	api.GET("/auth/bootstrap", s.authBootstrap)
	api.POST("/webhooks/alertmanager", s.alertmanagerWebhook)
	api.POST("/webhooks/alertmanager/:targetId", s.targetAlertmanagerWebhook)
	api.POST("/notification-actions/:token", s.notificationAction)

	internal := api.Group("/internal")
	internal.Use(auth.RequireInternalToken(opts.InternalToken))
	internal.POST("/inspections/run", s.runInspections)

	authenticated := api.Group("")
	authenticated.Use(auth.RequireBearer(signer))
	authenticated.Use(s.refreshIdentity)
	authenticated.GET("/auth/me", s.me)
	authenticated.POST("/auth/logout", s.logout)
	authenticated.GET("/users", auth.RequireRoles(auth.RoleAdmin), s.listUsers)
	authenticated.POST("/users", auth.RequireRoles(auth.RoleAdmin), s.createUser)
	authenticated.PATCH("/users/:userId/role", auth.RequireRoles(auth.RoleAdmin), s.updateUserRole)
	authenticated.POST("/users/:userId/password", auth.RequireRoles(auth.RoleAdmin), s.resetUserPassword)
	authenticated.GET("/incidents", s.listIncidents)
	authenticated.GET("/incidents/:id", s.getIncident)
	authenticated.GET("/incidents/:id/logs", s.getIncidentLogs)
	authenticated.GET("/incidents/:id/metrics", s.getIncidentMetrics)
	authenticated.GET("/changes", s.listChanges)
	authenticated.POST("/incidents/:id/close", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.closeIncident)
	authenticated.GET("/targets", s.listTargets)
	authenticated.GET("/targets/:targetId", s.getTarget)
	authenticated.GET("/targets/:targetId/status", s.getTargetStatus)
	authenticated.GET("/situational-cards", s.listSituationalCards)
	authenticated.GET("/targets/:targetId/situational-card", s.getSituationalCard)
	authenticated.GET("/inspection-reports", s.listInspectionReports)
	authenticated.GET("/inspection-reports/:reportId", s.getInspectionReport)
	authenticated.GET("/knowledge", s.listKnowledge)
	authenticated.POST("/knowledge", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.createKnowledge)
	authenticated.POST("/knowledge/search", s.searchKnowledge)
	authenticated.GET("/knowledge/:entryId", s.getKnowledge)
	authenticated.PUT("/knowledge/:entryId", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.updateKnowledge)
	authenticated.DELETE("/knowledge/:entryId", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.deleteKnowledge)
	authenticated.POST("/incidents/:id/case-draft", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.createIncidentCaseDraft)
	authenticated.POST("/targets/:targetId/test-connection", s.testTargetConnection)
	authenticated.POST("/targets/:targetId/alert-ingress", auth.RequireRoles(auth.RoleAdmin), s.rotateTargetAlertIngress)
	authenticated.POST("/targets", auth.RequireRoles(auth.RoleAdmin), s.createTarget)
	authenticated.PATCH("/targets/:targetId", auth.RequireRoles(auth.RoleAdmin), s.updateTarget)
	authenticated.DELETE("/targets/:targetId", auth.RequireRoles(auth.RoleAdmin), s.deleteTarget)
	authenticated.GET("/operations", s.listOperations)
	authenticated.GET("/releases", s.listReleases)
	authenticated.POST("/releases", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.startRelease)
	authenticated.POST("/releases/:releaseId/complete", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.finishRelease)
	authenticated.POST("/operations/remediation", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.createRemediationOperation)
	authenticated.GET("/operations/:id", s.getOperation)
	authenticated.GET("/approvals", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.listApprovals)
	authenticated.GET("/settings/notifications", auth.RequireRoles(auth.RoleAdmin), s.getNotificationSettings)
	authenticated.PUT("/settings/notifications", auth.RequireRoles(auth.RoleAdmin), s.putNotificationSettings)
	authenticated.GET("/settings/change-policy", auth.RequireRoles(auth.RoleAdmin), s.getChangePolicy)
	authenticated.PUT("/settings/change-policy", auth.RequireRoles(auth.RoleAdmin), s.putChangePolicy)
	authenticated.POST("/operations/:id/approve", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.approveOperation)
	authenticated.POST("/operations/:id/reject", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.rejectOperation)
	authenticated.GET("/settings/auto-execution", auth.RequireRoles(auth.RoleAdmin), s.getAutoExecution)
	authenticated.PUT("/settings/auto-execution", auth.RequireRoles(auth.RoleAdmin), s.putAutoExecution)
	authenticated.GET("/conversations", s.listConversations)
	authenticated.POST("/conversations", s.createConversation)
	authenticated.GET("/conversations/:conversationId", s.getConversation)
	authenticated.GET("/conversations/:conversationId/messages", s.listConversationMessages)
	authenticated.POST("/runs", s.startAgentRun)
	authenticated.GET("/runs/:runId", s.getAgentRun)
	authenticated.GET("/runs/:runId/events", s.streamAgentRunEvents)
	authenticated.POST("/runs/:runId/abort", s.abortAgentRun)

	return router
}

func (s *server) refreshIdentity(c *gin.Context) {
	identity, ok := auth.IdentityFrom(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "unauthorized", "请先登录或重新登录")
		c.Abort()
		return
	}
	user, err := s.repo.FindUserByID(c.Request.Context(), identity.UserID)
	if err != nil {
		writeError(c, http.StatusUnauthorized, "unauthorized", "用户不存在或已停用")
		c.Abort()
		return
	}
	identity.Email = user.Email
	identity.Name = user.DisplayName
	identity.Role = user.Role
	auth.SetIdentity(c, identity)
	c.Next()
}

func (s *server) health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "ok",
		"service": "platform",
		"version": s.opts.Version,
		"commit":  s.opts.Commit,
	})
}

func (s *server) listOperations(c *gin.Context) {
	page, pageSize := pagination(c)
	from, err := queryTime(c, "from")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "from 必须是 RFC3339 时间")
		return
	}
	to, err := queryTime(c, "to")
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "to 必须是 RFC3339 时间")
		return
	}
	statuses := queryList(c, "status")
	if !validValues(statuses, operations.StatusPendingApproval, operations.StatusApproved,
		operations.StatusRejected, operations.StatusExecuting,
		operations.StatusSucceeded, operations.StatusFailed) {
		writeError(c, http.StatusBadRequest, "invalid_request", "status 取值不合法")
		return
	}
	tools := queryList(c, "tool")
	if !validValues(tools, operations.WriteToolNames()...) {
		writeError(c, http.StatusBadRequest, "invalid_request", "tool 取值不合法")
		return
	}
	result, err := s.repo.ListOperations(c.Request.Context(), store.OperationFilter{
		Tools:      tools,
		Statuses:   statuses,
		Initiators: queryList(c, "initiator"),
		IncidentID: strings.TrimSpace(c.Query("incident_id")),
		TargetID:   strings.TrimSpace(c.Query("target_id")),
		Namespace:  strings.TrimSpace(c.Query("namespace")),
		From:       from,
		To:         to,
		Page:       page,
		PageSize:   pageSize,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取操作列表失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *server) listApprovals(c *gin.Context) {
	page, pageSize := pagination(c)
	operations, err := s.repo.ListOperations(c.Request.Context(), store.OperationFilter{
		Statuses: []string{operations.StatusPendingApproval},
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "list_failed", "读取审批队列失败")
		return
	}
	c.JSON(http.StatusOK, operations)
}

type decisionRequest struct {
	Reason string `json:"reason"`
}

func (s *server) approveOperation(c *gin.Context) {
	s.decideOperation(c, true)
}

func (s *server) rejectOperation(c *gin.Context) {
	s.decideOperation(c, false)
}

func (s *server) decideOperation(c *gin.Context, approve bool) {
	identity, _ := auth.IdentityFrom(c)
	var request decisionRequest
	if err := decodeOptionalJSON(c, &request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	if !approve && strings.TrimSpace(request.Reason) == "" {
		writeError(c, http.StatusBadRequest, "reason_required", "拒绝操作必须填写理由")
		return
	}
	operation, err := s.applyDecision(c.Request.Context(), identity, c.Param("id"), approve, strings.TrimSpace(request.Reason))
	if err != nil {
		writeDecisionError(c, err)
		return
	}
	c.JSON(http.StatusOK, operation)
}

func (s *server) applyDecision(
	ctx context.Context,
	identity auth.Identity,
	operationID string,
	approve bool,
	reason string,
) (store.Operation, error) {
	operation, err := s.repo.DecideOperation(ctx, store.Decision{
		OperationID:  operationID,
		ApproverID:   identity.UserID,
		ApproverName: identity.Name,
		Approve:      approve,
		Reason:       reason,
	})
	if err != nil {
		return store.Operation{}, err
	}
	if approve && s.opts.Executor != nil {
		executed, execErr := s.opts.Executor.ExecuteOperation(ctx, operation.ID)
		if execErr != nil {
			slog.Error("trigger approved operation", "operation", operation.ID, "error", execErr)
			failed, failureErr := s.recordApprovalExecutionFailure(ctx, operation.ID, execErr)
			if failureErr != nil {
				slog.Error("record unexecuted approval failure", "operation", operation.ID, "error", failureErr)
				return store.Operation{}, fmt.Errorf("record approved execution failure: %w", failureErr)
			}
			s.publishOperationUpdate(ctx, failed.ID)
			return failed, nil
		}
		operation = executed
	}
	s.publishOperationUpdate(ctx, operation.ID)
	return operation, nil
}

func writeDecisionError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(c, http.StatusNotFound, "not_found", "操作不存在")
	case errors.Is(err, store.ErrSelfApproval):
		writeError(c, http.StatusForbidden, "self_approval_forbidden", "不能审批自己发起的操作")
	case errors.Is(err, store.ErrReasonNeeded):
		writeError(c, http.StatusBadRequest, "reason_required", "拒绝操作必须填写理由")
	case errors.Is(err, store.ErrConflict):
		writeError(c, http.StatusConflict, "invalid_state", "操作已处理或当前状态不可审批")
	default:
		writeError(c, http.StatusInternalServerError, "decision_failed", "审批操作失败")
	}
}

func (s *server) recordApprovalExecutionFailure(ctx context.Context, operationID string, cause error) (store.Operation, error) {
	executing, err := s.repo.TransitionOperation(ctx, operationID, operations.StatusApproved, operations.StatusExecuting, nil, nil)
	if err != nil {
		slog.Error("transition unexecuted approval", "operation", operationID, "error", err)
		return store.Operation{}, err
	}
	result := store.OperationResult{
		Summary:    "审批已记录、执行未触发",
		Error:      cause.Error(),
		StartedAt:  executing.StartedAt,
		FinishedAt: executing.StartedAt,
	}
	failed, err := s.repo.SetOperationResult(ctx, executing.ID, operations.StatusFailed, result)
	if err != nil {
		slog.Error("record approval execution failure", "operation", operationID, "error", err)
		return store.Operation{}, err
	}
	return failed, nil
}

func (s *server) getAutoExecution(c *gin.Context) {
	settings, err := s.repo.GetAutoExecution(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "读取自治设置失败")
		return
	}
	c.JSON(http.StatusOK, settings)
}

func (s *server) putAutoExecution(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var settings store.AutoExecution
	if err := c.ShouldBindJSON(&settings); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "自治设置格式不正确")
		return
	}
	if settings.Whitelist == nil {
		settings.Whitelist = []store.WhitelistRule{}
	}
	settings, validationErr := normalizeAutoExecution(identity, settings)
	if validationErr != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", validationErr.Error())
		return
	}
	saved, err := s.repo.SaveAutoExecution(c.Request.Context(), settings)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "保存自治设置失败")
		return
	}
	c.JSON(http.StatusOK, saved)
}

func pagination(c *gin.Context) (int, int) {
	page := queryInt(c, "page", 1)
	if page < 1 {
		page = 1
	}
	pageSize := queryInt(c, "page_size", 20)
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func queryInt(c *gin.Context, key string, fallback int) int {
	raw := c.Query(key)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func queryDuration(c *gin.Context, key string) (time.Duration, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return 0, nil
	}
	return time.ParseDuration(raw)
}

func decodeOptionalJSON(c *gin.Context, target any) error {
	err := c.ShouldBindJSON(target)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"code":    code,
			"message": message,
		},
	})
}

func cors(origins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(origins))
	for _, origin := range origins {
		origin = strings.TrimSpace(origin)
		if origin != "" {
			allowed[origin] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Vary", "Origin")
				c.Header("Access-Control-Allow-Credentials", "true")
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
				c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
