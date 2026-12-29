-- Unreleased Panel schema. Edit this baseline directly; initialize a fresh database after changes.
CREATE TABLE schema_migrations (
    version     INT PRIMARY KEY,
    name        TEXT NOT NULL,
    sql_sha256  TEXT NOT NULL,
    schema_hash BYTEA NOT NULL,
    applied_at  TIMESTAMPTZ NOT NULL
);

-- Core identity, revocable HumanSession, and system settings tables (UUIDv7 primary keys).

CREATE TABLE users (
    id            UUID PRIMARY KEY,
    username      TEXT NOT NULL,
    email         TEXT NOT NULL,
    display_name  TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    global_role   TEXT NOT NULL CHECK (global_role IN ('admin', 'instructor', 'student')),
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL
);

CREATE UNIQUE INDEX uq_users_username_lower ON users (LOWER(username));
CREATE UNIQUE INDEX uq_users_email_lower ON users (LOWER(email));

CREATE TABLE user_identities (
    id         UUID PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL,
    subject    TEXT NOT NULL,
    email      TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (provider, subject)
);

CREATE TABLE user_sessions (
    id           UUID PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash   BYTEA NOT NULL UNIQUE,
    csrf_token   TEXT NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ
);

CREATE INDEX idx_user_sessions_active_user ON user_sessions (user_id) WHERE revoked_at IS NULL;
CREATE INDEX idx_user_sessions_expires_at ON user_sessions (expires_at);

