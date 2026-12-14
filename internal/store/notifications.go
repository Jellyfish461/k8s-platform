package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s-platform/internal/auth"
)

func (p *Postgres) GetNotificationSettings(ctx context.Context) (NotificationSettings, error) {
	row := p.db.QueryRowContext(ctx, `
		SELECT n.enabled, n.webhook_url, n.timeout_seconds, n.escalation_after_minutes,
		       n.reminder_interval_minutes, COALESCE(n.approver_id::text, ''),
		       COALESCE(a.display_name, ''), n.updated_at,
		       COALESCE(u.id::text, ''), COALESCE(u.email, ''), COALESCE(u.display_name, ''),
		       COALESCE(u.role, ''), u.created_at
		FROM notification_settings n
		LEFT JOIN users a ON a.id = n.approver_id
		LEFT JOIN users u ON u.id = n.updated_by
		WHERE n.id = 1
	`)
	var settings NotificationSettings
	var updatedAt time.Time
	var updatedByID, updatedByEmail, updatedByName, updatedByRole sql.NullString
	var updatedByCreatedAt sql.NullTime
	if err := row.Scan(
		&settings.Enabled, &settings.WebhookURL, &settings.TimeoutSeconds,
		&settings.EscalationAfterMinutes, &settings.ReminderIntervalMinutes,
		&settings.ApproverID, &settings.ApproverName, &updatedAt,
		&updatedByID, &updatedByEmail, &updatedByName, &updatedByRole, &updatedByCreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return NotificationSettings{}, ErrNotFound
		}
		return NotificationSettings{}, fmt.Errorf("get notification settings: %w", err)
	}
	settings.UpdatedAt = updatedAt.UTC()
	if updatedByID.Valid {
		settings.UpdatedBy = &UserSummary{
			ID:          updatedByID.String,
			Email:       updatedByEmail.String,
			DisplayName: updatedByName.String,
			Role:        auth.Role(updatedByRole.String),
			CreatedAt:   updatedByCreatedAt.Time.UTC(),
		}
	}
	return settings, nil
}

func (p *Postgres) SaveNotificationSettings(ctx context.Context, settings NotificationSettings, updatedBy string) (NotificationSettings, error) {
	var approverID any
	if strings.TrimSpace(settings.ApproverID) != "" {
		approverID = settings.ApproverID
	}
	var updatedByID any
	if strings.TrimSpace(updatedBy) != "" {
		updatedByID = updatedBy
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE notification_settings
		SET enabled = $1, webhook_url = $2, timeout_seconds = $3,
		    escalation_after_minutes = $4, reminder_interval_minutes = $5,
		    approver_id = $6, updated_by = $7, updated_at = now()
		WHERE id = 1
	`, settings.Enabled, settings.WebhookURL, settings.TimeoutSeconds,
		settings.EscalationAfterMinutes, settings.ReminderIntervalMinutes, approverID, updatedByID)
	if err != nil {
		return NotificationSettings{}, fmt.Errorf("save notification settings: %w", err)
	}
	return p.GetNotificationSettings(ctx)
}

func (p *Postgres) CreateNotificationAction(ctx context.Context, input NotificationActionInput) error {
	if input.JTI == "" || input.OperationID == "" || input.ApproverID == "" {
		return errors.New("notification action requires jti, operation, and approver")
	}
	if input.Action != "approve" && input.Action != "reject" {
		return errors.New("notification action must be approve or reject")
	}
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO notification_actions (jti, operation_id, approver_id, action, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (jti) DO NOTHING
	`, input.JTI, input.OperationID, input.ApproverID, input.Action, input.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create notification action: %w", err)
	}
	return nil
}

func (p *Postgres) ConsumeNotificationAction(ctx context.Context, jti string) (NotificationAction, error) {
	row := p.db.QueryRowContext(ctx, `
		UPDATE notification_actions
		SET used_at = now()
		WHERE jti = $1 AND used_at IS NULL AND expires_at > now()
		RETURNING jti, operation_id, approver_id::text, action, expires_at, used_at, created_at
	`, jti)
	var action NotificationAction
	var usedAt sql.NullTime
	if err := row.Scan(
		&action.JTI, &action.OperationID, &action.ApproverID, &action.Action,
		&action.ExpiresAt, &usedAt, &action.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return NotificationAction{}, ErrNotFound
		}
		return NotificationAction{}, fmt.Errorf("consume notification action: %w", err)
	}
	if usedAt.Valid {
		used := usedAt.Time.UTC()
		action.UsedAt = &used
	}
	return action, nil
}

func (p *Postgres) ListApprovalsToEscalate(ctx context.Context, createdBefore, escalatedBefore time.Time) ([]Operation, error) {
	rows, err := p.db.QueryContext(ctx, operationSelect+`
		WHERE o.status = 'pending_approval'
		  AND o.created_at <= $1
		  AND (o.escalated_at IS NULL OR o.escalated_at <= $2)
		ORDER BY o.created_at
		LIMIT 500
	`, createdBefore, escalatedBefore)
	if err != nil {
		return nil, fmt.Errorf("list approvals to escalate: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := make([]Operation, 0)
	for rows.Next() {
		operation, scanErr := scanOperation(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, operation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate approvals to escalate: %w", err)
	}
	return items, nil
}
