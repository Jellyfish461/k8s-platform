package agentclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"k8s-platform/internal/remediation"
	"k8s-platform/internal/situational"
	"k8s-platform/internal/store"
)

type RunRequest struct {
	RunID             string             `json:"run_id"`
	ConversationID    string             `json:"conversation_id"`
	Mode              string             `json:"mode"`
	Prompt            string             `json:"prompt"`
	UserID            string             `json:"user_id"`
	UserRole          string             `json:"user_role,omitempty"`
	IncidentID        string             `json:"incident_id,omitempty"`
	PageContext       *store.PageContext `json:"page_context,omitempty"`
	Scope             *store.Scope       `json:"scope,omitempty"`
	Context           *RunContext        `json:"context,omitempty"`
	MCPToken          string             `json:"mcp_token"`
	MCPTokenExpiresAt string             `json:"mcp_token_expires_at,omitempty"`
	Previous          []PreviousTurn     `json:"previous,omitempty"`
	Tools             map[string]any     `json:"-"`
}

type RunContext struct {
	Targets                []TargetPrompt           `json:"targets,omitempty"`
	Namespaces             []string                 `json:"namespaces,omitempty"`
	MetricCatalog          []MetricTemplate         `json:"metric_catalog,omitempty"`
	RemediationDefinitions []remediation.Definition `json:"remediation_definitions,omitempty"`
	Incident               *IncidentPrompt          `json:"incident,omitempty"`
	PageContext            *store.PageContext       `json:"page_context,omitempty"`
	Scope                  *store.Scope             `json:"scope,omitempty"`
}

type MetricTemplate struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Unit        string `json:"unit"`
	Description string `json:"description"`
}

type TargetPrompt struct {
	ID      string                `json:"id"`
	Name    string                `json:"name"`
	Kind    string                `json:"kind"`
	Type    string                `json:"type,omitempty"`
	Status  string                `json:"status"`
	Profile *store.ClusterProfile `json:"profile,omitempty"`
	Card    *situational.Card     `json:"situational_card,omitempty"`
}

