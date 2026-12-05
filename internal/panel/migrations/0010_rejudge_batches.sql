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

CREATE UNIQUE INDEX idx_evaluations_one_per_rejudge_batch ON evaluations (rejudge_batch_id, submission_id) WHERE rejudge_batch_id IS NOT NULL;
CREATE INDEX idx_evaluations_rejudge_in_progress ON evaluations (submission_id)
    WHERE trigger_kind <> 'initial' AND status IN ('Pending', 'Running');
