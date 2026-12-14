-- +goose Up
ALTER TABLE conversations
    ADD COLUMN scope jsonb NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE conversations
    DROP COLUMN scope;
