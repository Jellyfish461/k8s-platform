package store

import (
	"encoding/json"
	"time"

	"k8s-platform/internal/incidents"
)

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
	ResolvedByOperationID string     `json:"resolved_by_operation_id,omitempty"`
	DiagnosisConfirmed    *bool      `json:"diagnosis_confirmed,omitempty"`
	DiagnosisFeedbackNote string     `json:"diagnosis_feedback_note,omitempty"`
	LinksToPrevious       []string   `json:"links_to_previous"`
}

func (incident Incident) CanReceiveSignal() bool {
	return incidents.CanReceiveSignal(incident.Status) &&
		incident.SealedAt == nil &&
		incident.ClosedAt == nil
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
	Incident      Incident                `json:"incident"`
	Signals       []Signal                `json:"signals"`
	Diagnoses     []Diagnosis             `json:"diagnoses"`
	Timeline      []IncidentTimelineEntry `json:"timeline"`
	Operations    []Operation             `json:"operations"`
	KnowledgeRefs []IncidentKnowledgeRef  `json:"knowledge_refs"`
	Changes       []ChangeEvent           `json:"changes,omitempty"`
	ResearchNotes []ResearchNote          `json:"research_notes,omitempty"`
	ActiveRun     *AgentRun               `json:"active_run,omitempty"`
	RuleChanges   []ChangeEvent           `json:"-"`
}

type IncidentKnowledgeRef struct {
	EntryID   string    `json:"entry_id"`
	Title     string    `json:"title"`
	Source    string    `json:"source"`
	Useful    *bool     `json:"useful,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type CloseIncidentFeedback struct {
	DiagnosisConfirmed *bool
	DiagnosisNote      string
	KnowledgeUseful    []KnowledgeFeedback
}

type KnowledgeFeedback struct {
	EntryID string
	Source  string
	Useful  bool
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
	Scope       ScopeRef        `json:"scope"`
	SourceFile  string          `json:"source_file"`
	YAML        string          `json:"yaml"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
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
	SeverityOrder []string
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
