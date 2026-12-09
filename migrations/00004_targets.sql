-- +goose Up
CREATE TABLE targets (
    id text PRIMARY KEY,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('cluster', 'middleware')),
    type text CHECK (type IN ('redis', 'kafka', 'mysql', 'nginx')),
    address text NOT NULL DEFAULT '',
    port integer CHECK (port IS NULL OR (port >= 1 AND port <= 65535)),
    secret_ref jsonb,
    kubeconfig_path text NOT NULL DEFAULT '',
    prometheus_url text NOT NULL DEFAULT '',
    loki_url text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'unknown'
        CHECK (status IN ('connected', 'degraded', 'unreachable', 'unknown')),
    last_checked_at timestamptz,
    last_latency_ms integer CHECK (last_latency_ms IS NULL OR last_latency_ms >= 0),
    last_error text NOT NULL DEFAULT '',
    labels jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX targets_kind_status_idx ON targets (kind, status);
CREATE INDEX targets_name_idx ON targets (name);

INSERT INTO targets (
    id, name, kind, kubeconfig_path, labels
)
VALUES (
    'tgt-business', 'business', 'cluster', '/run/secrets/kubeconfig', '{}'::jsonb
)
ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE targets;
