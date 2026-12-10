-- +goose Up
CREATE TABLE inspection_reports (
    id text PRIMARY KEY,
    target_id text NOT NULL REFERENCES targets (id) ON DELETE RESTRICT,
    target_name text NOT NULL,
    target_type text NOT NULL CHECK (target_type IN ('redis', 'kafka', 'mysql', 'nginx')),
    status text NOT NULL CHECK (status IN ('ok', 'warn', 'crit')),
    started_at timestamptz NOT NULL,
    finished_at timestamptz NOT NULL,
    check_count integer NOT NULL DEFAULT 0 CHECK (check_count >= 0),
    findings_count integer NOT NULL DEFAULT 0 CHECK (findings_count >= 0),
    duration_ms integer NOT NULL CHECK (duration_ms >= 0),
    summary text NOT NULL DEFAULT '',
    notes text NOT NULL DEFAULT '',
    retention_expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX inspection_reports_started_at_idx ON inspection_reports (started_at DESC);
CREATE INDEX inspection_reports_target_started_idx ON inspection_reports (target_id, started_at DESC);
CREATE INDEX inspection_reports_status_started_idx ON inspection_reports (status, started_at DESC);
CREATE INDEX inspection_reports_retention_idx ON inspection_reports (retention_expires_at);

CREATE TABLE inspection_checks (
    id text PRIMARY KEY,
    report_id text NOT NULL REFERENCES inspection_reports (id) ON DELETE CASCADE,
    key text NOT NULL,
    name text NOT NULL,
    status text NOT NULL CHECK (status IN ('ok', 'warn', 'crit')),
    summary text NOT NULL,
    detail text NOT NULL DEFAULT '',
    metric text NOT NULL DEFAULT '',
    observed double precision,
    threshold double precision,
    unit text NOT NULL DEFAULT '',
    details jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX inspection_checks_report_idx ON inspection_checks (report_id, created_at ASC);
CREATE UNIQUE INDEX inspection_checks_report_key_idx ON inspection_checks (report_id, key);

CREATE TABLE inspection_findings (
    id text PRIMARY KEY,
    report_id text NOT NULL REFERENCES inspection_reports (id) ON DELETE CASCADE,
    check_id text NOT NULL REFERENCES inspection_checks (id) ON DELETE CASCADE,
    signal_id text NOT NULL,
    severity text NOT NULL CHECK (severity IN ('warning', 'critical')),
    resolved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX inspection_findings_report_idx ON inspection_findings (report_id);
CREATE UNIQUE INDEX inspection_findings_check_idx ON inspection_findings (check_id);

-- +goose Down
DROP TABLE inspection_findings;
DROP TABLE inspection_checks;
DROP TABLE inspection_reports;
