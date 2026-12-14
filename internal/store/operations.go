package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/operations"
)

const operationSelect = `
	SELECT
		o.id, o.tool, o.params, o.target, o.initiator, o.incident_id, o.status,
		o.result, o.structured_result, o.risk, o.high_risk, o.target_id, o.target_name,
		o.guardrail_status, COALESCE(o.guardrail_reason, ''), COALESCE(o.diagnosis_id, ''),
		o.remediation_index, COALESCE(o.remediation_id, ''), COALESCE(o.effectiveness, ''),
		o.effectiveness_detail, COALESCE(o.policy_note, ''),
		o.approval_notified_at, o.escalated_at,
		o.approval_decision, COALESCE(o.approval_reason, ''),
		o.approval_approver_id, COALESCE(o.approval_approver_name, ''), o.approval_decided_at,
		o.auto, o.created_at, o.updated_at, o.started_at, o.finished_at,
		u.email, u.display_name, u.role, u.created_at
	FROM operations o
	LEFT JOIN users u ON u.id = o.approval_approver_id
`

func (p *Postgres) ListOperations(ctx context.Context, filter OperationFilter) (OperationPage, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.PageSize < 1 {
		filter.PageSize = 20
	}
	if filter.PageSize > 200 {
		filter.PageSize = 200
	}

	where, args := buildOperationWhere(filter)
	var total int
	if err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM operations o`+where, args...).Scan(&total); err != nil {
		return OperationPage{}, fmt.Errorf("count operations: %w", err)
	}

	queryArgs := append(append([]any{}, args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	rows, err := p.db.QueryContext(ctx, operationSelect+where+fmt.Sprintf(
		" ORDER BY o.created_at DESC, o.id DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2,
	), queryArgs...)
	if err != nil {
		return OperationPage{}, fmt.Errorf("list operations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Operation, 0)
	for rows.Next() {
		operation, scanErr := scanOperation(rows)
		if scanErr != nil {
			return OperationPage{}, scanErr
		}
		items = append(items, operation)
	}
	if err := rows.Err(); err != nil {
		return OperationPage{}, fmt.Errorf("list operations: %w", err)
	}
	return OperationPage{Items: items, Total: total, Page: filter.Page, PageSize: filter.PageSize}, nil
}

func buildOperationWhere(filter OperationFilter) (string, []any) {
	clauses := make([]string, 0)
	args := make([]any, 0)
	placeholder := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if len(filter.Tools) > 0 {
		clauses = append(clauses, "o.tool = ANY("+placeholder(filter.Tools)+")")
	}
	if len(filter.Statuses) > 0 {
		clauses = append(clauses, "o.status = ANY("+placeholder(filter.Statuses)+")")
	}
	if len(filter.Initiators) > 0 {
		clauses = append(clauses, "o.initiator = ANY("+placeholder(filter.Initiators)+")")
	}
	if filter.IncidentID != "" {
		clauses = append(clauses, "o.incident_id = "+placeholder(filter.IncidentID))
	}
	if filter.TargetID != "" {
		clauses = append(clauses, "o.target_id = "+placeholder(filter.TargetID))
	}
	if filter.Namespace != "" {
		clauses = append(clauses, "o.params->>'namespace' = "+placeholder(filter.Namespace))
	}
	if filter.From != nil {
		clauses = append(clauses, "o.created_at >= "+placeholder(*filter.From))
	}
	if filter.To != nil {
		clauses = append(clauses, "o.created_at <= "+placeholder(*filter.To))
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanOperation(row rowScanner) (Operation, error) {
	var operation Operation
	var params, target, structuredResult []byte
	var effectivenessDetail []byte
	var incidentID, result, guardrailReason, diagnosisID sql.NullString
	var remediationIndex sql.NullInt64
	var approvalDecision, approvalReason, approverID, approverName sql.NullString
	var approvalDecidedAt, startedAt, finishedAt, approvalNotifiedAt, escalatedAt sql.NullTime
	var approverEmail, approverDisplayName sql.NullString
	var approverRole sql.NullString
	var approverCreatedAt sql.NullTime
	err := row.Scan(
		&operation.ID, &operation.Tool, &params, &target, &operation.Initiator,
		&incidentID, &operation.Status, &result, &structuredResult, &operation.Risk,
		&operation.HighRisk, &operation.TargetID, &operation.TargetName,
		&operation.GuardrailStatus, &guardrailReason, &diagnosisID, &remediationIndex,
		&operation.RemediationID, &operation.Effectiveness, &effectivenessDetail, &operation.PolicyNote,
		&approvalNotifiedAt, &escalatedAt,
		&approvalDecision, &approvalReason, &approverID, &approverName, &approvalDecidedAt,
		&operation.Auto, &operation.CreatedAt, &operation.UpdatedAt, &startedAt, &finishedAt,
		&approverEmail, &approverDisplayName, &approverRole, &approverCreatedAt,
	)
	if err != nil {
		return Operation{}, fmt.Errorf("scan operation: %w", err)
	}
	operation.Params = json.RawMessage(params)
	operation.Target = json.RawMessage(target)
	initiator, parseErr := operations.ParseInitiator(operation.Initiator)
	if parseErr == nil {
		operation.InitiatorKind = string(initiator.Kind)
	} else {
		operation.InitiatorKind = "system"
	}
	if len(structuredResult) > 0 {
		var operationResult OperationResult
		if err := json.Unmarshal(structuredResult, &operationResult); err != nil {
			return Operation{}, fmt.Errorf("decode structured operation result: %w", err)
		}
		operation.Result = &operationResult
	}
	if incidentID.Valid {
		operation.IncidentID = &incidentID.String
	}
	if result.Valid {
		summary := result.String
		operation.ResultSummary = &summary
		if operation.Result == nil {
			operation.Result = &OperationResult{Summary: summary}
		}
	}
	operation.GuardrailReason = guardrailReason.String
	operation.DiagnosisID = diagnosisID.String
	if len(effectivenessDetail) > 0 && string(effectivenessDetail) != "{}" {
		if err := json.Unmarshal(effectivenessDetail, &operation.EffectivenessDetail); err != nil {
			return Operation{}, fmt.Errorf("decode operation effectiveness: %w", err)
		}
	}
	operation.ApprovalNotifiedAt = timePointer(approvalNotifiedAt)
	operation.EscalatedAt = timePointer(escalatedAt)
	if remediationIndex.Valid {
		value := int(remediationIndex.Int64)
		operation.RemediationIndex = &value
	}
	if approvalDecision.Valid {
		approval := OperationApproval{Decision: approvalDecision.String, Reason: approvalReason.String}
		if approvalDecidedAt.Valid {
			decidedAt := approvalDecidedAt.Time.UTC()
			approval.CreatedAt = &decidedAt
			approval.DecidedAt = &decidedAt
		}
		if approverID.Valid {
			approval.Approver = &UserSummary{
				ID: approverID.String, Email: approverEmail.String,
				DisplayName: approverDisplayName.String, Role: auth.Role(approverRole.String),
				CreatedAt: approverCreatedAt.Time.UTC(),
			}
		}
		operation.Approval = &approval
	}
	operation.CreatedAt = operation.CreatedAt.UTC()
	operation.UpdatedAt = operation.UpdatedAt.UTC()
	operation.StartedAt = timePointer(startedAt)
	operation.FinishedAt = timePointer(finishedAt)
	return operation, nil
}

func (p *Postgres) GetOperation(ctx context.Context, id string) (Operation, error) {
	row := p.db.QueryRowContext(ctx, operationSelect+` WHERE o.id = $1`, id)
	operation, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	if err != nil {
		return Operation{}, err
	}
	return operation, nil
}

func (p *Postgres) CreateOperation(ctx context.Context, input OperationInput) (Operation, error) {
	if strings.TrimSpace(input.Tool) == "" {
		return Operation{}, errors.New("operation tool is required")
	}
	if strings.TrimSpace(input.Initiator) == "" {
		return Operation{}, errors.New("operation initiator is required")
	}
	if len(input.Params) == 0 {
		input.Params = json.RawMessage(`{}`)
	}
	if len(input.Target) == 0 {
		input.Target = json.RawMessage(`{}`)
	}
	if strings.TrimSpace(input.Status) == "" {
		input.Status, _ = operations.InitialStatus(operations.EntryReadOnlyTool, false)
	}
	if !operations.IsInitialStatus(input.Status) {
		return Operation{}, fmt.Errorf("%w: %q is not an initial operation status", ErrConflict, input.Status)
	}
	if input.Risk == "" {
		input.Risk = operations.RiskRead
	}
	if input.GuardrailStatus == "" {
		input.GuardrailStatus = operations.GuardrailNotSet
	}
	if len(input.Target) == 2 && string(input.Target) == `{}` && (input.TargetID != "" || input.TargetName != "") {
		encoded, err := json.Marshal(map[string]string{"id": input.TargetID, "name": input.TargetName})
		if err != nil {
			return Operation{}, fmt.Errorf("encode operation target: %w", err)
		}
		input.Target = encoded
	}
	var structuredResult any
	if input.Result != nil {
		encoded, err := json.Marshal(input.Result)
		if err != nil {
			return Operation{}, fmt.Errorf("encode operation result: %w", err)
		}
		structuredResult = encoded
		if input.Result.Error != "" {
			input.ResultString = input.Result.Error
		} else {
			input.ResultString = input.Result.Summary
		}
	}

	row := p.db.QueryRowContext(ctx, `
		INSERT INTO operations (
			id, tool, params, target, initiator, incident_id, status, result,
			structured_result, risk, high_risk, target_id, target_name,
			guardrail_status, guardrail_reason, diagnosis_id, remediation_index, remediation_id,
			policy_note, auto,
			started_at, finished_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
			CASE WHEN $7 = $21 THEN now() END,
			CASE WHEN $7 IN ($21, $22, $23) THEN now() END
		)
		RETURNING id`,
		newID("op"), input.Tool, []byte(input.Params), []byte(input.Target), input.Initiator,
		input.IncidentID, input.Status, input.ResultString, structuredResult, input.Risk,
		input.highRisk(), input.TargetID, input.TargetName, input.GuardrailStatus,
		input.GuardrailReason, input.DiagnosisID, input.RemediationIndex,
		input.RemediationID, input.PolicyNote, input.Auto,
		operations.StatusExecuting, operations.StatusSucceeded, operations.StatusFailed,
	)
	var operationID string
	if err := row.Scan(&operationID); err != nil {
		return Operation{}, fmt.Errorf("create operation: %w", err)
	}
	return p.GetOperation(ctx, operationID)
}

func (input OperationInput) highRisk() bool {
	if input.HighRisk != nil {
		return *input.HighRisk
	}
	return input.Risk == operations.RiskHigh
}

func (p *Postgres) CompleteOperation(ctx context.Context, id, status, result string) (Operation, error) {
	return p.TransitionOperation(ctx, id, operations.StatusExecuting, status, &result, nil)
}

func (p *Postgres) TransitionOperation(
	ctx context.Context,
	id string,
	from string,
	to string,
	result *string,
	structuredResult *OperationResult,
) (Operation, error) {
	if !operations.CanTransition(from, to) {
		return Operation{}, fmt.Errorf("%w: %s to %s", ErrConflict, from, to)
	}
	var structured any
	if structuredResult != nil {
		encoded, err := json.Marshal(structuredResult)
		if err != nil {
			return Operation{}, fmt.Errorf("encode structured result: %w", err)
		}
		structured = encoded
	}
	var resultValue any
	if result != nil {
		resultValue = *result
	} else if structuredResult != nil {
		if structuredResult.Error != "" {
			resultValue = structuredResult.Error
		} else {
			resultValue = structuredResult.Summary
		}
	}

	var returnedID string
	query := `
		UPDATE operations
		SET status = $2, result = COALESCE($3, result),
			structured_result = COALESCE($4, structured_result),
			started_at = CASE WHEN $2 = $6 THEN now() ELSE started_at END,
			finished_at = CASE WHEN $2 IN ($6, $7) THEN now() ELSE finished_at END,
			updated_at = now()
		WHERE id = $1 AND status = $5
		RETURNING id`
	row := p.db.QueryRowContext(
		ctx, query, id, to, resultValue, structured, from,
		operations.StatusExecuting, operations.StatusSucceeded,
	)
	err := row.Scan(&returnedID)
	if errors.Is(err, sql.ErrNoRows) {
		current, currentErr := p.GetOperation(ctx, id)
		if errors.Is(currentErr, ErrNotFound) {
			return Operation{}, ErrNotFound
		}
		if currentErr != nil {
			return Operation{}, currentErr
		}
		return Operation{}, fmt.Errorf("%w: current status is %s, expected %s", ErrConflict, current.Status, from)
	}
	if err != nil {
		return Operation{}, fmt.Errorf("transition operation: %w", err)
	}
	if err := p.notifyOperation(ctx, returnedID); err != nil {
		return Operation{}, err
	}
	return p.GetOperation(ctx, returnedID)
}

func (p *Postgres) notifyOperation(ctx context.Context, id string) error {
	if _, err := p.db.ExecContext(ctx, `SELECT pg_notify('operations_updates', $1)`, id); err != nil {
		slog.Warn("notify operation update failed", "operation", id, "error", err)
	}
	return nil
}

func (p *Postgres) SetOperationResult(ctx context.Context, id, status string, result OperationResult) (Operation, error) {
	if status != operations.StatusSucceeded && status != operations.StatusFailed {
		return Operation{}, fmt.Errorf("invalid operation completion status %q", status)
	}
	current, err := p.GetOperation(ctx, id)
	if err != nil {
		return Operation{}, err
	}
	return p.TransitionOperation(ctx, id, current.Status, status, nil, &result)
}

func (p *Postgres) SetOperationEffectiveness(
	ctx context.Context,
	id string,
	effectiveness string,
	detail map[string]any,
) (Operation, error) {
	switch effectiveness {
	case "effective", "ineffective", "unknown":
	default:
		return Operation{}, fmt.Errorf("invalid operation effectiveness %q", effectiveness)
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		return Operation{}, fmt.Errorf("encode operation effectiveness: %w", err)
	}
	if _, err := p.db.ExecContext(ctx, `
		UPDATE operations
		SET effectiveness = $2, effectiveness_detail = $3, updated_at = now()
		WHERE id = $1
	`, id, effectiveness, encoded); err != nil {
		return Operation{}, fmt.Errorf("set operation effectiveness: %w", err)
	}
	if err := p.notifyOperation(ctx, id); err != nil {
		return Operation{}, err
	}
	return p.GetOperation(ctx, id)
}

func (p *Postgres) MarkApprovalNotified(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE operations
		SET approval_notified_at = COALESCE(approval_notified_at, now()), updated_at = now()
		WHERE id = $1
	`, id)
	if err != nil {
		return fmt.Errorf("mark approval notified: %w", err)
	}
	return nil
}

