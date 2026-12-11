package store

import (
	"encoding/json"
	"time"

	"k8s-platform/internal/auth"
	"k8s-platform/internal/operations"
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	DisplayName  string    `json:"display_name"`
	Role         auth.Role `json:"role"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type UserSummary struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        auth.Role `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

type RegisterUserInput struct {
	Email        string
	DisplayName  string
	PasswordHash string
}

type UserPage struct {
	Items    []User `json:"items"`
	Total    int    `json:"total"`
	Page     int    `json:"page"`
	PageSize int    `json:"page_size"`
}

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
	ID               string             `json:"id"`
	Tool             string             `json:"tool"`
	Params           json.RawMessage    `json:"params"`
	Target           json.RawMessage    `json:"target"`
	Initiator        string             `json:"initiator"`
	InitiatorKind    string             `json:"initiator_kind"`
	IncidentID       *string            `json:"incident_id,omitempty"`
	Status           string             `json:"status"`
	Result           *OperationResult   `json:"result,omitempty"`
	ResultSummary    *string            `json:"result_summary,omitempty"`
	Risk             string             `json:"risk"`
	HighRisk         bool               `json:"high_risk"`
	TargetID         string             `json:"target_id,omitempty"`
	TargetName       string             `json:"target_name,omitempty"`
	GuardrailStatus  string             `json:"guardrail_status"`
	GuardrailReason  string             `json:"guardrail_reason,omitempty"`
	DiagnosisID      string             `json:"diagnosis_id,omitempty"`
	RemediationIndex *int               `json:"remediation_index,omitempty"`
	Approval         *OperationApproval `json:"approval,omitempty"`
	Auto             bool               `json:"auto"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
	StartedAt        *time.Time         `json:"started_at,omitempty"`
	FinishedAt       *time.Time         `json:"finished_at,omitempty"`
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

type Incident struct {
	ID                    string     `json:"id"`
	Title                 string     `json:"title"`
	Status                string     `json:"status"`
	Severity              string     `json:"severity"`
	GroupKey              string     `json:"group_key"`
	Namespace             string     `json:"namespace,omitempty"`
	Workload              string     `json:"workload,omitempty"`
	Node                  string     `json:"node,omitempty"`
	TargetID              string     `json:"target_id,omitempty"`
	TargetName            string     `json:"target_name,omitempty"`
	SignalCount           int        `json:"signal_count"`
	SuppressedSignalCount int        `json:"suppressed_signal_count"`
	DiagnosisCount        int        `json:"diagnosis_count"`
	OperationCount        int        `json:"operation_count"`
	RootCauseTags         []string   `json:"root_cause_tags"`
	Summary               string     `json:"summary,omitempty"`
	OpenedAt              time.Time  `json:"opened_at"`
	DiagnosedAt           *time.Time `json:"diagnosed_at,omitempty"`
	SealedAt              *time.Time `json:"sealed_at,omitempty"`
	LastSignalAt          time.Time  `json:"last_signal_at"`
	ClosedAt              *time.Time `json:"closed_at,omitempty"`
	Resolution            string     `json:"resolution,omitempty"`
	CloseMethod           string     `json:"close_method,omitempty"`
	LinksToPrevious       []string   `json:"links_to_previous"`
}

type Signal struct {
	ID                    string            `json:"id"`
	IncidentID            string            `json:"incident_id"`
	Kind                  string            `json:"kind"`
	Source                string            `json:"source"`
	Fingerprint           string            `json:"fingerprint"`
	Name                  string            `json:"name"`
	Message               string            `json:"message"`
	Severity              string            `json:"severity"`
	Status                string            `json:"status"`
	Count                 int               `json:"count"`
	Suppressed            bool              `json:"suppressed"`
	SuppressedBy          *string           `json:"suppressed_by,omitempty"`
	SuppressionReason     string            `json:"suppression_reason,omitempty"`
	FingerprintWindowFrom *time.Time        `json:"fingerprint_window_start,omitempty"`
	Labels                map[string]string `json:"labels"`
	Annotations           map[string]string `json:"annotations,omitempty"`
	Namespace             string            `json:"namespace,omitempty"`
	Workload              string            `json:"workload,omitempty"`
	Node                  string            `json:"node,omitempty"`
	Pod                   string            `json:"pod,omitempty"`
	TargetID              string            `json:"target_id,omitempty"`
	FirstSeen             time.Time         `json:"first_seen"`
	LastSeen              time.Time         `json:"last_seen"`
	ResolvedAt            *time.Time        `json:"resolved_at,omitempty"`
	CreatedAt             time.Time         `json:"created_at"`
	RawRef                string            `json:"raw_ref,omitempty"`
	EventRawCount         int               `json:"-"`
}

type IncidentTimelineEntry struct {
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	At       time.Time `json:"at"`
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	Severity string    `json:"severity,omitempty"`
	Actor    string    `json:"actor,omitempty"`
	RefID    string    `json:"ref_id,omitempty"`
	Status   string    `json:"status,omitempty"`
}

type IncidentDetail struct {
	Incident   Incident                `json:"incident"`
	Signals    []Signal                `json:"signals"`
	Diagnoses  []Diagnosis             `json:"diagnoses"`
	Timeline   []IncidentTimelineEntry `json:"timeline"`
	Operations []Operation             `json:"operations"`
}

type Diagnosis struct {
	ID          string               `json:"id"`
	IncidentID  string               `json:"incident_id"`
	Source      string               `json:"source"`
	Summary     string               `json:"summary"`
	RootCauses  []RootCauseCandidate `json:"root_causes"`
	Steps       []DiagnosisStep      `json:"steps"`
	Remediation []Remediation        `json:"remediation"`
	KBRefs      []string             `json:"kb_refs"`
	Model       string               `json:"model,omitempty"`
	RunID       string               `json:"run_id,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
}

