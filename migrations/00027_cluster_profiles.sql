-- +goose Up
ALTER TABLE targets
    ADD COLUMN profile jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE targets
    ADD CONSTRAINT targets_profile_cluster_only CHECK (
        kind = 'cluster' OR profile = '{}'::jsonb
    );

-- +goose Down
ALTER TABLE targets DROP CONSTRAINT targets_profile_cluster_only;
ALTER TABLE targets DROP COLUMN profile;
