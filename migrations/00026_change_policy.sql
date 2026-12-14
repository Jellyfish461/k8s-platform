-- +goose Up
CREATE TABLE change_policy (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    namespace_concurrency integer NOT NULL DEFAULT 3 CHECK (namespace_concurrency BETWEEN 1 AND 20),
    freeze_windows jsonb NOT NULL DEFAULT '[]'::jsonb,
    updated_by uuid REFERENCES users (id),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO change_policy (id) VALUES (1)
ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE change_policy;
