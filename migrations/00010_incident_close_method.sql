-- +goose Up
ALTER TABLE incidents
    ADD COLUMN close_method text NOT NULL DEFAULT ''
    CHECK (close_method IN ('', 'automatic', 'manual'));

-- +goose Down
ALTER TABLE incidents
    DROP COLUMN close_method;