type IncidentPrompt struct {
	ID            string            `json:"id"`
	Title         string            `json:"title"`
	Status        string            `json:"status"`
	Severity      string            `json:"severity"`
	Namespace     string            `json:"namespace,omitempty"`
	Workload      string            `json:"workload,omitempty"`
	Node          string            `json:"node,omitempty"`
	TargetName    string            `json:"target_name,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	Signals       []SignalPrompt    `json:"signals,omitempty"`
	RuleDiagnosis *DiagnosisPrompt  `json:"rule_diagnosis,omitempty"`
	Diagnoses     []DiagnosisPrompt `json:"diagnoses,omitempty"`
	Changes       []ChangePrompt    `json:"changes,omitempty"`
	Operations    []OperationPrompt `json:"operations,omitempty"`
	Timeline      []TimelinePrompt  `json:"timeline,omitempty"`
	KnowledgeRefs []KnowledgePrompt `json:"knowledge_refs,omitempty"`
	ResearchNotes []ResearchPrompt  `json:"research_notes,omitempty"`
}

type SignalPrompt struct {
	Kind        string            `json:"kind,omitempty"`
	Name        string            `json:"name,omitempty"`
	Message     string            `json:"message,omitempty"`
	Severity    string            `json:"severity,omitempty"`
	Status      string            `json:"status,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
	Workload    string            `json:"workload,omitempty"`
	Node        string            `json:"node,omitempty"`
	Pod         string            `json:"pod,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Count       int               `json:"count,omitempty"`
	FirstSeen   string            `json:"first_seen,omitempty"`
	LastSeen    string            `json:"last_seen,omitempty"`
}

type DiagnosisPrompt struct {
	ID          string                     `json:"id,omitempty"`
	Source      string                     `json:"source,omitempty"`
	Summary     string                     `json:"summary,omitempty"`
	RootCauses  []store.RootCauseCandidate `json:"root_causes,omitempty"`
	Steps       []store.DiagnosisStep      `json:"steps,omitempty"`
	Remediation []store.Remediation        `json:"remediation,omitempty"`
	KBRefs      []string                   `json:"kb_refs,omitempty"`
}

type ChangePrompt struct {
	ID         string            `json:"id,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	ObjectKind string            `json:"object_kind,omitempty"`
	Namespace  string            `json:"namespace,omitempty"`
	Name       string            `json:"name,omitempty"`
	ChangeType string            `json:"change_type,omitempty"`
	Summary    string            `json:"summary,omitempty"`
	Actor      string            `json:"actor,omitempty"`
	OccurredAt string            `json:"occurred_at,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

type OperationPrompt struct {
	ID            string          `json:"id"`
	Tool          string          `json:"tool"`
	Status        string          `json:"status"`
	Params        json.RawMessage `json:"params,omitempty"`
	ResultSummary string          `json:"result_summary,omitempty"`
	ResultError   string          `json:"result_error,omitempty"`
}

type TimelinePrompt struct {
	At     string `json:"at,omitempty"`
	Type   string `json:"type,omitempty"`
	Title  string `json:"title,omitempty"`
	Detail string `json:"detail,omitempty"`
	Status string `json:"status,omitempty"`
}

type KnowledgePrompt struct {
	Ref  string `json:"ref,omitempty"`
	Body string `json:"body,omitempty"`
}

type ResearchPrompt struct {
	ID       string                  `json:"id,omitempty"`
	Summary  string                  `json:"summary"`
	Findings []store.ResearchFinding `json:"findings"`
}

type PreviousTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Client interface {
	StartRun(ctx context.Context, request RunRequest) error
	StreamEvents(ctx context.Context, runID, lastEventID string) (io.ReadCloser, error)
	AbortRun(ctx context.Context, runID string) error
}

type HTTPClient struct {
	baseURL string
	token   string
	http    *http.Client
}

type cancelingReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelingReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func NewHTTPClient(baseURL, token string) *HTTPClient {
	return &HTTPClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{},
	}
}

func (c *HTTPClient) StartRun(ctx context.Context, request RunRequest) error {
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode agent run: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/runs", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create agent run request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("start agent run: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return statusError(response)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	return nil
}

func (c *HTTPClient) StreamEvents(ctx context.Context, runID, lastEventID string) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/runs/"+runID+"/events", nil)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("create agent event request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	response, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("stream agent events: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_ = response.Body.Close()
		cancel()
		return nil, statusError(response)
	}
	return &cancelingReadCloser{ReadCloser: response.Body, cancel: cancel}, nil
}

func (c *HTTPClient) AbortRun(ctx context.Context, runID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/runs/"+runID+"/abort", nil)
	if err != nil {
		return fmt.Errorf("create agent abort request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	response, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("abort agent run: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return statusError(response)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	return nil
}

type caseDraftFacts struct {
	Incident   store.Incident                `json:"incident"`
	Signals    []store.Signal                `json:"signals"`
	Diagnoses  []store.Diagnosis             `json:"diagnoses"`
	Operations []store.Operation             `json:"operations"`
	Timeline   []store.IncidentTimelineEntry `json:"timeline"`
}

// Draft asks the agent service to turn closed-incident facts into a structured
// case draft. The LLM call stays in the agent runtime; platform only carries the
// facts and applies the deterministic fallback when the draft is unusable.
func (c *HTTPClient) Draft(ctx context.Context, detail store.IncidentDetail) (string, error) {
	body, err := json.Marshal(caseDraftFacts{
		Incident:   detail.Incident,
		Signals:    detail.Signals,
		Diagnoses:  detail.Diagnoses,
		Operations: detail.Operations,
		Timeline:   detail.Timeline,
	})
	if err != nil {
		return "", fmt.Errorf("encode case draft facts: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/case-drafts", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create case draft request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("generate case draft: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", statusError(response)
	}
	var decoded struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&decoded); err != nil {
		return "", fmt.Errorf("decode case draft: %w", err)
	}
	if strings.TrimSpace(decoded.Body) == "" {
		return "", fmt.Errorf("case draft returned empty content")
	}
	return strings.TrimSpace(decoded.Body), nil
}

type Error struct {
	Status  int
	Message string
}

func (e Error) Error() string {
	return fmt.Sprintf("agent service returned %d: %s", e.Status, e.Message)
}

func statusError(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = http.StatusText(response.StatusCode)
	}
	return Error{Status: response.StatusCode, Message: message}
}

var ErrRunNotFound = errors.New("agent run not found")
