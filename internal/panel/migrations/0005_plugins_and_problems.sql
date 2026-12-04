-- 0005_plugins_and_problems.sql
-- Ticket 05: Plugin Manifests, Problems (drafts + optimistic draft_version),
-- immutable Problem Revisions, and resource-level Problem Maintainers (ADR-0005, ADR-0007).

CREATE TABLE plugins (
    id                 UUID PRIMARY KEY,
    plugin_id          TEXT NOT NULL,
    version            TEXT NOT NULL,
    major_version      INT NOT NULL CHECK (major_version >= 0),
    plugin_api_version TEXT NOT NULL CHECK (plugin_api_version = 'v1'),
    execution_mode     TEXT NOT NULL CHECK (execution_mode IN ('single_shot', 'staged_dag')),
    manifest_json      JSONB NOT NULL,
    enabled            BOOLEAN NOT NULL DEFAULT TRUE,
    created_by         UUID REFERENCES users(id),
    created_at         TIMESTAMPTZ NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL,
    UNIQUE (plugin_id, version)
);

CREATE INDEX idx_plugins_enabled ON plugins (enabled, plugin_id, version);

CREATE TABLE problems (
    id                   UUID PRIMARY KEY,
    slug                 TEXT UNIQUE,
    title                TEXT NOT NULL,
    statement_md         TEXT NOT NULL DEFAULT '',
    visibility           TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'public')),
    plugin_id            TEXT NOT NULL,
    plugin_version       TEXT NOT NULL,
    draft_config_json    JSONB NOT NULL DEFAULT '{}'::jsonb,
    draft_dataset_digest TEXT REFERENCES dataset_manifests(dataset_digest),
    draft_version        BIGINT NOT NULL DEFAULT 1 CHECK (draft_version >= 1),
    latest_revision_id   UUID,
    created_by           UUID NOT NULL REFERENCES users(id),
    created_at           TIMESTAMPTZ NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_problems_visibility ON problems (visibility, created_at DESC);
CREATE INDEX idx_problems_plugin ON problems (plugin_id, plugin_version);
CREATE INDEX idx_problems_draft_dataset ON problems (draft_dataset_digest) WHERE draft_dataset_digest IS NOT NULL;

CREATE TABLE problem_revisions (
    id                   UUID PRIMARY KEY,
    problem_id           UUID NOT NULL REFERENCES problems(id) ON DELETE RESTRICT,
    revision_no          INT NOT NULL CHECK (revision_no >= 1),
    title                TEXT NOT NULL,
    statement_md         TEXT NOT NULL,
    plugin_id            TEXT NOT NULL,
    plugin_version       TEXT NOT NULL,
    problem_config_json  JSONB NOT NULL,
    dataset_digest       TEXT REFERENCES dataset_manifests(dataset_digest),
    default_scoring_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    archived_at          TIMESTAMPTZ,
    published_by         UUID NOT NULL REFERENCES users(id),
    created_at           TIMESTAMPTZ NOT NULL,
    UNIQUE (problem_id, revision_no)
);

CREATE INDEX idx_problem_revisions_problem ON problem_revisions (problem_id, revision_no DESC);
CREATE INDEX idx_problem_revisions_dataset ON problem_revisions (dataset_digest) WHERE dataset_digest IS NOT NULL;
CREATE INDEX idx_problem_revisions_plugin ON problem_revisions (plugin_id, plugin_version);

ALTER TABLE problems
    ADD CONSTRAINT fk_problems_latest_revision
    FOREIGN KEY (latest_revision_id) REFERENCES problem_revisions(id);

CREATE TABLE problem_maintainers (
    problem_id UUID NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    granted_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (problem_id, user_id)
);

CREATE INDEX idx_problem_maintainers_user ON problem_maintainers (user_id);
