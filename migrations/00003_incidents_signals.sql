-- +goose Up
CREATE TABLE incidents (
    id text PRIMARY KEY,
    title text NOT NULL,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'diagnosed', 'closed')),
    severity text NOT NULL CHECK (severity IN ('critical', 'warning', 'info')),
    group_key text NOT NULL DEFAULT '',
    namespace text NOT NULL DEFAULT '',
    workload text NOT NULL DEFAULT '',
    node text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    target_name text NOT NULL DEFAULT '',
    summary text NOT NULL DEFAULT '',
    root_cause_tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    links_to_previous jsonb NOT NULL DEFAULT '[]'::jsonb,
    opened_at timestamptz NOT NULL DEFAULT now(),
    diagnosed_at timestamptz,
    sealed_at timestamptz,
    last_signal_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    resolution text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX incidents_opened_at_idx ON incidents (opened_at DESC);
CREATE INDEX incidents_status_opened_idx ON incidents (status, opened_at DESC);
CREATE INDEX incidents_severity_opened_idx ON incidents (severity, opened_at DESC);
CREATE INDEX incidents_namespace_idx ON incidents (namespace);
CREATE INDEX incidents_group_key_idx ON incidents (group_key);

CREATE TABLE signals (
    id text PRIMARY KEY,
    incident_id text REFERENCES incidents (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('alert', 'event', 'finding')),
    source text NOT NULL CHECK (source IN ('alertmanager', 'kubernetes', 'inspection')),
    fingerprint text NOT NULL,
    name text NOT NULL DEFAULT '',
    message text NOT NULL DEFAULT '',
    severity text NOT NULL CHECK (severity IN ('critical', 'warning', 'info')),
    status text NOT NULL CHECK (status IN ('active', 'resolved')),
    count integer NOT NULL DEFAULT 1 CHECK (count > 0),
    suppressed boolean NOT NULL DEFAULT false,
    suppressed_by text,
    suppression_reason text,
    fingerprint_window_start timestamptz,
    labels jsonb NOT NULL DEFAULT '{}'::jsonb,
    annotations jsonb NOT NULL DEFAULT '{}'::jsonb,
    namespace text NOT NULL DEFAULT '',
    workload text NOT NULL DEFAULT '',
    node text NOT NULL DEFAULT '',
    pod text NOT NULL DEFAULT '',
    target_id text NOT NULL DEFAULT '',
    first_seen timestamptz NOT NULL,
    last_seen timestamptz NOT NULL,
    resolved_at timestamptz,
    raw_ref text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX signals_incident_first_seen_idx ON signals (incident_id, first_seen DESC);
CREATE INDEX signals_fingerprint_last_seen_idx ON signals (fingerprint, last_seen DESC);
CREATE INDEX signals_kind_source_idx ON signals (kind, source);

-- +goose Down
DROP TABLE signals;
DROP TABLE incidents;
