package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/kube"
	"k8s-platform/internal/operations"
	"k8s-platform/internal/store"
)

func (s *Server) handleWriteToolCall(
	w http.ResponseWriter,
	r *http.Request,
	id json.RawMessage,
	current principal,
	tool string,
	arguments json.RawMessage,
) {
	plan, decision, err := operations.ParseWriteArgumentsDetailed(tool, arguments)
	if err != nil {
		if decision.Outcome == operations.OutcomeInvalidParams {
			writeRPCResult(w, id, toolError(err.Error()))
			return
		}
		writeRPCResult(w, id, toolError(err.Error()))
		return
	}

	args := writeArguments(arguments)
	target, targetErr := s.resolveWriteTarget(r.Context(), args.TargetID)
	if targetErr != nil && current.Mode != auth.SessionModeDiagnose {
		writeRPCResult(w, id, toolError(targetErr.Error()))
		return
	}
	if targetErr != nil {
		plan.Params = normalizeWriteParams(tool, plan.Params, targetErr.Error())
	}

	incidentID := incidentIDFromWriteArguments(arguments)
	if current.Mode == auth.SessionModeDiagnose {
		decision = operations.ModeRejection(tool, string(current.Mode))
	}
	input := store.OperationInput{
		Tool:            tool,
		Params:          plan.Params,
		Target:          json.RawMessage(`{}`),
		Initiator:       current.Initiator.String(),
		IncidentID:      incidentID,
		Risk:            operations.RiskHigh,
		HighRisk:        boolPointer(true),
		GuardrailStatus: decision.Status,
		GuardrailReason: decision.Reason,
		TargetID:        target.ID,
		TargetName:      target.Name,
	}
	if incidentID != nil {
		input.DiagnosisID = args.DiagnosisID
		input.RemediationIndex = args.RemediationIndex
	}
	auto := false
	if current.Mode != auth.SessionModeDiagnose {
		settings, settingsErr := s.repo.GetAutoExecution(r.Context())
		if settingsErr != nil {
			s.log.Error("read auto execution settings", "tool", tool, "error", settingsErr)
		} else {
			auto = operations.ShouldAutoExecute(settings.Enabled, settings.AutoRules(), tool, plan.Params)
		}
	}
	input.Auto = auto

	if current.Mode == auth.SessionModeDiagnose {
		message := decision.Reason
		initialStatus, statusErr := operations.InitialStatus(operations.EntryDiagnoseMode, false)
		if statusErr != nil {
			writeRPCError(w, id, -32603, statusErr.Error())
			return
		}
		input.Status = initialStatus
		input.Result = &store.OperationResult{Summary: "操作被拒绝", Error: message}
		operation, createErr := s.repo.CreateOperation(r.Context(), input)
		if createErr != nil {
			s.log.Error("record diagnose write rejection", "tool", tool, "error", createErr)
			writeRPCError(w, id, -32603, "无法记录操作审计")
			return
		}
		writeRPCResult(w, id, operationResponse(operation, message, true))
		return
	}

	entry := operations.EntryApproval
	if auto {
		entry = operations.EntryAutoApproval
	}
	initialStatus, statusErr := operations.InitialStatus(entry, auto)
	if statusErr != nil {
		writeRPCError(w, id, -32603, statusErr.Error())
		return
	}
	input.Status = initialStatus
	if !decision.Passed() {
		input.Status = operations.StatusFailed
		input.Result = &store.OperationResult{Summary: "操作被拒绝", Error: decision.Reason}
	}
	operation, createErr := s.repo.CreateOperation(r.Context(), input)
	if createErr != nil {
		s.log.Error("record pending write operation", "tool", tool, "error", createErr)
		writeRPCError(w, id, -32603, "无法记录操作审计")
		return
	}
	if !decision.Passed() {
		writeRPCResult(w, id, operationResponse(operation, decision.Reason, false))
		return
	}
	if auto {
		executed, execErr := s.executeApproved(r.Context(), operation)
		if execErr != nil {
			s.log.Error("execute auto-approved operation", "operation", operation.ID, "error", execErr)
			writeRPCError(w, id, -32603, "自动执行结果写入失败")
			return
		}
		writeRPCResult(w, id, operationResponse(executed, "命中低风险白名单，已自动执行", false))
		return
	}
	writeRPCResult(w, id, operationResponse(operation, "操作已创建并等待审批", true))
}

type writeCallArguments struct {
	TargetID         string `json:"target_id"`
	IncidentID       string `json:"incident_id"`
	DiagnosisID      string `json:"diagnosis_id"`
	RemediationIndex *int   `json:"remediation_index"`
}

func writeArguments(arguments json.RawMessage) writeCallArguments {
	var args writeCallArguments
	_ = json.Unmarshal(arguments, &args)
	args.TargetID = strings.TrimSpace(args.TargetID)
	args.IncidentID = strings.TrimSpace(args.IncidentID)
	args.DiagnosisID = strings.TrimSpace(args.DiagnosisID)
	return args
}

