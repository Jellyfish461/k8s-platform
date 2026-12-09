-- +goose Up
CREATE TABLE rules (
    id text PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    priority integer NOT NULL DEFAULT 0,
    "match" jsonb NOT NULL,
    cause text NOT NULL,
    confidence double precision NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    summary text NOT NULL DEFAULT '',
    steps jsonb NOT NULL DEFAULT '[]'::jsonb,
    remediation jsonb NOT NULL DEFAULT '[]'::jsonb,
    kb_refs jsonb NOT NULL DEFAULT '[]'::jsonb,
    source_file text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX rules_enabled_priority_idx ON rules (enabled, priority DESC, id);

CREATE TABLE diagnoses (
    id text PRIMARY KEY,
    incident_id text NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    source text NOT NULL CHECK (source IN ('rules', 'agent')),
    summary text NOT NULL DEFAULT '',
    root_causes jsonb NOT NULL DEFAULT '[]'::jsonb,
    steps jsonb NOT NULL DEFAULT '[]'::jsonb,
    remediation jsonb NOT NULL DEFAULT '[]'::jsonb,
    kb_refs jsonb NOT NULL DEFAULT '[]'::jsonb,
    model text NOT NULL DEFAULT '',
    run_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX diagnoses_incident_source_idx ON diagnoses (incident_id, source);
CREATE INDEX diagnoses_incident_created_idx ON diagnoses (incident_id, created_at DESC);

-- +goose Down
DROP TABLE diagnoses;
DROP TABLE rules;