type RootCauseCandidate struct {
	Cause      string              `json:"cause"`
	Confidence float64             `json:"confidence"`
	Evidence   []RootCauseEvidence `json:"evidence"`
}

type RootCauseEvidence struct {
	Kind       string     `json:"kind"`
	Summary    string     `json:"summary"`
	Ref        string     `json:"ref,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type DiagnosisStep struct {
	Order       int        `json:"order"`
	Title       string     `json:"title"`
	Detail      string     `json:"detail,omitempty"`
	Tool        string     `json:"tool,omitempty"`
	ToolCallID  string     `json:"tool_call_id,omitempty"`
	OperationID string     `json:"operation_id,omitempty"`
	Status      string     `json:"status"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

type Remediation struct {
	ID               string         `json:"id,omitempty"`
	Title            string         `json:"title,omitempty"`
	Description      string         `json:"description"`
	Tool             string         `json:"tool,omitempty"`
	Params           map[string]any `json:"params,omitempty"`
	Risk             string         `json:"risk,omitempty"`
	RequiresApproval bool           `json:"requires_approval"`
	Status           string         `json:"status"`
	OperationID      string         `json:"operation_id,omitempty"`
}

type RuleRecord struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Enabled     bool            `json:"enabled"`
	Priority    int             `json:"priority"`
	Match       json.RawMessage `json:"match"`
	Cause       string          `json:"cause"`
	Confidence  float64         `json:"confidence"`
	Summary     string          `json:"summary"`
	Steps       json.RawMessage `json:"steps"`
	Remediation json.RawMessage `json:"remediation"`
	KBRefs      json.RawMessage `json:"kb_refs"`
	SourceFile  string          `json:"source_file"`
	YAML        string          `json:"yaml"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type KnowledgeEntry struct {
	ID                string       `json:"id"`
	Type              string       `json:"type"`
	Title             string       `json:"title"`
	Summary           string       `json:"summary"`
	Body              string       `json:"body"`
	Tags              []string     `json:"tags"`
	MiddlewareType    string       `json:"middleware_type,omitempty"`
	IncidentRef       string       `json:"incident_ref,omitempty"`
	Status            string       `json:"status"`
	EmbeddingStatus   string       `json:"embedding_status"`
	EmbeddingError    string       `json:"embedding_error,omitempty"`
	ReferencedByRules []string     `json:"referenced_by_rule_ids"`
	CreatedBy         *UserSummary `json:"created_by,omitempty"`
	CreatedAt         time.Time    `json:"created_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
}

type KnowledgeInput struct {
	Type           string
	Title          string
	Summary        string
	Body           string
	Tags           []string
	MiddlewareType string
	IncidentRef    string
	Status         string
	CreatedBy      string
}

type KnowledgeFilter struct {
	Query          string
	Type           string
	Tag            string
	MiddlewareType string
	IncidentRef    string
	UserID         string
	Role           string
	Status         string
	Embedding      []float32
	Page           int
	PageSize       int
}

type KnowledgePage struct {
	Items    []KnowledgeEntry `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"page_size"`
	Warning  string           `json:"warning,omitempty"`
}

