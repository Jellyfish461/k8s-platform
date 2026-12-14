package store

import (
	"encoding/json"
	"time"

	"k8s-platform/internal/operations"
)

type OperationResult struct {
	Summary    string         `json:"summary"`
	Detail     map[string]any `json:"detail,omitempty"`
	Error      string         `json:"error,omitempty"`
	StartedAt  *time.Time     `json:"started_at,omitempty"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
}

type OperationApproval struct {
	Decision  string       `json:"decision"`
	Approver  *UserSummary `json:"approver,omitempty"`
	Reason    string       `json:"reason"`
	CreatedAt *time.Time   `json:"created_at,omitempty"`
	DecidedAt *time.Time   `json:"decided_at,omitempty"`
}

type Operation struct {
	ID                  string             `json:"id"`
	Tool                string             `json:"tool"`
	Params              json.RawMessage    `json:"params"`
	Target              json.RawMessage    `json:"target"`
	Initiator           string             `json:"initiator"`
	InitiatorKind       string             `json:"initiator_kind"`
	IncidentID          *string            `json:"incident_id,omitempty"`
	Status              string             `json:"status"`
	Result              *OperationResult   `json:"result,omitempty"`
	ResultSummary       *string            `json:"result_summary,omitempty"`
	Risk                string             `json:"risk"`
	HighRisk            bool               `json:"high_risk"`
	TargetID            string             `json:"target_id,omitempty"`
	TargetName          string             `json:"target_name,omitempty"`
	GuardrailStatus     string             `json:"guardrail_status"`
	GuardrailReason     string             `json:"guardrail_reason,omitempty"`
	DiagnosisID         string             `json:"diagnosis_id,omitempty"`
	RemediationIndex    *int               `json:"remediation_index,omitempty"`
	RemediationID       string             `json:"remediation_id,omitempty"`
	Effectiveness       string             `json:"effectiveness,omitempty"`
	EffectivenessDetail map[string]any     `json:"effectiveness_detail,omitempty"`
	PolicyNote          string             `json:"policy_note,omitempty"`
	ApprovalNotifiedAt  *time.Time         `json:"approval_notified_at,omitempty"`
	EscalatedAt         *time.Time         `json:"escalated_at,omitempty"`
	Approval            *OperationApproval `json:"approval,omitempty"`
	Auto                bool               `json:"auto"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
	StartedAt           *time.Time         `json:"started_at,omitempty"`
	FinishedAt          *time.Time         `json:"finished_at,omitempty"`
}

type OperationInput struct {
	Tool             string
	Params           json.RawMessage
	Target           json.RawMessage
	Initiator        string
	IncidentID       *string
	Auto             bool
	Status           string
	TargetID         string
	TargetName       string
	GuardrailStatus  string
	GuardrailReason  string
	DiagnosisID      string
	RemediationIndex *int
	RemediationID    string
	PolicyNote       string
	HighRisk         *bool
	Risk             string
	Result           *OperationResult
	ResultString     string
}

type OperationFilter struct {
	Tools      []string
	Statuses   []string
	Initiators []string
	IncidentID string
	TargetID   string
	Namespace  string
	From       *time.Time
	To         *time.Time
	Page       int
	PageSize   int
}

type Decision struct {
	OperationID  string
	ApproverID   string
	ApproverName string
	Approve      bool
	Reason       string
}

type OperationPage struct {
	Items    []Operation `json:"items"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

type WhitelistRule struct {
	ID           string     `json:"id"`
	Tool         string     `json:"tool"`
	ParamPattern string     `json:"param_pattern,omitempty"`
	Description  string     `json:"description,omitempty"`
	Enabled      bool       `json:"enabled"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
}

func (rule *WhitelistRule) UnmarshalJSON(data []byte) error {
	var payload struct {
		ID            string     `json:"id"`
		Tool          string     `json:"tool"`
		ParamPattern  string     `json:"param_pattern"`
		ParamsPattern string     `json:"params_pattern"`
		Description   string     `json:"description"`
		Enabled       bool       `json:"enabled"`
		CreatedAt     *time.Time `json:"created_at"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return err
	}
	rule.ID = payload.ID
	rule.Tool = payload.Tool
	rule.ParamPattern = payload.ParamPattern
	if rule.ParamPattern == "" {
		rule.ParamPattern = payload.ParamsPattern
	}
	rule.Description = payload.Description
	rule.Enabled = payload.Enabled
	rule.CreatedAt = payload.CreatedAt
	return nil
}

type AutoExecution struct {
	Enabled   bool            `json:"auto_execution_enabled"`
	Whitelist []WhitelistRule `json:"whitelist"`
	UpdatedAt time.Time       `json:"updated_at"`
	UpdatedBy *UserSummary    `json:"updated_by,omitempty"`
}

func (settings AutoExecution) AutoRules() []operations.AutoExecutionRule {
	rules := make([]operations.AutoExecutionRule, 0, len(settings.Whitelist))
	for _, rule := range settings.Whitelist {
		rules = append(rules, operations.AutoExecutionRule{
			ID:           rule.ID,
			Tool:         rule.Tool,
			ParamPattern: rule.ParamPattern,
			Enabled:      rule.Enabled,
		})
	}
	return rules
}
