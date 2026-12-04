-- 0002_tokens_and_audit.sql
-- Personal API Tokens (PAT) and strictly append-only Audit Log tables (ADR-0007, ADR-0009).

CREATE TABLE api_tokens (
    id           UUID PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   BYTEA NOT NULL UNIQUE,
    token_prefix TEXT NOT NULL,
    scopes       TEXT[] NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_api_tokens_active_user ON api_tokens (user_id) WHERE revoked_at IS NULL;

CREATE TABLE audit_logs (
    id            UUID PRIMARY KEY,
    actor_user_id UUID REFERENCES users(id),
    actor_type    TEXT NOT NULL CHECK (actor_type IN ('human_session', 'api_token', 'node', 'system')),
    action        TEXT NOT NULL,
    target_type   TEXT NOT NULL,
    target_id     TEXT NOT NULL,
    metadata_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip_address    TEXT,
    created_at    TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_audit_logs_created_at ON audit_logs (created_at DESC);
CREATE INDEX idx_audit_logs_actor_created ON audit_logs (actor_user_id, created_at DESC);
CREATE INDEX idx_audit_logs_target_created ON audit_logs (target_type, target_id, created_at DESC);
