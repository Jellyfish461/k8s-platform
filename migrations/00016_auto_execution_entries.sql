-- +goose Up
ALTER TABLE app_settings
    ADD COLUMN updated_by_user_id uuid REFERENCES users(id);

-- +goose Down
ALTER TABLE app_settings
    DROP COLUMN updated_by_user_id;
