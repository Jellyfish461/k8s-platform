-- +goose Up
ALTER TABLE agent_runs ADD COLUMN incident_id text NOT NULL DEFAULT '';
CREATE INDEX agent_runs_incident_idx ON agent_runs (incident_id);

-- +goose Down
DROP INDEX agent_runs_incident_idx;
ALTER TABLE agent_runs DROP COLUMN incident_id;
