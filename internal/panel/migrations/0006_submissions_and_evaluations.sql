-- 0006_submissions_and_evaluations.sql
-- Ticket 06: Immutable Submissions (with same-tx effective score projection columns and nullable
-- Assessment linkage columns reserved for Ticket 08), narrow Evaluations, 1:1 Evaluation Plans
-- (reserved for Slice 3 staged_dag), 1:1 immutable Evaluation Reports, and discrete-transition Work Units.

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
        'MemoryLimitExceeded', 'OutputLimitExceeded', 'RuntimeError', 'SystemError', 'Graded'
    )),
    effective_normalized_score DOUBLE PRECISION CHECK (effective_normalized_score IS NULL OR (effective_normalized_score >= 0 AND effective_normalized_score <= 1)),
    effective_points           DOUBLE PRECISION,
    has_review_record          BOOLEAN NOT NULL DEFAULT FALSE,
    late_waived                BOOLEAN NOT NULL DEFAULT FALSE,
    created_at                 TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_submissions_user_problem ON submissions (user_id, problem_id, created_at DESC);
CREATE INDEX idx_submissions_assessment ON submissions (assessment_id, user_id, assessment_item_id, created_at DESC);
CREATE INDEX idx_submissions_revision ON submissions (problem_revision_id);

CREATE TABLE evaluations (
    id                         UUID PRIMARY KEY,
    submission_id              UUID NOT NULL REFERENCES submissions(id) ON DELETE RESTRICT,
    eval_seq                   INT NOT NULL CHECK (eval_seq >= 1),
    trigger_kind               TEXT NOT NULL CHECK (trigger_kind IN ('initial', 'single_rejudge', 'batch_rejudge')),
    force_override_reviewed    BOOLEAN NOT NULL DEFAULT FALSE,
    rejudge_batch_id           UUID,
    rejudge_reason             TEXT,
    status                     TEXT NOT NULL CHECK (status IN ('Pending', 'Running', 'AwaitingReview', 'Completed', 'Failed', 'Canceled')),
    verdict                    TEXT CHECK (verdict IS NULL OR verdict IN (
        'Accepted', 'Partial', 'WrongAnswer', 'CompileError', 'TimeLimitExceeded',
        'MemoryLimitExceeded', 'OutputLimitExceeded', 'RuntimeError', 'SystemError', 'Graded'
    )),
    CHECK (
        (status IN ('Pending', 'Running', 'AwaitingReview') AND verdict IS NULL)
        OR (status = 'Failed' AND verdict = 'SystemError')
        OR (status = 'Completed' AND verdict IS NOT NULL)
        OR (status = 'Canceled')
    ),
    auto_normalized_score      DOUBLE PRECISION CHECK (auto_normalized_score IS NULL OR (auto_normalized_score >= 0 AND auto_normalized_score <= 1)),
    effective_normalized_score DOUBLE PRECISION CHECK (effective_normalized_score IS NULL OR (effective_normalized_score >= 0 AND effective_normalized_score <= 1)),
    latest_review_id           UUID,
    next_review_seq            INT NOT NULL DEFAULT 0 CHECK (next_review_seq >= 0),
    summary                    TEXT NOT NULL DEFAULT '',
    started_at                 TIMESTAMPTZ,
    finished_at                TIMESTAMPTZ,
    created_at                 TIMESTAMPTZ NOT NULL,
    updated_at                 TIMESTAMPTZ NOT NULL,
    UNIQUE (submission_id, eval_seq)
);

CREATE INDEX idx_evaluations_active_status ON evaluations (status) WHERE status IN ('Pending', 'Running');
CREATE INDEX idx_evaluations_submission ON evaluations (submission_id, eval_seq DESC);

ALTER TABLE submissions
    ADD CONSTRAINT fk_submissions_active_evaluation
    FOREIGN KEY (active_evaluation_id) REFERENCES evaluations(id);

-- 1:1 side table reserved for Slice 3 staged_dag Execution Plans.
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
    diagnostic_overflow_sha256 TEXT REFERENCES blob_objects(sha256),
    dispatched_at             TIMESTAMPTZ,
    finished_at               TIMESTAMPTZ,
    created_at                TIMESTAMPTZ NOT NULL,
    updated_at                TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_work_units_evaluation ON work_units (evaluation_id);
CREATE INDEX idx_work_units_lease ON work_units (lease_id) WHERE lease_id IS NOT NULL;
CREATE INDEX idx_work_units_committed_ack ON work_units (committed_lease_id, committed_seq_no) WHERE committed_lease_id IS NOT NULL;
CREATE INDEX idx_work_units_terminal_finished ON work_units (finished_at) WHERE status IN ('Succeeded', 'Failed', 'Canceled', 'Skipped');
