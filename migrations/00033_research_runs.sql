-- +goose Up
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_status_check;
ALTER TABLE agent_runs
    ADD CONSTRAINT agent_runs_status_check
    CHECK (status IN ('queued', 'running', 'completed', 'aborted', 'failed'));

ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_mode_check;
ALTER TABLE agent_runs
    ADD CONSTRAINT agent_runs_mode_check
    CHECK (mode IN ('chat', 'diagnose', 'research'));

ALTER TABLE agent_runs ADD COLUMN parent_run_id text NOT NULL DEFAULT '';
ALTER TABLE agent_runs ADD COLUMN research_run_id text NOT NULL DEFAULT '';

DROP INDEX IF EXISTS agent_runs_active_user_idx;
CREATE UNIQUE INDEX agent_runs_active_root_user_idx
    ON agent_runs (user_id)
    WHERE status IN ('queued', 'running') AND mode IN ('chat', 'diagnose');
CREATE UNIQUE INDEX agent_runs_active_research_user_idx
    ON agent_runs (user_id)
    WHERE status IN ('queued', 'running') AND mode = 'research';
CREATE INDEX agent_runs_parent_run_idx
    ON agent_runs (parent_run_id)
    WHERE parent_run_id <> '';

CREATE TABLE incident_research_notes (
    id text PRIMARY KEY,
    incident_id text NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    run_id text NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    conversation_id text NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    summary text NOT NULL,
    findings jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id)
);

CREATE INDEX incident_research_notes_incident_created_idx
    ON incident_research_notes (incident_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE incident_research_notes;
DROP INDEX IF EXISTS agent_runs_parent_run_idx;
DROP INDEX IF EXISTS agent_runs_active_research_user_idx;
DROP INDEX IF EXISTS agent_runs_active_root_user_idx;
DELETE FROM agent_runs WHERE mode = 'research';
ALTER TABLE agent_runs DROP COLUMN IF EXISTS research_run_id;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS parent_run_id;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_mode_check;
ALTER TABLE agent_runs
    ADD CONSTRAINT agent_runs_mode_check
    CHECK (mode IN ('chat', 'diagnose'));
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_status_check;
ALTER TABLE agent_runs
    ADD CONSTRAINT agent_runs_status_check
    CHECK (status IN ('running', 'completed', 'aborted', 'failed'));
CREATE UNIQUE INDEX agent_runs_active_user_idx
    ON agent_runs (user_id)
    WHERE status = 'running';
