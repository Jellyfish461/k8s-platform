-- +goose Up
ALTER TABLE operations
    ADD COLUMN remediation_id text NOT NULL DEFAULT '',
    ADD COLUMN effectiveness text NOT NULL DEFAULT '',
    ADD COLUMN effectiveness_detail jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN policy_note text NOT NULL DEFAULT '',
    ADD COLUMN approval_notified_at timestamptz,
    ADD COLUMN escalated_at timestamptz;

ALTER TABLE operations
    ADD CONSTRAINT operations_effectiveness_check CHECK (
        effectiveness IN ('', 'effective', 'ineffective', 'unknown')
    );

ALTER TABLE incidents
    ADD COLUMN resolved_by_operation_id text;

ALTER TABLE knowledge_entries
    ADD COLUMN effective_remediation jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE knowledge_entries DROP COLUMN effective_remediation;
ALTER TABLE incidents DROP COLUMN resolved_by_operation_id;
ALTER TABLE operations DROP CONSTRAINT operations_effectiveness_check;
ALTER TABLE operations
    DROP COLUMN remediation_id,
    DROP COLUMN effectiveness,
    DROP COLUMN effectiveness_detail,
    DROP COLUMN policy_note,
    DROP COLUMN approval_notified_at,
    DROP COLUMN escalated_at;
