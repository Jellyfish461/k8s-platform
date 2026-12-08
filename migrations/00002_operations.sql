-- +goose Up
CREATE TABLE operations (
    id text PRIMARY KEY,
    tool text NOT NULL,
    params jsonb NOT NULL DEFAULT '{}'::jsonb,
    target jsonb NOT NULL DEFAULT '{}'::jsonb,
    initiator text NOT NULL,
    incident_id text,
    status text NOT NULL CHECK (
        status IN (
            'pending_approval',
            'approved',
            'rejected',
            'executing',
            'succeeded',
            'failed'
        )
    ),
    result text,
    auto boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX operations_status_created_idx ON operations (status, created_at DESC);
CREATE INDEX operations_initiator_idx ON operations (initiator);

CREATE TABLE approvals (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    operation_id text NOT NULL REFERENCES operations (id) ON DELETE CASCADE,
    approver_id uuid NOT NULL REFERENCES users (id),
    decision text NOT NULL CHECK (decision IN ('approved', 'rejected')),
    reason text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (operation_id, approver_id)
);

CREATE TABLE app_settings (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    auto_execute_enabled boolean NOT NULL DEFAULT false,
    whitelist jsonb NOT NULL DEFAULT '[]'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO app_settings (id) VALUES (1)
ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE app_settings;
DROP TABLE approvals;
DROP TABLE operations;