type SuppressionRuleRecord struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Enabled     bool            `json:"enabled"`
	Priority    int             `json:"priority"`
	Trigger     json.RawMessage `json:"trigger"`
	Target      json.RawMessage `json:"target"`
	Scope       string          `json:"scope"`
	Reason      string          `json:"reason"`
	SourceFile  string          `json:"source_file"`
	YAML        string          `json:"yaml"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type SignalSuppression struct {
	SignalID     string
	SuppressedBy string
	Reason       string
}

type IncidentCounts struct {
	Total     int `json:"total"`
	Open      int `json:"open"`
	Diagnosed int `json:"diagnosed"`
	Closed    int `json:"closed"`
	Critical  int `json:"critical"`
	Warning   int `json:"warning"`
	Info      int `json:"info"`
}

type IncidentFilter struct {
	Page          int
	PageSize      int
	From          *time.Time
	To            *time.Time
	Statuses      []string
	Severities    []string
	Namespaces    []string
	Workloads     []string
	Nodes         []string
	TargetID      string
	SignalKinds   []string
	Sources       []string
	RootCauseTags []string
	Query         string
	Sort          string
}

type IncidentPage struct {
	Items     []Incident     `json:"items"`
	Total     int            `json:"total"`
	Page      int            `json:"page"`
	PageSize  int            `json:"page_size"`
	Counts    IncidentCounts `json:"counts"`
	ServerNow time.Time      `json:"server_now"`
}

type AlertInput struct {
	Fingerprint string
	Kind        string
	Source      string
	Count       int
	Name        string
	Message     string
	Summary     string
	Severity    string
	Status      string
	GroupKey    string
	Namespace   string
	Workload    string
	Node        string
	Pod         string
	TargetID    string
	Labels      map[string]string
	Annotations map[string]string
	StartsAt    time.Time
	LastSeen    time.Time
	EndsAt      time.Time
	RawRef      string
}

type AlertIngest struct {
	Incident *Incident
	Signal   Signal
	Resolved bool
}

type TargetSecretRef struct {
	Namespace   string   `json:"namespace,omitempty"`
	Name        string   `json:"name"`
	Keys        []string `json:"keys"`
	Description string   `json:"description,omitempty"`
}

type Target struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Kind           string            `json:"kind"`
	Type           string            `json:"type,omitempty"`
	Address        string            `json:"address,omitempty"`
	Port           int               `json:"port,omitempty"`
	SecretRef      *TargetSecretRef  `json:"secret_ref,omitempty"`
	KubeconfigPath string            `json:"kubeconfig_path,omitempty"`
	PrometheusURL  string            `json:"prometheus_url,omitempty"`
	LokiURL        string            `json:"loki_url,omitempty"`
	Status         string            `json:"status"`
	LastCheckedAt  *time.Time        `json:"last_checked_at,omitempty"`
	LastLatencyMS  int               `json:"-"`
	LastError      string            `json:"last_error,omitempty"`
	Labels         map[string]string `json:"labels"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type TargetInput struct {
	Name           string
	Kind           string
	Type           string
	Address        string
	Port           int
	SecretRef      *TargetSecretRef
	KubeconfigPath string
	PrometheusURL  string
	LokiURL        string
	Labels         map[string]string
}

type TargetFilter struct {
	Kind     string
	Type     string
	Status   string
	Page     int
	PageSize int
}

type TargetPage struct {
	Items    []Target `json:"items"`
	Total    int      `json:"total"`
	Page     int      `json:"page"`
	PageSize int      `json:"page_size"`
}

