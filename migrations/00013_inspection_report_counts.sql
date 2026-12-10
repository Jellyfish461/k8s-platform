-- +goose Up
ALTER TABLE inspection_reports
    ADD COLUMN IF NOT EXISTS check_count integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS findings_count integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE inspection_reports
    DROP COLUMN IF EXISTS findings_count,
    DROP COLUMN IF EXISTS check_count;
