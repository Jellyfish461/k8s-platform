package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/notify"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/policy"
	"k8s-platform/internal/remediation"
	"k8s-platform/internal/store"
)

type createOperationRequest struct {
	IncidentID       string         `json:"incident_id" binding:"required"`
	DiagnosisID      string         `json:"diagnosis_id" binding:"required"`
	RemediationIndex *int           `json:"remediation_index" binding:"required"`
	Tool             string         `json:"tool" binding:"required"`
	TargetID         string         `json:"target_id"`
	Params           map[string]any `json:"params" binding:"required"`
	ExpectedEffect   string         `json:"expected_effect"`
}

func (s *server) getOperation(c *gin.Context) {
	operation, err := s.repo.GetOperation(c.Request.Context(), c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "操作不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取操作详情失败")
		return
	}
	c.JSON(http.StatusOK, operation)
}

func (s *server) createRemediationOperation(c *gin.Context) {
	identity, _ := auth.IdentityFrom(c)
	var request createOperationRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "处置请求格式不正确")
		return
	}
	params, err := jsonMarshalMap(request.Params)
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", "处置参数必须是 JSON 对象")
		return
	}
	plan, decision, err := operations.ParseWriteArgumentsDetailed(request.Tool, params)
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_params", err.Error())
		return
	}
	if request.RemediationIndex == nil || *request.RemediationIndex < 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "remediation_index 必须是非负整数")
		return
	}

	detail, err := s.repo.GetIncident(c.Request.Context(), request.IncidentID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "故障不存在")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "read_failed", "读取故障失败")
		return
	}
	var diagnosis *store.Diagnosis
	for index := range detail.Diagnoses {
		if detail.Diagnoses[index].ID == request.DiagnosisID {
			diagnosis = &detail.Diagnoses[index]
			break
		}
	}
	if diagnosis == nil || *request.RemediationIndex >= len(diagnosis.Remediation) {
		writeError(c, http.StatusBadRequest, "invalid_request", "诊断处置建议不存在")
		return
	}
	proposal := diagnosis.Remediation[*request.RemediationIndex]
	if proposal.Tool != request.Tool {
		writeError(c, http.StatusBadRequest, "invalid_request", "处置建议工具与请求不一致")
		return
	}
	if proposal.ID != "" {
		definition, found := remediation.Lookup(proposal.ID)
		if !found || definition.Tool != request.Tool {
			writeError(c, http.StatusBadRequest, "invalid_request", "处置建议引用了无效的处置定义")
			return
		}
	}

	targetID := firstNonEmpty(request.TargetID, detail.Incident.TargetID)
	target, err := s.resolveOperationTarget(c.Request.Context(), targetID)
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if !decision.Passed() {
		blocked, createErr := s.repo.CreateOperation(c.Request.Context(), store.OperationInput{
			Tool: request.Tool, Params: plan.Params, Target: jsonRawTarget(target),
			Initiator: operations.UserInitiator(identity.UserID).String(), IncidentID: &detail.Incident.ID,
			Status: operations.StatusFailed, TargetID: target.ID, TargetName: target.Name,
			GuardrailStatus: decision.Status, GuardrailReason: decision.Reason,
			DiagnosisID: diagnosis.ID, RemediationIndex: request.RemediationIndex,
			RemediationID: proposal.ID,
			Risk:          operations.RiskHigh, HighRisk: boolPointer(true),
			Result: &store.OperationResult{Summary: "操作被拒绝", Error: decision.Reason},
		})
		if createErr != nil {
			slog.Error("record blocked operation", "tool", request.Tool, "error", createErr)
			writeError(c, http.StatusInternalServerError, "audit_failed", "无法记录护栏拦截")
			return
		}
		if cardErr := s.repo.CreateDiagnosisOperationToolCard(c.Request.Context(), diagnosis.ID, blocked); cardErr != nil {
			slog.Error("create blocked operation tool card", "operation", blocked.ID, "error", cardErr)
		}
		writeError(c, http.StatusForbidden, "guardrail_blocked", decision.Reason)
		return
	}
	initialStatus, statusErr := operations.InitialStatus(operations.EntryApproval, false)
	if statusErr != nil {
		writeError(c, http.StatusInternalServerError, "operation_failed", statusErr.Error())
		return
	}
	policyNote := ""
	if changePolicy, policyErr := s.repo.GetChangePolicy(c.Request.Context()); policyErr == nil {
		if window, frozen := policy.ActiveFreeze(changePolicy, target.ID, plan.Namespace, time.Now().UTC()); frozen {
			policyNote = "冻结期"
			if window.Reason != "" {
				policyNote += "：" + window.Reason
			}
		}
	}
	operation, err := s.repo.CreateOperation(c.Request.Context(), store.OperationInput{
		Tool:             request.Tool,
		Params:           plan.Params,
		Target:           jsonRawTarget(target),
		Initiator:        operations.UserInitiator(identity.UserID).String(),
		IncidentID:       &detail.Incident.ID,
		Status:           initialStatus,
		TargetID:         target.ID,
		TargetName:       target.Name,
		GuardrailStatus:  operations.GuardrailPassed,
		DiagnosisID:      diagnosis.ID,
		RemediationIndex: request.RemediationIndex,
		RemediationID:    proposal.ID,
		PolicyNote:       policyNote,
		Risk:             operations.RiskHigh,
		HighRisk:         boolPointer(true),
	})
	if err != nil {
		writeError(c, http.StatusInternalServerError, "create_failed", "创建操作失败")
		return
	}
	if err := s.repo.CreateDiagnosisOperationToolCard(c.Request.Context(), diagnosis.ID, operation); err != nil {
		slog.Error("create diagnosis operation tool card", "operation", operation.ID, "error", err)
	}
	if s.opts.Notifier != nil && operation.Status == operations.StatusPendingApproval {
		s.opts.Notifier.Notify(c.Request.Context(), notify.ApprovalPendingEvent(operation, detail.Incident.ID))
	}
	c.JSON(http.StatusCreated, operation)
}

