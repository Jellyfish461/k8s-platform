-- +goose Up
ALTER TABLE targets
    ADD COLUMN alert_token_hash text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE targets
    DROP COLUMN alert_token_hash;
