-- +goose Up
ALTER TABLE app_settings
    ADD COLUMN updated_by_user_id uuid REFERENCES users(id);

CREATE FUNCTION notify_operation_status_update() RETURNS trigger AS $$
BEGIN
    IF NEW.status IS DISTINCT FROM OLD.status THEN
        PERFORM pg_notify('operations_updates', NEW.id);
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER operations_status_notify
    AFTER UPDATE ON operations
    FOR EACH ROW EXECUTE FUNCTION notify_operation_status_update();

-- +goose Down
ALTER TABLE app_settings
    DROP COLUMN updated_by_user_id;

DROP TRIGGER operations_status_notify ON operations;
DROP FUNCTION notify_operation_status_update();