func (p *Postgres) MarkApprovalEscalated(ctx context.Context, id string) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE operations
		SET escalated_at = now(), updated_at = now()
		WHERE id = $1 AND escalated_at IS NULL
	`, id)
	if err != nil {
		return fmt.Errorf("mark approval escalated: %w", err)
	}
	return nil
}

func (p *Postgres) DecideOperation(ctx context.Context, decision Decision) (Operation, error) {
	if !decision.Approve && decision.Reason == "" {
		return Operation{}, ErrReasonNeeded
	}
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return Operation{}, fmt.Errorf("begin decision transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var initiator, status string
	err = tx.QueryRowContext(ctx, `SELECT initiator, status FROM operations WHERE id = $1 FOR UPDATE`, decision.OperationID).Scan(&initiator, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	if err != nil {
		return Operation{}, fmt.Errorf("lock operation: %w", err)
	}
	if initiator == operations.UserInitiator(decision.ApproverID).String() {
		return Operation{}, ErrSelfApproval
	}
	if status != operations.StatusPendingApproval {
		return Operation{}, ErrConflict
	}

	nextStatus := operations.StatusRejected
	decisionLabel := operations.StatusRejected
	if decision.Approve {
		nextStatus = operations.StatusApproved
		decisionLabel = operations.StatusApproved
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO approvals (operation_id, approver_id, decision, reason)
		VALUES ($1, $2, $3, $4)
	`, decision.OperationID, decision.ApproverID, decisionLabel, decision.Reason); err != nil {
		return Operation{}, fmt.Errorf("record approval: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE operations
		SET status = $2,
			approval_decision = $2,
			approval_reason = $3,
			approval_approver_id = $4,
			approval_approver_name = $5,
			approval_decided_at = now(),
			updated_at = now()
		WHERE id = $1 AND status = $6
	`, decision.OperationID, nextStatus, decision.Reason, decision.ApproverID, decision.ApproverName,
		operations.StatusPendingApproval); err != nil {
		return Operation{}, fmt.Errorf("update operation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Operation{}, fmt.Errorf("commit decision: %w", err)
	}
	if err := p.notifyOperation(ctx, decision.OperationID); err != nil {
		return Operation{}, err
	}
	return p.GetOperation(ctx, decision.OperationID)
}
