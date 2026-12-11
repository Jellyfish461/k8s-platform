package api

import (
	"context"
	"errors"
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
	"k8s-platform/internal/obs"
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
	Version       string
	CORSOrigins   []string
	InternalToken string
	SessionSigner *auth.SessionSigner
	AgentClient   agentclient.Client
	Converger     *convergence.Service
	Targets       *targets.Service
	Observability IncidentObservability
	Inspections   store.InspectionRepository
	Knowledge     *knowledge.Service
	InspectionRun inspection.Runner
	Executor      OperationExecutor
}

type server struct {
	repo           store.Repository
	signer         *auth.Signer
	converger      *convergence.Service
	inspections    store.InspectionRepository
	knowledge      *knowledge.Service
	inspectionRun  inspection.Runner
	opts           Options
	runMu          sync.Mutex
	runSubscribers map[string]map[chan store.StoredRunEvent]struct{}
}

type operationEventSource interface {
	OperationEvents() <-chan string
}

type operationToolCardFinder interface {
	ListOperationToolCards(ctx context.Context, operationID string) ([]store.Message, error)
}

func NewServer(repo store.Repository, signer *auth.Signer, opts Options) *gin.Engine {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	s := &server{
		repo:          repo,
		signer:        signer,
		converger:     opts.Converger,
		inspections:   opts.Inspections,
		knowledge:     opts.Knowledge,
		inspectionRun: opts.InspectionRun,
		opts:          opts,
	}
	if source, canListen := repo.(operationEventSource); canListen {
		go s.followOperationUpdates(source.OperationEvents())
	}

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(cors(opts.CORSOrigins))
	_ = router.SetTrustedProxies(nil)

	router.GET("/healthz", s.health)

	api := router.Group("/api/v1")
	api.POST("/auth/login", s.login)
	api.POST("/webhooks/alertmanager", s.alertmanagerWebhook)

	internal := api.Group("/internal")
	internal.Use(auth.RequireInternalToken(opts.InternalToken))
	internal.POST("/session-tokens", s.issueSessionToken)
	internal.POST("/inspections/run", s.runInspections)

	authenticated := api.Group("")
	authenticated.Use(auth.RequireBearer(signer))
	authenticated.GET("/auth/me", s.me)
	authenticated.POST("/auth/logout", s.logout)
	authenticated.GET("/incidents", s.listIncidents)
	authenticated.GET("/incidents/:id", s.getIncident)
	authenticated.GET("/incidents/:id/logs", s.getIncidentLogs)
	authenticated.GET("/incidents/:id/metrics", s.getIncidentMetrics)
	authenticated.POST("/incidents/:id/close", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.closeIncident)
	authenticated.GET("/targets", s.listTargets)
	authenticated.GET("/targets/:targetId", s.getTarget)
	authenticated.GET("/targets/:targetId/status", s.getTargetStatus)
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
	authenticated.POST("/targets", auth.RequireRoles(auth.RoleAdmin), s.createTarget)
	authenticated.PATCH("/targets/:targetId", auth.RequireRoles(auth.RoleAdmin), s.updateTarget)
	authenticated.DELETE("/targets/:targetId", auth.RequireRoles(auth.RoleAdmin), s.deleteTarget)
	authenticated.GET("/operations", s.listOperations)
	authenticated.POST("/operations/remediation", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.createRemediationOperation)
	authenticated.GET("/operations/:id", s.getOperation)
	authenticated.GET("/approvals", auth.RequireRoles(auth.RoleAdmin, auth.RoleApprover), s.listApprovals)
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

func (s *server) health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"status":  "ok",
		"service": "platform",
		"version": s.opts.Version,
	})
}

type loginRequest struct {
	Email    string `json:"email" binding:"required,email"`
	Password string `json:"password" binding:"required"`
}

func (s *server) login(c *gin.Context) {
	var request loginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请输入有效的邮箱和密码")
		return
	}

	user, err := s.repo.FindUserByEmail(c.Request.Context(), strings.TrimSpace(request.Email))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusUnauthorized, "invalid_credentials", "邮箱或密码不正确")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "login_failed", "登录服务暂不可用")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, request.Password) {
		writeError(c, http.StatusUnauthorized, "invalid_credentials", "邮箱或密码不正确")
		return
	}

	token, expiresAt, err := s.signer.Sign(auth.Identity{
		UserID: user.ID,
		Email:  user.Email,
		Name:   user.DisplayName,
		Role:   user.Role,
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "token_failed", "登录凭据签发失败")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"token":      token,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
		"user":       userResponse(user),
	})
}

func (s *server) me(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	user, err := s.repo.FindUserByID(c.Request.Context(), identity.UserID)
	if err != nil {
		writeError(c, http.StatusUnauthorized, "unauthorized", "用户不存在或已停用")
		return
	}
	c.JSON(http.StatusOK, userResponse(user))
}

func (s *server) logout(c *gin.Context) {
	c.Status(http.StatusNoContent)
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
	if !validValues(statuses, "pending_approval", "approved", "rejected", "executing", "succeeded", "failed") {
		writeError(c, http.StatusBadRequest, "invalid_request", "status 取值不合法")
		return
	}
	tools := queryList(c, "tool")
	if !validValues(tools, "scale_workload", "restart_workload", "delete_pod", "rollback_workload", "exec_in_pod") {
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
		Statuses: []string{"pending_approval"},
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

	operation, err := s.repo.DecideOperation(c.Request.Context(), store.Decision{
		OperationID:  c.Param("id"),
		ApproverID:   identity.UserID,
		ApproverName: identity.Name,
		Approve:      approve,
		Reason:       strings.TrimSpace(request.Reason),
	})
	if err != nil {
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
		return
	}
	if approve && s.opts.Executor != nil {
		executed, execErr := s.opts.Executor.ExecuteOperation(c.Request.Context(), operation.ID)
		if execErr != nil {
			slog.Error("trigger approved operation", "operation", operation.ID, "error", execErr)
			writeError(c, http.StatusBadGateway, "execution_failed", "操作已批准，但触发执行失败")
			return
		}
		operation = executed
	}
	c.JSON(http.StatusOK, operation)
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

func userResponse(user store.User) gin.H {
	return gin.H{
		"id":           user.ID,
		"email":        user.Email,
		"display_name": user.DisplayName,
		"role":         user.Role,
		"created_at":   user.CreatedAt,
	}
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
