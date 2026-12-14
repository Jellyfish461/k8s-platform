-- +goose Up
CREATE TABLE release_records (
    id text PRIMARY KEY,
    kind text NOT NULL,
    version text NOT NULL,
    image_sha text NOT NULL,
    operator text NOT NULL,
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'rolled_back', 'failed')),
    previous_version text NOT NULL DEFAULT '',
    previous_image_sha text NOT NULL DEFAULT '',
    detail text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX release_records_started_at_idx ON release_records (started_at DESC);
CREATE INDEX release_records_kind_started_idx ON release_records (kind, started_at DESC);

-- +goose Down
DROP TABLE release_records;