CREATE TABLE system_settings (
    key        TEXT PRIMARY KEY,
    value_json JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

INSERT INTO system_settings (key, value_json, updated_at)
VALUES ('self_registration_enabled', 'false'::jsonb, NOW())
ON CONFLICT (key) DO NOTHING;

-- Personal API Tokens (PAT) and strictly append-only Audit Log tables.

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

-- Content-addressed BlobStore metadata, synchronous reference ledger, CAS Dataset Manifests,
-- and two-phase deleting Mark-and-Sweep GC indexes.

CREATE TABLE blob_objects (
    sha256          TEXT PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes      BIGINT NOT NULL CHECK (size_bytes >= 0),
    media_type      TEXT NOT NULL DEFAULT 'application/octet-stream',
    storage_backend TEXT NOT NULL DEFAULT 'localfs',
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleting')),
    created_at      TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_blob_objects_status_created ON blob_objects (status, created_at);

CREATE TABLE blob_references (
    id           UUID PRIMARY KEY,
    blob_sha256  TEXT NOT NULL CHECK (blob_sha256 ~ '^[0-9a-f]{64}$'),
    owner_type   TEXT NOT NULL CHECK (owner_type IN (
        'dataset_manifest',
        'draft_dataset',
        'draft_image',
        'revision_image',
        'submission_attachment',
        'intermediate_artifact',
        'report_attachment',
        'report_overflow',
        'diagnostic_overflow',
        'lease_upload',
        'plugin_asset'
    )),
    owner_id     TEXT NOT NULL,
    upload_scope TEXT NOT NULL DEFAULT '',
    upload_name  TEXT NOT NULL DEFAULT '',
    visibility   TEXT NOT NULL DEFAULT 'hidden' CHECK (visibility IN ('public', 'hidden', 'after_close')),
    expires_at   TIMESTAMPTZ,
    pruned_at    TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_blob_references_blob_sha256 ON blob_references (blob_sha256);
CREATE INDEX idx_blob_references_expiring ON blob_references (expires_at) WHERE expires_at IS NOT NULL AND pruned_at IS NULL;
CREATE INDEX idx_blob_references_owner ON blob_references (owner_type, owner_id);

CREATE TABLE dataset_manifests (
    dataset_digest       TEXT PRIMARY KEY CHECK (dataset_digest ~ '^[0-9a-f]{64}$'),
    manifest_blob_sha256 TEXT NOT NULL CHECK (manifest_blob_sha256 ~ '^[0-9a-f]{64}$'),
    manifest_json        JSONB NOT NULL,
    file_count           INT NOT NULL CHECK (file_count >= 0 AND file_count <= 5000),
    total_bytes          BIGINT NOT NULL CHECK (total_bytes >= 0 AND total_bytes <= 2147483648),
    created_at           TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_dataset_manifests_manifest_blob ON dataset_manifests (manifest_blob_sha256);

-- Judge Nodes, Enrollment Tokens, and Node Credentials (hash-only persistence).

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

-- Plugin Manifests, Problems (drafts + optimistic draft_version),
-- immutable Problem Revisions, and resource-level Problem Maintainers.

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
    problem_kind         TEXT NOT NULL DEFAULT 'atomic' CHECK (problem_kind IN ('atomic', 'group')),
    visibility_scope     TEXT NOT NULL DEFAULT 'library' CHECK (visibility_scope IN ('library', 'group_private')),
    owner_group_id       UUID REFERENCES problems(id) ON DELETE CASCADE,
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
CREATE INDEX idx_problems_kind_scope ON problems (problem_kind, visibility_scope, created_at DESC);
CREATE INDEX idx_problems_owner_group ON problems (owner_group_id) WHERE owner_group_id IS NOT NULL;
CREATE INDEX idx_problems_plugin ON problems (plugin_id, plugin_version);
CREATE INDEX idx_problems_draft_dataset ON problems (draft_dataset_digest) WHERE draft_dataset_digest IS NOT NULL;

CREATE TABLE problem_revisions (
    id                   UUID PRIMARY KEY,
    problem_id           UUID NOT NULL REFERENCES problems(id) ON DELETE RESTRICT,
    revision_no          INT NOT NULL CHECK (revision_no >= 1),
    title                TEXT NOT NULL,
    statement_md         TEXT NOT NULL,
    problem_kind         TEXT NOT NULL DEFAULT 'atomic' CHECK (problem_kind IN ('atomic', 'group')),
    plugin_id            TEXT NOT NULL,
    plugin_version       TEXT NOT NULL,
    problem_config_json  JSONB NOT NULL,
    dataset_digest       TEXT REFERENCES dataset_manifests(dataset_digest),
    default_scoring_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    archived_at          TIMESTAMPTZ,
    published_by         UUID NOT NULL REFERENCES users(id),
    created_at           TIMESTAMPTZ NOT NULL,
    visibility           TEXT NOT NULL CHECK (visibility IN ('private', 'public')),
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

-- Immutable Submissions (with same-tx effective score projection columns and nullable
-- Assessment linkage columns), narrow Evaluations, 1:1 Evaluation Plans
-- (staged_dag), 1:1 immutable Evaluation Reports, and discrete-transition Work Units.

CREATE TABLE submissions (
    id                         UUID PRIMARY KEY,
    user_id                    UUID NOT NULL REFERENCES users(id),
    problem_id                 UUID NOT NULL REFERENCES problems(id),
    problem_revision_id        UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE RESTRICT,
    assessment_id              UUID,
    assessment_item_id         UUID,
    assessment_attempt_id      UUID,
    answer_payload_json        JSONB NOT NULL,
    is_late                    BOOLEAN NOT NULL DEFAULT FALSE,
    late_penalty_ratio         DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (late_penalty_ratio >= 0 AND late_penalty_ratio <= 1),
    active_evaluation_id       UUID,
    next_eval_seq              INT NOT NULL DEFAULT 0 CHECK (next_eval_seq >= 0),
    effective_status           TEXT NOT NULL DEFAULT 'Pending' CHECK (effective_status IN ('Pending', 'Running', 'AwaitingReview', 'Completed', 'Failed', 'Canceled')),
    effective_verdict          TEXT CHECK (effective_verdict IS NULL OR effective_verdict IN (
        'Accepted', 'Partial', 'WrongAnswer', 'CompileError', 'TimeLimitExceeded',
        'MemoryLimitExceeded', 'OutputLimitExceeded', 'RuntimeError', 'SystemError', 'Graded', 'SelfCheck'
    )),
    effective_normalized_score DOUBLE PRECISION CHECK (effective_normalized_score IS NULL OR (effective_normalized_score >= 0 AND effective_normalized_score <= 1)),
    effective_points           DOUBLE PRECISION,
    has_review_record          BOOLEAN NOT NULL DEFAULT FALSE,
    late_waived                BOOLEAN NOT NULL DEFAULT FALSE,
    created_at                 TIMESTAMPTZ NOT NULL,
    submission_order           BIGINT GENERATED ALWAYS AS IDENTITY,
    CONSTRAINT submissions_self_check CHECK (effective_verdict IS DISTINCT FROM 'SelfCheck' OR (
        -- An automatic sibling in a mixed group may have a score override.
        assessment_id IS NULL AND effective_status = 'Completed'
        AND effective_normalized_score IS NULL AND effective_points IS NULL
    ))
);

CREATE INDEX idx_submissions_user_problem ON submissions (user_id, problem_id, created_at DESC);
CREATE INDEX idx_submissions_assessment ON submissions (assessment_id, user_id, assessment_item_id, created_at DESC);
CREATE INDEX idx_submissions_revision ON submissions (problem_revision_id);

CREATE TABLE evaluations (
    id                         UUID PRIMARY KEY,
    submission_id              UUID NOT NULL REFERENCES submissions(id) ON DELETE RESTRICT,
    parent_evaluation_id       UUID REFERENCES evaluations(id) ON DELETE CASCADE,
    group_member_id            TEXT,
    problem_revision_id        UUID REFERENCES problem_revisions(id) ON DELETE RESTRICT,
    member_points              DOUBLE PRECISION CHECK (member_points IS NULL OR member_points > 0),
    member_answer_payload_json JSONB,
    eval_seq                   INT NOT NULL CHECK (eval_seq >= 1),
    trigger_kind               TEXT NOT NULL CHECK (trigger_kind IN ('initial', 'single_rejudge', 'batch_rejudge')),
    force_override_reviewed    BOOLEAN NOT NULL DEFAULT FALSE,
    rejudge_batch_id           UUID,
    rejudge_reason             TEXT,
    status                     TEXT NOT NULL CHECK (status IN ('Pending', 'Running', 'AwaitingReview', 'Completed', 'Failed', 'Canceled')),
    verdict                    TEXT CHECK (verdict IS NULL OR verdict IN (
        'Accepted', 'Partial', 'WrongAnswer', 'CompileError', 'TimeLimitExceeded',
        'MemoryLimitExceeded', 'OutputLimitExceeded', 'RuntimeError', 'SystemError', 'Graded', 'SelfCheck'
    )),
    CHECK (
        (status IN ('Pending', 'Running', 'AwaitingReview') AND verdict IS NULL)
        OR (status = 'Failed' AND verdict = 'SystemError')
        OR (status = 'Completed' AND verdict IS NOT NULL)
        OR (status = 'Canceled')
    ),
    CHECK (
        (parent_evaluation_id IS NULL AND group_member_id IS NULL)
        OR (parent_evaluation_id IS NOT NULL AND group_member_id IS NOT NULL AND problem_revision_id IS NOT NULL AND member_points IS NOT NULL)
    ),
    auto_normalized_score      DOUBLE PRECISION CHECK (auto_normalized_score IS NULL OR (auto_normalized_score >= 0 AND auto_normalized_score <= 1)),
    effective_normalized_score DOUBLE PRECISION CHECK (effective_normalized_score IS NULL OR (effective_normalized_score >= 0 AND effective_normalized_score <= 1)),
    latest_review_id           UUID,
    CONSTRAINT evaluations_self_check CHECK (verdict IS DISTINCT FROM 'SelfCheck' OR (
        status = 'Completed' AND latest_review_id IS NULL
        AND auto_normalized_score IS NULL AND effective_normalized_score IS NULL
    )),
    next_review_seq            INT NOT NULL DEFAULT 0 CHECK (next_review_seq >= 0),
    summary                    TEXT NOT NULL DEFAULT '',
    started_at                 TIMESTAMPTZ,
    finished_at                TIMESTAMPTZ,
    created_at                 TIMESTAMPTZ NOT NULL,
    updated_at                 TIMESTAMPTZ NOT NULL
);

CREATE UNIQUE INDEX idx_evaluations_submission_top_seq
    ON evaluations (submission_id, eval_seq)
    WHERE parent_evaluation_id IS NULL;
CREATE UNIQUE INDEX idx_evaluations_parent_member_seq
    ON evaluations (parent_evaluation_id, group_member_id, eval_seq)
    WHERE parent_evaluation_id IS NOT NULL;
CREATE INDEX idx_evaluations_parent
    ON evaluations (parent_evaluation_id)
    WHERE parent_evaluation_id IS NOT NULL;
CREATE INDEX idx_evaluations_active_status ON evaluations (status) WHERE status IN ('Pending', 'Running');
CREATE INDEX idx_evaluations_submission ON evaluations (submission_id, eval_seq DESC);

ALTER TABLE submissions
    ADD CONSTRAINT fk_submissions_active_evaluation
    FOREIGN KEY (active_evaluation_id) REFERENCES evaluations(id);

-- 1:1 side table for staged_dag Execution Plans.
CREATE TABLE evaluation_plans (
    evaluation_id UUID PRIMARY KEY REFERENCES evaluations(id) ON DELETE CASCADE,
    plan_json     JSONB NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL
);

-- 1:1 side table storing immutable Grade Report JSON (written ONCE, never updated in place).
CREATE TABLE evaluation_reports (
    evaluation_id              UUID PRIMARY KEY REFERENCES evaluations(id) ON DELETE RESTRICT,
    report_json                JSONB NOT NULL,
    internal_full_report_sha256 TEXT REFERENCES blob_objects(sha256),
    created_at                 TIMESTAMPTZ NOT NULL
);

CREATE TABLE work_units (
    id                        UUID PRIMARY KEY,
    evaluation_id             UUID NOT NULL REFERENCES evaluations(id) ON DELETE CASCADE,
    stage_id                  TEXT NOT NULL,
    unit_id                   TEXT NOT NULL,
    kind                      TEXT NOT NULL CHECK (kind IN ('single_shot', 'plan', 'execute_unit', 'aggregate')),
    execution_class           TEXT NOT NULL CHECK (execution_class IN ('lightweight', 'isolated_single', 'heavy_parallel')),
    priority                  TEXT NOT NULL CHECK (priority IN ('interactive_realtime', 'normal_submission', 'single_rejudge', 'batch_rejudge')),
    status                    TEXT NOT NULL CHECK (status IN ('Queued', 'Dispatched', 'Succeeded', 'Failed', 'Canceled', 'Skipped')),
    node_id                   UUID REFERENCES judge_nodes(id),
    attempt_no                INT NOT NULL DEFAULT 0 CHECK (attempt_no >= 0),
    max_attempts              INT NOT NULL DEFAULT 3 CHECK (max_attempts >= 1),
    lease_id                  UUID,
    committed_lease_id        UUID,
    committed_seq_no          BIGINT,
    unit_payload_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    unit_outcome              TEXT CHECK (unit_outcome IS NULL OR unit_outcome IN ('PASSED', 'FAILED')),
    named_outputs_json        JSONB,
    unit_result_json          JSONB,
    unmatchable_since         TIMESTAMPTZ,
    diagnostic_summary_json   JSONB,
    diagnostic_overflow_sha256 TEXT REFERENCES blob_objects(sha256) ON DELETE SET NULL,
    dispatched_at             TIMESTAMPTZ,
    finished_at               TIMESTAMPTZ,
    created_at                TIMESTAMPTZ NOT NULL,
    updated_at                TIMESTAMPTZ NOT NULL,
    unit_metadata_json        JSONB
);

CREATE INDEX idx_work_units_evaluation ON work_units (evaluation_id);
CREATE INDEX idx_work_units_lease ON work_units (lease_id) WHERE lease_id IS NOT NULL;
CREATE INDEX idx_work_units_committed_ack ON work_units (committed_lease_id, committed_seq_no) WHERE committed_lease_id IS NOT NULL;
CREATE INDEX idx_work_units_terminal_finished ON work_units (finished_at) WHERE status IN ('Succeeded', 'Failed', 'Canceled', 'Skipped');

CREATE TABLE work_unit_retry_receipts (
    lease_id UUID PRIMARY KEY,
    work_unit_id UUID NOT NULL REFERENCES work_units(id) ON DELETE CASCADE,
    node_id UUID NOT NULL REFERENCES judge_nodes(id),
    seq_no BIGINT NOT NULL
);

CREATE INDEX idx_work_unit_retry_receipts_unit ON work_unit_retry_receipts (work_unit_id);
CREATE INDEX idx_work_units_unmatchable ON work_units (unmatchable_since)
    WHERE status = 'Queued' AND unmatchable_since IS NOT NULL;


-- Assessment (homework & exam), Assessment Item, resource-level collaboration roles
-- (Assessment Manager / Assessment Grader / participant roster), Assessment Attempt, and the
-- rebuildable assessment_item_scores gradebook projection.

CREATE TABLE assessments (
    id                       UUID PRIMARY KEY,
    title                    TEXT NOT NULL,
    description_md           TEXT NOT NULL DEFAULT '',
    access_mode              TEXT NOT NULL CHECK (access_mode IN ('public', 'invite_code', 'roster_only')),
    invite_code_hash         BYTEA,
    starts_at                TIMESTAMPTZ NOT NULL,
    ends_at                  TIMESTAMPTZ NOT NULL,
    closed_at                TIMESTAMPTZ,
    duration_seconds         INT CHECK (duration_seconds IS NULL OR duration_seconds > 0),
    late_policy              TEXT NOT NULL DEFAULT 'reject' CHECK (late_policy IN ('reject', 'accept_with_penalty', 'accept_no_penalty')),
    late_deadline            TIMESTAMPTZ,
    late_penalty_config_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    max_submissions          INT CHECK (max_submissions IS NULL OR max_submissions > 0),
    cooldown_seconds         INT NOT NULL DEFAULT 0 CHECK (cooldown_seconds >= 0),
    scoring_aggregation      TEXT NOT NULL DEFAULT 'best_score' CHECK (scoring_aggregation IN ('best_score', 'latest_submission')),
    visibility_during        TEXT NOT NULL DEFAULT 'score_and_verdict_only' CHECK (visibility_during IN ('none', 'score_and_verdict_only', 'case_summary', 'full_feedback')),
    visibility_after         TEXT NOT NULL DEFAULT 'full_feedback' CHECK (visibility_after IN ('none', 'score_and_verdict_only', 'case_summary', 'full_feedback')),
    shuffle_items            BOOLEAN NOT NULL DEFAULT FALSE,
    shuffle_options          BOOLEAN NOT NULL DEFAULT FALSE,
    created_by               UUID NOT NULL REFERENCES users(id),
    created_at               TIMESTAMPTZ NOT NULL,
    updated_at               TIMESTAMPTZ NOT NULL,
    CHECK (ends_at > starts_at)
);

CREATE TABLE assessment_items (
    id                    UUID PRIMARY KEY,
    assessment_id         UUID NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
    problem_id            UUID NOT NULL REFERENCES problems(id) ON DELETE RESTRICT,
    pinned_revision_id    UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE RESTRICT,
    ordinal               INT NOT NULL,
    max_points            DOUBLE PRECISION NOT NULL CHECK (max_points > 0),
    policy_overrides_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at            TIMESTAMPTZ NOT NULL,
    UNIQUE (assessment_id, ordinal)
);

CREATE INDEX idx_assessment_items_revision ON assessment_items (pinned_revision_id);

CREATE TABLE assessment_members (
    assessment_id UUID NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role          TEXT NOT NULL CHECK (role IN ('manager', 'grader', 'participant')),
    granted_by    UUID REFERENCES users(id),
    created_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (assessment_id, user_id, role)
);

CREATE INDEX idx_assessment_members_user ON assessment_members (user_id, role);

CREATE TABLE assessment_attempts (
    id                 UUID PRIMARY KEY,
    assessment_id      UUID NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
    user_id            UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    started_at         TIMESTAMPTZ NOT NULL,
    effective_deadline TIMESTAMPTZ NOT NULL,
    submitted_at       TIMESTAMPTZ,
    UNIQUE (assessment_id, user_id)
);

CREATE TABLE assessment_item_scores (
    assessment_id                UUID NOT NULL REFERENCES assessments(id) ON DELETE CASCADE,
    user_id                      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    assessment_item_id           UUID NOT NULL REFERENCES assessment_items(id) ON DELETE CASCADE,
    best_or_latest_submission_id UUID REFERENCES submissions(id),
    effective_normalized_score   DOUBLE PRECISION,
    effective_points             DOUBLE PRECISION,
    effective_verdict            TEXT,
    submission_count             INT NOT NULL DEFAULT 0,
    updated_at                   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (assessment_id, user_id, assessment_item_id)
);

ALTER TABLE submissions
    ADD CONSTRAINT fk_submissions_assessment FOREIGN KEY (assessment_id) REFERENCES assessments(id),
    ADD CONSTRAINT fk_submissions_assessment_item FOREIGN KEY (assessment_item_id) REFERENCES assessment_items(id),
    ADD CONSTRAINT fk_submissions_assessment_attempt FOREIGN KEY (assessment_attempt_id) REFERENCES assessment_attempts(id);

CREATE INDEX idx_submissions_assessment_page ON submissions (assessment_id, submission_order) WHERE assessment_id IS NOT NULL;

CREATE TABLE review_records (
    id                  UUID PRIMARY KEY,
    evaluation_id       UUID NOT NULL REFERENCES evaluations(id) ON DELETE RESTRICT,
    review_seq          INT NOT NULL CHECK (review_seq > 0),
    kind                TEXT NOT NULL CHECK (kind IN ('initial_review', 'score_override')),
    reviewer_id         UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    normalized_score    DOUBLE PRECISION NOT NULL CHECK (normalized_score BETWEEN 0 AND 1),
    score_item_scores   JSONB CHECK (jsonb_typeof(score_item_scores) = 'array'),
    comment             TEXT NOT NULL DEFAULT '',
    internal_note       TEXT NOT NULL DEFAULT '',
    waive_late_penalty  BOOLEAN NOT NULL DEFAULT FALSE,
    self_review         BOOLEAN NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ NOT NULL,
    UNIQUE (evaluation_id, review_seq),
    CHECK (kind <> 'initial_review' OR review_seq = 1)
);

ALTER TABLE evaluations ADD CONSTRAINT fk_evaluations_latest_review
    FOREIGN KEY (latest_review_id) REFERENCES review_records(id);

CREATE TABLE rejudge_batches (
    id                      UUID PRIMARY KEY,
    assessment_id           UUID REFERENCES assessments(id),
    problem_id              UUID REFERENCES problems(id),
    force_override_reviewed BOOLEAN NOT NULL,
    reason                  TEXT,
    upper_submission_id     UUID,
    upper_submission_order  BIGINT NOT NULL,
    cursor                  UUID,
    evaluations_created     BIGINT NOT NULL DEFAULT 0,
    reviewed_skipped        BIGINT NOT NULL DEFAULT 0,
    created_at              TIMESTAMPTZ NOT NULL,
    finished_at             TIMESTAMPTZ,
    skipped_count           BIGINT NOT NULL DEFAULT 0,
    CHECK (num_nonnulls(assessment_id, problem_id) = 1),
    CHECK (NOT force_override_reviewed OR (reason IS NOT NULL AND btrim(reason) <> ''))
);

CREATE INDEX idx_rejudge_batches_unfinished ON rejudge_batches (created_at, id) WHERE finished_at IS NULL;
CREATE INDEX idx_submissions_rejudge_assessment ON submissions (assessment_id, id) WHERE assessment_id IS NOT NULL;
CREATE INDEX idx_submissions_rejudge_practice ON submissions (problem_id, id) WHERE assessment_id IS NULL;
CREATE INDEX idx_submissions_order ON submissions (submission_order);

ALTER TABLE evaluations
    ADD CONSTRAINT fk_evaluations_rejudge_batch FOREIGN KEY (rejudge_batch_id) REFERENCES rejudge_batches(id),
    ADD CONSTRAINT ck_evaluations_rejudge_batch CHECK ((trigger_kind = 'batch_rejudge') = (rejudge_batch_id IS NOT NULL)),
    ADD CONSTRAINT ck_evaluations_force_reviewed CHECK (
        NOT force_override_reviewed OR (trigger_kind <> 'initial' AND rejudge_reason IS NOT NULL AND btrim(rejudge_reason) <> '')
    );

CREATE UNIQUE INDEX idx_evaluations_one_per_rejudge_batch ON evaluations (rejudge_batch_id, submission_id) WHERE rejudge_batch_id IS NOT NULL AND parent_evaluation_id IS NULL;
CREATE INDEX idx_evaluations_rejudge_in_progress ON evaluations (submission_id)
    WHERE trigger_kind <> 'initial' AND status IN ('Pending', 'Running');

CREATE UNIQUE INDEX idx_work_units_eval_stage_unit
    ON work_units (evaluation_id, stage_id, unit_id);

-- Immutable frontend static assets for Plugin Packages stored in BlobStore
-- and referenced synchronously via blob_references(owner_type = 'plugin_asset').

CREATE TABLE plugin_assets (
    plugin_id    TEXT NOT NULL,
    version      TEXT NOT NULL,
    asset_path   TEXT NOT NULL,
    blob_sha256  TEXT NOT NULL CHECK (blob_sha256 ~ '^[0-9a-f]{64}$'),
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (plugin_id, version, asset_path),
    FOREIGN KEY (plugin_id, version) REFERENCES plugins(plugin_id, version) ON DELETE CASCADE
);

CREATE INDEX idx_plugin_assets_blob ON plugin_assets (blob_sha256);


-- Auto-assign sequential Problem Code (P1000, P1001, ...) starting at 1000.

CREATE SEQUENCE problem_code_seq START WITH 1000 INCREMENT BY 1;
CREATE SEQUENCE problem_group_code_seq START WITH 1000 INCREMENT BY 1;

CREATE TABLE problem_group_draft_members (
    group_problem_id          UUID NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
    member_id                 TEXT NOT NULL,
    ordinal                   INT NOT NULL CHECK (ordinal >= 1),
    points                    DOUBLE PRECISION NOT NULL CHECK (points > 0),
    source_problem_id         UUID NOT NULL REFERENCES problems(id) ON DELETE RESTRICT,
    pinned_source_revision_id UUID REFERENCES problem_revisions(id) ON DELETE RESTRICT,
    created_at                TIMESTAMPTZ NOT NULL,
    updated_at                TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (group_problem_id, member_id),
    UNIQUE (group_problem_id, ordinal)
);

CREATE INDEX idx_pg_draft_members_source ON problem_group_draft_members (source_problem_id);
CREATE INDEX idx_pg_draft_members_pinned_rev ON problem_group_draft_members (pinned_source_revision_id) WHERE pinned_source_revision_id IS NOT NULL;

CREATE TABLE problem_group_revision_members (
    group_revision_id         UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE CASCADE,
    member_id                 TEXT NOT NULL,
    ordinal                   INT NOT NULL CHECK (ordinal >= 1),
    points                    DOUBLE PRECISION NOT NULL CHECK (points > 0),
    child_problem_id          UUID NOT NULL REFERENCES problems(id) ON DELETE RESTRICT,
    child_problem_revision_id UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE RESTRICT,
    PRIMARY KEY (group_revision_id, member_id),
    UNIQUE (group_revision_id, ordinal)
);

CREATE INDEX idx_pg_rev_members_child_rev ON problem_group_revision_members (child_problem_revision_id);
CREATE INDEX idx_pg_rev_members_child_prob ON problem_group_revision_members (child_problem_id);

CREATE TABLE draft_dataset_directories (
    problem_id UUID NOT NULL REFERENCES problems(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY (problem_id, path)
);

CREATE TABLE revision_dataset_directories (
    revision_id UUID NOT NULL REFERENCES problem_revisions(id) ON DELETE CASCADE,
    path TEXT NOT NULL,
    PRIMARY KEY (revision_id, path)
);
