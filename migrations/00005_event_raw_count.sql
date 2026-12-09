-- +goose Up
ALTER TABLE signals
    ADD COLUMN event_raw_count integer NOT NULL DEFAULT 0;

UPDATE signals
SET event_raw_count = count
WHERE kind = 'event';

-- +goose Down
ALTER TABLE signals
    DROP COLUMN event_raw_count;
