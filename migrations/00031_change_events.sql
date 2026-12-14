-- +goose Up
CREATE TABLE change_events (
    id text PRIMARY KEY,
    target_id text NOT NULL DEFAULT '',
    kind text NOT NULL CHECK (kind IN ('workload', 'config', 'hpa', 'node', 'event')),
    object_kind text NOT NULL DEFAULT '',
    namespace text NOT NULL DEFAULT '',
    name text NOT NULL DEFAULT '',
    change_type text NOT NULL DEFAULT 'updated',
    summary text NOT NULL DEFAULT '',
    actor text NOT NULL DEFAULT '',
    occurred_at timestamptz NOT NULL,
    labels jsonb NOT NULL DEFAULT '{}'::jsonb,
    raw_ref text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX change_events_target_occurred_idx ON change_events (target_id, occurred_at DESC);
CREATE INDEX change_events_occurred_idx ON change_events (occurred_at DESC);
CREATE INDEX change_events_namespace_idx ON change_events (namespace);

-- +goose Down
DROP TABLE change_events;
