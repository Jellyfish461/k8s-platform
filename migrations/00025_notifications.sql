-- +goose Up
CREATE TABLE notification_settings (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled boolean NOT NULL DEFAULT false,
    webhook_url text NOT NULL DEFAULT '',
    timeout_seconds integer NOT NULL DEFAULT 5 CHECK (timeout_seconds BETWEEN 1 AND 60),
    escalation_after_minutes integer NOT NULL DEFAULT 30 CHECK (escalation_after_minutes BETWEEN 1 AND 10080),
    reminder_interval_minutes integer NOT NULL DEFAULT 30 CHECK (reminder_interval_minutes BETWEEN 1 AND 10080),
    approver_id uuid REFERENCES users (id),
    updated_by uuid REFERENCES users (id),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO notification_settings (id) VALUES (1)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE notification_actions (
    jti text PRIMARY KEY,
    operation_id text NOT NULL REFERENCES operations (id) ON DELETE CASCADE,
    approver_id uuid NOT NULL REFERENCES users (id),
    action text NOT NULL CHECK (action IN ('approve', 'reject')),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX notification_actions_operation_idx ON notification_actions (operation_id);

-- +goose Down
DROP TABLE notification_actions;
DROP TABLE notification_settings;
