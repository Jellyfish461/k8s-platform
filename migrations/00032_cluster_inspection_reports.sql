-- +goose Up
ALTER TABLE inspection_reports
    DROP CONSTRAINT inspection_reports_target_type_check;
ALTER TABLE inspection_reports
    ADD CONSTRAINT inspection_reports_target_type_check
    CHECK (target_type IN ('redis', 'kafka', 'mysql', 'nginx', 'cluster'));

-- +goose Down
ALTER TABLE inspection_reports
    DROP CONSTRAINT inspection_reports_target_type_check;
ALTER TABLE inspection_reports
    ADD CONSTRAINT inspection_reports_target_type_check
    CHECK (target_type IN ('redis', 'kafka', 'mysql', 'nginx'));
