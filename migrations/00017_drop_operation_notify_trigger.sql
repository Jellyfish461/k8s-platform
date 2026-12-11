-- +goose Up
DROP TRIGGER IF EXISTS operations_status_notify ON operations;
DROP FUNCTION IF EXISTS notify_operation_status_update();

-- +goose Down
-- The trigger-based notifier was replaced by an explicit pg_notify in the store layer.
