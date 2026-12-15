package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"k8s-platform/internal/store"
)

const (
	TypeIncidentOpened    = "incident_opened"
	TypeDiagnosisReady    = "diagnosis_ready"
	TypeApprovalPending   = "approval_pending"
	TypeApprovalEscalated = "approval_escalated"

	actionTTL = 15 * time.Minute
)

type Repository interface {
	GetNotificationSettings(ctx context.Context) (store.NotificationSettings, error)
	CreateNotificationAction(ctx context.Context, input store.NotificationActionInput) error
}

type Event struct {
	Type        string         `json:"type"`
	IncidentID  string         `json:"incident_id,omitempty"`
	OperationID string         `json:"operation_id,omitempty"`
	TargetID    string         `json:"target_id,omitempty"`
	TargetName  string         `json:"target_name,omitempty"`
	Title       string         `json:"title"`
	Summary     string         `json:"summary,omitempty"`
	Severity    string         `json:"severity,omitempty"`
	Risk        string         `json:"risk,omitempty"`
	ApproverID  string         `json:"approver_id,omitempty"`
	Detail      map[string]any `json:"detail,omitempty"`
}

func ApprovalPendingEvent(operation store.Operation, incidentID string) Event {
	return Event{
		Type:        TypeApprovalPending,
		OperationID: operation.ID,
		IncidentID:  incidentID,
		TargetID:    operation.TargetID,
		TargetName:  operation.TargetName,
		Title:       "待审批：" + operation.Tool,
		Summary:     "操作 " + operation.ID + " 等待审批",
		Risk:        operation.Risk,
		Detail: map[string]any{
			"tool": operation.Tool, "params": operation.Params,
		},
	}
}

type ActionLink struct {
	Label    string `json:"label"`
	URL      string `json:"url"`
	Decision string `json:"decision"`
}

type Payload struct {
	Type        string         `json:"type"`
	Title       string         `json:"title"`
	Text        string         `json:"text"`
	IncidentID  string         `json:"incident_id,omitempty"`
	OperationID string         `json:"operation_id,omitempty"`
	TargetID    string         `json:"target_id,omitempty"`
	TargetName  string         `json:"target_name,omitempty"`
	Severity    string         `json:"severity,omitempty"`
	Risk        string         `json:"risk,omitempty"`
	ApproverID  string         `json:"approver_id,omitempty"`
	Detail      map[string]any `json:"detail,omitempty"`
	Actions     []ActionLink   `json:"actions,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

type Notifier interface {
	Notify(ctx context.Context, event Event)
}

type Service struct {
	repo    Repository
	signer  *TokenSigner
	client  *http.Client
	baseURL string
	logger  *slog.Logger
	now     func() time.Time
}

func NewService(repo Repository, signer *TokenSigner, baseURL string, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo: repo, signer: signer,
		client: &http.Client{}, baseURL: strings.TrimSuffix(strings.TrimSpace(baseURL), "/"),
		logger: logger, now: func() time.Time { return time.Now().UTC() },
	}
}

func (service *Service) Notify(_ context.Context, event Event) {
	if service == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := service.Send(ctx, event); err != nil {
			service.logger.Warn("notification delivery failed", "type", event.Type, "operation", event.OperationID, "error", err)
		}
	}()
}

func (service *Service) Send(ctx context.Context, event Event) error {
	if service == nil || service.repo == nil || service.signer == nil {
		return nil
	}
	settings, err := service.repo.GetNotificationSettings(ctx)
	if err != nil {
		return fmt.Errorf("read notification settings: %w", err)
	}
	if !settings.Enabled || strings.TrimSpace(settings.WebhookURL) == "" {
		return nil
	}
	payload := Payload{
		Type: event.Type, Title: event.Title, Text: event.Summary,
		IncidentID: event.IncidentID, OperationID: event.OperationID,
		TargetID: event.TargetID, TargetName: event.TargetName,
		Severity: event.Severity, Risk: event.Risk, ApproverID: event.ApproverID,
		Detail: event.Detail, CreatedAt: service.now(),
	}
	if event.Type == TypeApprovalPending || event.Type == TypeApprovalEscalated {
		approverID := firstNonEmpty(event.ApproverID, settings.ApproverID)
		payload.ApproverID = approverID
		if approverID != "" && event.OperationID != "" {
			actions, actionErr := service.approvalActions(ctx, event.OperationID, approverID)
			if actionErr != nil {
				return actionErr
			}
			payload.Actions = actions
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode notification payload: %w", err)
	}
	timeout := time.Duration(settings.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	client := *service.client
	client.Timeout = timeout
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, settings.WebhookURL, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("create notification request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("post notification: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("notification receiver returned %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (service *Service) approvalActions(ctx context.Context, operationID, approverID string) ([]ActionLink, error) {
	actions := make([]ActionLink, 0, 2)
	for _, decision := range []struct {
		action string
		label  string
	}{
		{action: "approve", label: "批准"},
		{action: "reject", label: "拒绝"},
	} {
		jti, err := NewJTI()
		if err != nil {
			return nil, err
		}
		expiresAt := service.now().Add(actionTTL)
		token, err := service.signer.Sign(Claims{
			JTI: jti, OperationID: operationID, ApproverID: approverID,
			Action: decision.action, ExpiresAt: expiresAt.Unix(),
		})
		if err != nil {
			return nil, err
		}
		if err := service.repo.CreateNotificationAction(ctx, store.NotificationActionInput{
			JTI: jti, OperationID: operationID, ApproverID: approverID,
			Action: decision.action, ExpiresAt: expiresAt,
		}); err != nil {
			return nil, err
		}
		actions = append(actions, ActionLink{
			Label: decision.label, Decision: decision.action,
			URL: service.baseURL + "/api/v1/notification-actions/" + token,
		})
	}
	return actions, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
