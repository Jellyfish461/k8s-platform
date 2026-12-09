-- +goose Up
ALTER TABLE rules ADD COLUMN yaml text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE rules DROP COLUMN yaml;
