-- +goose Up
ALTER TABLE knowledge_entries
    ADD COLUMN scope jsonb NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE rules
    ADD COLUMN scope jsonb NOT NULL DEFAULT '{}'::jsonb;

CREATE INDEX knowledge_entries_scope_target_idx
    ON knowledge_entries ((scope->>'target_id'));
CREATE INDEX knowledge_entries_scope_environment_idx
    ON knowledge_entries ((scope->>'environment'));
CREATE INDEX rules_scope_target_idx
    ON rules ((scope->>'target_id'));
CREATE INDEX rules_scope_environment_idx
    ON rules ((scope->>'environment'));

-- +goose Down
DROP INDEX rules_scope_environment_idx;
DROP INDEX rules_scope_target_idx;
DROP INDEX knowledge_entries_scope_environment_idx;
DROP INDEX knowledge_entries_scope_target_idx;

ALTER TABLE rules DROP COLUMN scope;
ALTER TABLE knowledge_entries DROP COLUMN scope;
