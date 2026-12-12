-- +goose Up
ALTER TABLE operations
    DROP CONSTRAINT operations_guardrail_status_check;

ALTER TABLE operations
    ADD CONSTRAINT operations_guardrail_status_check CHECK (
        guardrail_status IN ('passed', 'blocked', 'not_checked', 'mode_rejected')
    );

-- +goose Down
UPDATE operations
SET guardrail_status = 'not_checked'
WHERE guardrail_status = 'mode_rejected';

ALTER TABLE operations
    DROP CONSTRAINT operations_guardrail_status_check;

ALTER TABLE operations
    ADD CONSTRAINT operations_guardrail_status_check CHECK (
        guardrail_status IN ('passed', 'blocked', 'not_checked')
    );
