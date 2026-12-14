-- +goose Up
ALTER TABLE incidents
    ADD COLUMN diagnosis_confirmed boolean;
ALTER TABLE incidents
    ADD COLUMN diagnosis_feedback_note text;

CREATE TABLE incident_knowledge_refs (
    incident_id text NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    entry_id text NOT NULL,
    source text NOT NULL,
    useful boolean,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (incident_id, entry_id, source),
    CONSTRAINT incident_knowledge_refs_source_check CHECK (
        source IN ('rule', 'agent_search')
    )
);

CREATE INDEX incident_knowledge_refs_entry_idx
    ON incident_knowledge_refs (entry_id);

-- +goose Down
DROP TABLE incident_knowledge_refs;

ALTER TABLE incidents DROP COLUMN diagnosis_feedback_note;
ALTER TABLE incidents DROP COLUMN diagnosis_confirmed;
