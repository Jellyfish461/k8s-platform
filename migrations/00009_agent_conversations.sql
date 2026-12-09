-- +goose Up
CREATE TABLE conversations (
    id text PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title text NOT NULL DEFAULT '',
    mode text NOT NULL CHECK (mode IN ('chat', 'diagnose')),
    page_context jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'archived')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    last_message_at timestamptz,
    message_count integer NOT NULL DEFAULT 0
);

CREATE INDEX conversations_user_updated_idx
    ON conversations (user_id, updated_at DESC);

CREATE TABLE messages (
    id text PRIMARY KEY,
    conversation_id text NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    role text NOT NULL CHECK (role IN ('user', 'assistant', 'tool')),
    content text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'complete' CHECK (status IN ('complete', 'streaming', 'failed')),
    run_id text,
    tool_call jsonb,
    tool_calls jsonb NOT NULL DEFAULT '[]'::jsonb,
    diagnosis_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX messages_conversation_created_idx
    ON messages (conversation_id, created_at, id);

CREATE TABLE agent_runs (
    id text PRIMARY KEY,
    conversation_id text NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('chat', 'diagnose')),
    status text NOT NULL DEFAULT 'running'
        CHECK (status IN ('running', 'completed', 'aborted', 'failed')),
    prompt text NOT NULL DEFAULT '',
    error text NOT NULL DEFAULT '',
    aborted_reason text NOT NULL DEFAULT '',
    tool_call_count integer NOT NULL DEFAULT 0,
    diagnosis_id text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz
);

CREATE UNIQUE INDEX agent_runs_active_user_idx
    ON agent_runs (user_id)
    WHERE status = 'running';
CREATE INDEX agent_runs_created_idx
    ON agent_runs (created_at DESC);

CREATE TABLE agent_run_events (
    id bigserial PRIMARY KEY,
    run_id text NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    seq bigint NOT NULL,
    type text NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (run_id, seq)
);

CREATE INDEX agent_run_events_run_seq_idx
    ON agent_run_events (run_id, seq);

-- +goose Down
DROP TABLE agent_run_events;
DROP TABLE agent_runs;
DROP TABLE messages;
DROP TABLE conversations;
