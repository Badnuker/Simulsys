-- 0008_assessments_and_gradebook.sql
-- Ticket 08: Assessment (homework & exam), Assessment Item, resource-level collaboration roles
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
    effective_points             DOUBLE PRECISION NOT NULL DEFAULT 0,
    effective_verdict            TEXT,
    submission_count             INT NOT NULL DEFAULT 0,
    updated_at                   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (assessment_id, user_id, assessment_item_id)
);

ALTER TABLE submissions
    ADD COLUMN submission_order BIGINT GENERATED ALWAYS AS IDENTITY,
    ADD CONSTRAINT fk_submissions_assessment FOREIGN KEY (assessment_id) REFERENCES assessments(id),
    ADD CONSTRAINT fk_submissions_assessment_item FOREIGN KEY (assessment_item_id) REFERENCES assessment_items(id),
    ADD CONSTRAINT fk_submissions_assessment_attempt FOREIGN KEY (assessment_attempt_id) REFERENCES assessment_attempts(id);

CREATE INDEX idx_submissions_assessment_page ON submissions (assessment_id, submission_order) WHERE assessment_id IS NOT NULL;