type InspectionCheck struct {
	ID        string         `json:"id"`
	ReportID  string         `json:"report_id,omitempty"`
	Key       string         `json:"key"`
	Name      string         `json:"name"`
	Status    string         `json:"status"`
	Summary   string         `json:"summary"`
	Detail    string         `json:"detail,omitempty"`
	Metric    string         `json:"metric,omitempty"`
	Observed  *float64       `json:"observed,omitempty"`
	Threshold *float64       `json:"threshold,omitempty"`
	Unit      string         `json:"unit,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type InspectionReport struct {
	ID                 string            `json:"id"`
	TargetID           string            `json:"target_id"`
	TargetName         string            `json:"target_name"`
	TargetType         string            `json:"target_type"`
	Status             string            `json:"status"`
	StartedAt          time.Time         `json:"started_at"`
	FinishedAt         time.Time         `json:"finished_at"`
	CheckCount         int               `json:"check_count"`
	FindingsCount      int               `json:"findings_count"`
	DurationMS         int               `json:"duration_ms"`
	Summary            string            `json:"summary,omitempty"`
	Notes              string            `json:"notes,omitempty"`
	RetentionExpiresAt time.Time         `json:"retention_expires_at"`
	Checks             []InspectionCheck `json:"checks"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

type InspectionReportDetail struct {
	InspectionReport
	Findings []Signal `json:"findings"`
}

type InspectionFinding struct {
	ID        string
	ReportID  string
	CheckID   string
	SignalID  string
	Severity  string
	Resolved  bool
	CreatedAt time.Time
}

type InspectionReportFilter struct {
	TargetID string
	Statuses []string
	From     *time.Time
	To       *time.Time
	Page     int
	PageSize int
}

type InspectionReportPage struct {
	Items    []InspectionReport `json:"items"`
	Total    int                `json:"total"`
	Page     int                `json:"page"`
	PageSize int                `json:"page_size"`
}

type InspectionThreshold struct {
	Warn float64
	Crit float64
}

type TargetCheck struct {
	Key       string  `json:"key"`
	Label     string  `json:"label"`
	Status    string  `json:"status"`
	Value     float64 `json:"value,omitempty"`
	Unit      string  `json:"unit,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
	Message   string  `json:"message,omitempty"`
}

type TargetStatus struct {
	TargetID  string         `json:"target_id"`
	Status    string         `json:"status"`
	CheckedAt time.Time      `json:"checked_at"`
	LatencyMS int            `json:"latency_ms,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Checks    []TargetCheck  `json:"checks"`
	Details   map[string]any `json:"details,omitempty"`
}

type TargetConnectionResult struct {
	TargetID  string    `json:"target_id"`
	OK        bool      `json:"ok"`
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	LatencyMS int       `json:"latency_ms"`
	Message   string    `json:"message"`
}

type EventFilter struct {
	Namespace string
	Pod       string
	From      *time.Time
	To        *time.Time
	Limit     int
}

type EventPage struct {
	Items []Signal `json:"items"`
	Total int      `json:"total"`
}

type PageContext struct {
	Route      string `json:"route"`
	PageTitle  string `json:"page_title"`
	IncidentID string `json:"incident_id,omitempty"`
	TargetID   string `json:"target_id,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type Conversation struct {
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	UserID        string       `json:"user_id"`
	Mode          string       `json:"mode"`
	PageContext   *PageContext `json:"page_context,omitempty"`
	Status        string       `json:"status"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
	LastMessageAt *time.Time   `json:"last_message_at,omitempty"`
	MessageCount  int          `json:"message_count"`
	ActiveRunID   string       `json:"active_run_id,omitempty"`
}

type ConversationPage struct {
	Items    []Conversation `json:"items"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
}

type ConversationInput struct {
	UserID      string       `json:"-"`
	Title       string       `json:"title"`
	Mode        string       `json:"mode"`
	PageContext *PageContext `json:"page_context"`
}

type ToolCall struct {
	ID               string          `json:"id"`
	OperationID      string          `json:"operation_id,omitempty"`
	Tool             string          `json:"tool"`
	Args             json.RawMessage `json:"args"`
	Risk             string          `json:"risk,omitempty"`
	Status           string          `json:"status"`
	RequiresApproval bool            `json:"requires_approval,omitempty"`
	ResultSummary    string          `json:"result_summary,omitempty"`
	Error            string          `json:"error,omitempty"`
	StartedAt        *time.Time      `json:"started_at,omitempty"`
	FinishedAt       *time.Time      `json:"finished_at,omitempty"`
}

type Message struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	Role           string     `json:"role"`
	Content        string     `json:"content"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	RunID          string     `json:"run_id,omitempty"`
	ToolCall       *ToolCall  `json:"tool_call,omitempty"`
	ToolCalls      []ToolCall `json:"tool_calls,omitempty"`
	DiagnosisID    string     `json:"diagnosis_id,omitempty"`
}

type MessagePage struct {
	Items    []Message `json:"items"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
}

type MessageInput struct {
	ID             string     `json:"-"`
	ConversationID string     `json:"-"`
	RunID          string     `json:"-"`
	Role           string     `json:"role"`
	Content        string     `json:"content"`
	Status         string     `json:"status"`
	ToolCall       *ToolCall  `json:"tool_call,omitempty"`
	ToolCalls      []ToolCall `json:"tool_calls,omitempty"`
	DiagnosisID    string     `json:"diagnosis_id,omitempty"`
}

type AgentRun struct {
	ID             string     `json:"id"`
	ConversationID string     `json:"conversation_id"`
	Mode           string     `json:"mode"`
	Status         string     `json:"status"`
	IncidentID     string     `json:"incident_id,omitempty"`
	Prompt         string     `json:"prompt,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	ToolCallCount  int        `json:"tool_call_count"`
	Error          string     `json:"error,omitempty"`
	AbortedReason  string     `json:"aborted_reason,omitempty"`
	DiagnosisID    string     `json:"diagnosis_id,omitempty"`
}

type RunEventPayload struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type StoredRunEvent struct {
	RunID   string          `json:"run_id"`
	Seq     int64           `json:"seq"`
	Type    string          `json:"type"`
	At      time.Time       `json:"at"`
	Payload json.RawMessage `json:"payload"`
}
