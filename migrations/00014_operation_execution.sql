-- +goose Up
ALTER TABLE operations
    ADD COLUMN risk text NOT NULL DEFAULT 'read',
    ADD COLUMN high_risk boolean NOT NULL DEFAULT false,
    ADD COLUMN guardrail_status text NOT NULL DEFAULT 'not_checked',
    ADD COLUMN guardrail_reason text,
    ADD COLUMN target_id text,
    ADD COLUMN target_name text,
    ADD COLUMN diagnosis_id text,
    ADD COLUMN remediation_index integer,
    ADD COLUMN started_at timestamptz,
    ADD COLUMN finished_at timestamptz,
    ADD COLUMN structured_result jsonb,
    ADD COLUMN approval_decision text,
    ADD COLUMN approval_reason text,
    ADD COLUMN approval_approver_id uuid,
    ADD COLUMN approval_approver_name text,
    ADD COLUMN approval_decided_at timestamptz;

UPDATE operations
SET risk = CASE WHEN tool IN (
        'scale_workload', 'restart_workload', 'delete_pod', 'rollback_workload', 'exec_in_pod'
    ) THEN 'high_risk' ELSE 'read' END,
    high_risk = tool IN (
        'scale_workload', 'restart_workload', 'delete_pod', 'rollback_workload', 'exec_in_pod'
    ),
    guardrail_status = CASE
        WHEN status = 'failed' THEN 'blocked'
        ELSE 'passed'
    END,
    started_at = CASE WHEN status IN ('executing', 'succeeded', 'failed') THEN updated_at END,
    finished_at = CASE WHEN status IN ('succeeded', 'failed') THEN updated_at END;

ALTER TABLE operations
    ADD CONSTRAINT operations_risk_check CHECK (risk IN ('read', 'write', 'high_risk')),
    ADD CONSTRAINT operations_guardrail_status_check CHECK (
        guardrail_status IN ('passed', 'blocked', 'not_checked')
    ),
    ADD CONSTRAINT operations_approval_decision_check CHECK (
        approval_decision IS NULL OR approval_decision IN ('approved', 'rejected')
    );

UPDATE operations o
SET approval_decision = a.decision,
    approval_reason = a.reason,
    approval_approver_id = a.approver_id,
    approval_approver_name = COALESCE(u.display_name, ''),
    approval_decided_at = a.created_at
FROM (
    SELECT DISTINCT ON (operation_id)
        operation_id, decision, reason, approver_id, created_at
    FROM approvals
    ORDER BY operation_id, created_at DESC, id DESC
) a
LEFT JOIN users u ON u.id = a.approver_id
WHERE o.id = a.operation_id;

CREATE INDEX operations_tool_created_idx ON operations (tool, created_at DESC);
CREATE INDEX operations_incident_created_idx ON operations (incident_id, created_at DESC);
CREATE INDEX operations_target_id_idx ON operations (target_id);
CREATE INDEX operations_params_namespace_idx ON operations ((params->>'namespace'));

-- +goose Down
DROP INDEX operations_params_namespace_idx;
DROP INDEX operations_target_id_idx;
DROP INDEX operations_incident_created_idx;
DROP INDEX operations_tool_created_idx;

ALTER TABLE operations
    DROP CONSTRAINT operations_approval_decision_check,
    DROP CONSTRAINT operations_guardrail_status_check,
    DROP CONSTRAINT operations_risk_check,
    DROP COLUMN approval_decided_at,
    DROP COLUMN approval_approver_name,
    DROP COLUMN approval_approver_id,
    DROP COLUMN approval_reason,
    DROP COLUMN approval_decision,
    DROP COLUMN structured_result,
    DROP COLUMN finished_at,
    DROP COLUMN started_at,
    DROP COLUMN remediation_index,
    DROP COLUMN diagnosis_id,
    DROP COLUMN target_name,
    DROP COLUMN target_id,
    DROP COLUMN guardrail_reason,
    DROP COLUMN guardrail_status,
    DROP COLUMN high_risk,
    DROP COLUMN risk;