func incidentIDFromWriteArguments(arguments json.RawMessage) *string {
	incidentID := writeArguments(arguments).IncidentID
	if incidentID == "" {
		return nil
	}
	return &incidentID
}

func normalizeWriteParams(tool string, params json.RawMessage, message string) json.RawMessage {
	var value map[string]any
	_ = json.Unmarshal(params, &value)
	if value == nil {
		value = map[string]any{}
	}
	value["_validation_error"] = tool + ": " + message
	encoded, err := json.Marshal(value)
	if err != nil {
		return params
	}
	return encoded
}

func boolPointer(value bool) *bool {
	return &value
}

func operationResponse(operation store.Operation, message string, requiresApproval bool) toolResult {
	result := toolSuccess(map[string]any{
		"operation_id":      operation.ID,
		"status":            operation.Status,
		"message":           message,
		"requires_approval": requiresApproval,
		"guardrail_status":  operation.GuardrailStatus,
		"auto":              operation.Auto,
	})
	if operation.Status == operations.StatusFailed {
		result.IsError = true
		result.Content = []map[string]any{{"type": "text", "text": message}}
	}
	return result
}

func (s *Server) resolveWriteTarget(ctx context.Context, targetID string) (store.Target, error) {
	return resolveClusterTarget(ctx, s.opts.Targets, s.effectiveTargetID(ctx, targetID))
}

func (s *Server) handleInternalExecute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	current, _ := r.Context().Value(principalContextKey{}).(principal)
	if current.Initiator != operations.SystemInitiator {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	operationID := strings.TrimPrefix(r.URL.Path, "/internal/operations/")
	operationID = strings.TrimSuffix(operationID, "/execute")
	operationID = strings.Trim(operationID, "/")
	if operationID == "" || strings.Contains(operationID, "/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "operation not found"})
		return
	}

	operation, err := s.repo.GetOperation(r.Context(), operationID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "operation not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取操作失败"})
		return
	}
	if !operations.IsWriteTool(operation.Tool) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "只读操作不能通过执行器触发"})
		return
	}
	if operation.Status != operations.StatusApproved {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "操作未处于 approved 状态"})
		return
	}

	executed, err := s.executeApproved(r.Context(), operation)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "操作执行失败"})
		return
	}
	writeJSON(w, http.StatusOK, executed)
}

func (s *Server) executeApproved(ctx context.Context, operation store.Operation) (store.Operation, error) {
	executing, err := s.repo.TransitionOperation(ctx, operation.ID, operations.StatusApproved, operations.StatusExecuting, nil, nil)
	if err != nil {
		return store.Operation{}, err
	}
	result := s.executeApprovedOperation(ctx, executing)
	status := operations.StatusSucceeded
	if result.Error != "" {
		status = operations.StatusFailed
	}
	saved, err := s.repo.SetOperationResult(ctx, executing.ID, status, result)
	if err != nil {
		s.log.Error("write operation result", "operation", executing.ID, "error", err)
		return store.Operation{}, err
	}
	return saved, nil
}

func (s *Server) executeApprovedOperation(ctx context.Context, operation store.Operation) store.OperationResult {
	var result store.OperationResult
	var failure string
	execution, err := s.prepareExecution(ctx, operation)
	if err != nil {
		failure = err.Error()
	} else if s.opts.Executor == nil {
		failure = "集群执行器未配置"
	} else {
		executionResult, execErr := s.opts.Executor.Execute(ctx, *execution)
		if execErr != nil {
			failure = execErr.Error()
		} else {
			result.Summary = executionResult.Summary
			result.Detail = executionResult.Detail
			result.StartedAt = operation.StartedAt
			result.FinishedAt = operation.FinishedAt
			return result
		}
	}
	result.Summary = "操作执行失败"
	result.Error = failure
	result.StartedAt = operation.StartedAt
	result.FinishedAt = operation.FinishedAt
	return result
}

func (s *Server) prepareExecution(ctx context.Context, operation store.Operation) (*kube.ExecutionRequest, error) {
	if _, err := operations.ParseWriteArguments(operation.Tool, operation.Params); err != nil {
		return nil, err
	}
	args := writeArguments(operation.Params)
	target, err := s.resolveWriteTarget(ctx, operation.TargetID)
	if err != nil && target.ID == "" {
		target, err = s.resolveWriteTarget(ctx, args.TargetID)
	}
	if err != nil {
		return nil, err
	}
	return &kube.ExecutionRequest{
		Tool:        operation.Tool,
		Kubeconfig:  target.KubeconfigPath,
		KubeContext: target.KubeContext,
		Params:      operation.Params,
	}, nil
}
