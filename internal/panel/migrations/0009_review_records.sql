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
