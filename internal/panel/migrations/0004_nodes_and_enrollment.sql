-- Ticket 04: Judge Nodes, Enrollment Tokens, and Node Credentials (hash-only persistence).

CREATE TABLE judge_nodes (
    id                 UUID PRIMARY KEY,
    name               TEXT NOT NULL,
    credential_hash    BYTEA NOT NULL UNIQUE,
    status             TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'draining', 'revoked')),
    capabilities_json  JSONB NOT NULL DEFAULT '[]'::jsonb,
    plugins_json       JSONB NOT NULL DEFAULT '[]'::jsonb,
    pool_capacity_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_seen_at       TIMESTAMPTZ,
    revoked_at         TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_judge_nodes_status ON judge_nodes (status);

CREATE TABLE node_enrollment_tokens (
    id                  UUID PRIMARY KEY,
    token_hash          BYTEA NOT NULL UNIQUE,
    note                TEXT NOT NULL DEFAULT '',
    is_bootstrap        BOOLEAN NOT NULL DEFAULT FALSE,
    created_by          UUID REFERENCES users(id),
    expires_at          TIMESTAMPTZ NOT NULL,
    consumed_at         TIMESTAMPTZ,
    consumed_by_node_id UUID REFERENCES judge_nodes(id),
    created_at          TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_node_enrollment_tokens_expires_at
    ON node_enrollment_tokens (expires_at)
    WHERE consumed_at IS NULL;
