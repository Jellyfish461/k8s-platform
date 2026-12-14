package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/store"
)

type notificationActionRequest struct {
	Reason string `json:"reason"`
}

func (s *server) getNotificationSettings(c *gin.Context) {
	settings, err := s.repo.GetNotificationSettings(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "读取通知设置失败")
		return
	}
	c.JSON(http.StatusOK, settings)
}

func (s *server) putNotificationSettings(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var settings store.NotificationSettings
	if err := c.ShouldBindJSON(&settings); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "通知设置格式不正确")
		return
	}
	settings.WebhookURL = strings.TrimSpace(settings.WebhookURL)
	settings.ApproverID = strings.TrimSpace(settings.ApproverID)
	if settings.TimeoutSeconds == 0 {
		settings.TimeoutSeconds = 5
	}
	if settings.EscalationAfterMinutes == 0 {
		settings.EscalationAfterMinutes = 30
	}
	if settings.ReminderIntervalMinutes == 0 {
		settings.ReminderIntervalMinutes = 30
	}
	if settings.TimeoutSeconds < 1 || settings.TimeoutSeconds > 60 {
		writeError(c, http.StatusBadRequest, "invalid_request", "超时必须在 1 到 60 秒之间")
		return
	}
	if settings.EscalationAfterMinutes < 1 || settings.EscalationAfterMinutes > 10080 {
		writeError(c, http.StatusBadRequest, "invalid_request", "升级时限必须在 1 到 10080 分钟之间")
		return
	}
	if settings.ReminderIntervalMinutes < 1 || settings.ReminderIntervalMinutes > 10080 {
		writeError(c, http.StatusBadRequest, "invalid_request", "提醒间隔必须在 1 到 10080 分钟之间")
		return
	}
	if settings.Enabled {
		if err := validateWebhookURL(settings.WebhookURL); err != nil {
			writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	if settings.ApproverID != "" {
		approver, err := s.repo.FindUserByID(c.Request.Context(), settings.ApproverID)
		if errors.Is(err, store.ErrNotFound) {
			writeError(c, http.StatusBadRequest, "invalid_request", "通知审批人不存在")
			return
		}
		if err != nil {
			writeError(c, http.StatusInternalServerError, "settings_failed", "读取通知审批人失败")
			return
		}
		if approver.Role != auth.RoleAdmin && approver.Role != auth.RoleApprover {
			writeError(c, http.StatusBadRequest, "invalid_request", "通知审批人必须具有审批权限")
			return
		}
		settings.ApproverName = approver.DisplayName
	}
	saved, err := s.repo.SaveNotificationSettings(c.Request.Context(), settings, identity.UserID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "settings_failed", "保存通知设置失败")
		return
	}
	c.JSON(http.StatusOK, saved)
}

func validateWebhookURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("Webhook 地址必须是合法的 http 或 https URL")
	}
	return nil
}

func (s *server) notificationAction(c *gin.Context) {
	if s.opts.NotificationTokens == nil {
		writeError(c, http.StatusServiceUnavailable, "not_configured", "通知动作未配置")
		return
	}
	claims, err := s.opts.NotificationTokens.Verify(c.Param("token"))
	if errors.Is(err, notify.ErrExpiredToken) {
		writeError(c, http.StatusGone, "expired_token", "通知动作已过期")
		return
	}
	if err != nil {
		writeError(c, http.StatusUnauthorized, "invalid_token", "通知动作无效")
		return
	}
	stored, err := s.repo.ConsumeNotificationAction(c.Request.Context(), claims.JTI)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusConflict, "action_used", "通知动作已使用或已失效")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "action_failed", "读取通知动作失败")
		return
	}
	if stored.OperationID != claims.OperationID || stored.ApproverID != claims.ApproverID || stored.Action != claims.Action {
		writeError(c, http.StatusUnauthorized, "invalid_token", "通知动作与记录不一致")
		return
	}
	user, err := s.repo.FindUserByID(c.Request.Context(), stored.ApproverID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusForbidden, "approver_missing", "通知审批人不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "action_failed", "读取通知审批人失败")
		return
	}
	if user.Role != auth.RoleAdmin && user.Role != auth.RoleApprover {
		writeError(c, http.StatusForbidden, "approver_forbidden", "通知审批人没有审批权限")
		return
	}
	var request notificationActionRequest
	if err := decodeOptionalJSON(c, &request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "请求内容格式不正确")
		return
	}
	approve := stored.Action == "approve"
	reason := strings.TrimSpace(request.Reason)
	if reason == "" {
		if approve {
			reason = "通过通知批准"
		} else {
			reason = "通过通知拒绝"
		}
	}
	identity := auth.Identity{
		UserID: user.ID, Email: user.Email, Name: user.DisplayName, Role: user.Role,
	}
	operation, err := s.applyDecision(c.Request.Context(), identity, stored.OperationID, approve, reason)
	if err != nil {
		writeDecisionError(c, err)
		return
	}
	c.JSON(http.StatusOK, operation)
}

func (s *server) runApprovalEscalator(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.escalatePendingApprovals(ctx)
		}
	}
}

func (s *server) escalatePendingApprovals(ctx context.Context) {
	settings, err := s.repo.GetNotificationSettings(ctx)
	if err != nil || !settings.Enabled {
		return
	}
	now := time.Now().UTC()
	createdBefore := now.Add(-time.Duration(settings.EscalationAfterMinutes) * time.Minute)
	escalatedBefore := now.Add(-time.Duration(settings.ReminderIntervalMinutes) * time.Minute)
	operations, err := s.repo.ListApprovalsToEscalate(ctx, createdBefore, escalatedBefore)
	if err != nil {
		slog.Warn("list approvals to escalate failed", "error", err)
		return
	}
	for _, operation := range operations {
		s.opts.Notifier.Notify(ctx, notify.Event{
			Type:        notify.TypeApprovalEscalated,
			OperationID: operation.ID,
			IncidentID:  incidentIDValue(operation.IncidentID),
			TargetID:    operation.TargetID,
			TargetName:  operation.TargetName,
			Title:       "待审批升级：" + operation.Tool,
			Summary:     "操作 " + operation.ID + " 已等待超过 " + formatWait(now.Sub(operation.CreatedAt)),
			Risk:        operation.Risk,
		})
		if err := s.repo.MarkApprovalEscalated(ctx, operation.ID); err != nil {
			slog.Warn("mark approval escalated failed", "operation", operation.ID, "error", err)
		}
	}
}

func formatWait(value time.Duration) string {
	if value >= time.Hour {
		return time.Duration(value.Round(time.Minute)).String()
	}
	return time.Duration(value.Round(time.Second)).String()
}

func incidentIDValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