func (s *server) resolveOperationTarget(ctx context.Context, targetID string) (store.Target, error) {
	if s.opts.Targets == nil {
		return store.Target{}, fmt.Errorf("目标服务未配置")
	}
	target, err := s.opts.Targets.Get(ctx, targetID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Target{}, fmt.Errorf("目标不存在")
	}
	if err != nil {
		return store.Target{}, fmt.Errorf("读取目标失败")
	}
	if target.Kind != "cluster" {
		return store.Target{}, fmt.Errorf("目标不是 Kubernetes 集群")
	}
	return target, nil
}

func normalizeAutoExecution(identity auth.Identity, settings store.AutoExecution) (store.AutoExecution, error) {
	now := time.Now().UTC()
	for index := range settings.Whitelist {
		rule := &settings.Whitelist[index]
		if strings.TrimSpace(rule.ID) == "" {
			rule.ID = fmt.Sprintf("wl-%d", now.UnixNano()+int64(index))
		}
		rule.ID = strings.TrimSpace(rule.ID)
		rule.Tool = strings.TrimSpace(rule.Tool)
		rule.ParamPattern = strings.TrimSpace(rule.ParamPattern)
		if rule.CreatedAt == nil {
			createdAt := now
			rule.CreatedAt = &createdAt
		}
	}
	settings.UpdatedBy = &store.UserSummary{
		ID:          identity.UserID,
		Email:       identity.Email,
		DisplayName: identity.Name,
		Role:        identity.Role,
	}
	if err := operations.ValidateAutoExecution(settings.Enabled, settings.AutoRules()); err != nil {
		return store.AutoExecution{}, err
	}
	return settings, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func boolPointer(value bool) *bool {
	return &value
}
