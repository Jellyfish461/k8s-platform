package store

import (
	"encoding/json"
	"time"
)

type PageContext struct {
	Route      string `json:"route"`
	PageTitle  string `json:"page_title"`
	IncidentID string `json:"incident_id,omitempty"`
	TargetID   string `json:"target_id,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type Scope struct {
	TargetID   string `json:"target_id,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	IncidentID string `json:"incident_id,omitempty"`
}

type Conversation struct {
	ID            string       `json:"id"`
	Title         string       `json:"title"`
	UserID        string       `json:"user_id"`
	Mode          string       `json:"mode"`
	PageContext   *PageContext `json:"page_context,omitempty"`
	Scope         *Scope       `json:"scope,omitempty"`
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
	Scope       *Scope       `json:"scope"`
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
	Sequence       int64      `json:"-"`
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
	ParentRunID    string     `json:"parent_run_id,omitempty"`
	ResearchRunID  string     `json:"research_run_id,omitempty"`
}

type ResearchFinding struct {
	Claim             string   `json:"claim"`
	Evidence          string   `json:"evidence"`
	KnowledgeEntryIDs []string `json:"knowledge_entry_ids"`
	IncidentIDs       []string `json:"incident_ids"`
}

type ResearchOutput struct {
	Summary  string            `json:"summary"`
	Findings []ResearchFinding `json:"findings"`
}

type ResearchNote struct {
	ID             string            `json:"id"`
	IncidentID     string            `json:"incident_id"`
	RunID          string            `json:"run_id"`
	ConversationID string            `json:"conversation_id"`
	Summary        string            `json:"summary"`
	Findings       []ResearchFinding `json:"findings"`
	CreatedAt      time.Time         `json:"created_at"`
}

type ResearchNoteInput struct {
	IncidentID     string
	RunID          string
	ConversationID string
	Summary        string
	Findings       []ResearchFinding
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
