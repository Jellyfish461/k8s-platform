package store

import "time"

type NotificationSettings struct {
	Enabled                 bool         `json:"enabled"`
	WebhookURL              string       `json:"webhook_url"`
	TimeoutSeconds          int          `json:"timeout_seconds"`
	EscalationAfterMinutes  int          `json:"escalation_after_minutes"`
	ReminderIntervalMinutes int          `json:"reminder_interval_minutes"`
	ApproverID              string       `json:"approver_id,omitempty"`
	ApproverName            string       `json:"approver_name,omitempty"`
	UpdatedBy               *UserSummary `json:"updated_by,omitempty"`
	UpdatedAt               time.Time    `json:"updated_at"`
}

type NotificationAction struct {
	JTI         string     `json:"jti"`
	OperationID string     `json:"operation_id"`
	ApproverID  string     `json:"approver_id"`
	Action      string     `json:"action"`
	ExpiresAt   time.Time  `json:"expires_at"`
	UsedAt      *time.Time `json:"used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type NotificationActionInput struct {
	JTI         string
	OperationID string
	ApproverID  string
	Action      string
	ExpiresAt   time.Time
}
