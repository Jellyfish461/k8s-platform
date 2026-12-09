-- +goose Up
CREATE TABLE suppression_rules (
    id text PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    priority integer NOT NULL DEFAULT 0,
    trigger_match jsonb NOT NULL,
    target_match jsonb NOT NULL,
    scope text NOT NULL CHECK (scope IN ('node')),
    reason text NOT NULL,
    source_file text NOT NULL DEFAULT '',
    yaml text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX suppression_rules_enabled_priority_idx
    ON suppression_rules (enabled, priority DESC, id);

-- +goose Down
DROP TABLE suppression_rules;
