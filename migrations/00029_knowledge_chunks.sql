-- +goose Up
ALTER TABLE knowledge_entries
    ADD COLUMN alert_names jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE knowledge_entries
    ADD COLUMN root_cause_tags jsonb NOT NULL DEFAULT '[]'::jsonb;

CREATE INDEX knowledge_entries_alert_names_idx
    ON knowledge_entries USING gin (alert_names);
CREATE INDEX knowledge_entries_root_cause_tags_idx
    ON knowledge_entries USING gin (root_cause_tags);

CREATE TABLE knowledge_chunks (
    id text PRIMARY KEY,
    entry_id text NOT NULL REFERENCES knowledge_entries(id) ON DELETE CASCADE,
    ordinal integer NOT NULL,
    heading text NOT NULL DEFAULT '',
    content text NOT NULL,
    embedding vector(1024),
    embedding_status text NOT NULL DEFAULT 'pending',
    embedding_error text,
    embedding_updated_at timestamptz,
    search_text text GENERATED ALWAYS AS (lower(heading || ' ' || content)) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT knowledge_chunks_ordinal_check CHECK (ordinal >= 0),
    CONSTRAINT knowledge_chunks_content_check CHECK (length(content) > 0),
    CONSTRAINT knowledge_chunks_embedding_status_check CHECK (
        embedding_status IN ('pending', 'ready', 'failed')
    ),
    UNIQUE (entry_id, ordinal)
);

CREATE INDEX knowledge_chunks_entry_idx
    ON knowledge_chunks (entry_id, ordinal);
CREATE INDEX knowledge_chunks_search_text_trgm_idx
    ON knowledge_chunks USING gin (search_text gin_trgm_ops);
CREATE INDEX knowledge_chunks_embedding_hnsw_idx
    ON knowledge_chunks USING hnsw (embedding vector_cosine_ops);

-- +goose Down
DROP TABLE knowledge_chunks;

DROP INDEX knowledge_entries_root_cause_tags_idx;
DROP INDEX knowledge_entries_alert_names_idx;

ALTER TABLE knowledge_entries DROP COLUMN root_cause_tags;
ALTER TABLE knowledge_entries DROP COLUMN alert_names;
