package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type RejudgeBatch struct {
	ID                    uuid.UUID  `json:"id"`
	AssessmentID          *uuid.UUID `json:"assessment_id,omitempty"`
	ProblemID             *uuid.UUID `json:"problem_id,omitempty"`
	ForceOverrideReviewed bool       `json:"force_override_reviewed"`
	Reason                *string    `json:"reason,omitempty"`
	Cursor                *uuid.UUID `json:"cursor"`
	EvaluationsCreated    int64      `json:"evaluations_created"`
	ReviewedSkipped       int64      `json:"reviewed_skipped"`
	SkippedCount          int64      `json:"skipped_count"`
	CreatedAt             time.Time  `json:"created_at"`
	FinishedAt            *time.Time `json:"finished_at,omitempty"`
	UpperSubmissionID     *uuid.UUID `json:"-"`
	UpperSubmissionOrder  int64      `json:"-"`
}

type RejudgeBatchStore struct {
	pool *pgxpool.Pool
}

func NewRejudgeBatchStore(pool *pgxpool.Pool) *RejudgeBatchStore {
	return &RejudgeBatchStore{pool: pool}
}

// CreateTx captures both a primary-key bound and an insertion-order bound. UUIDv7
// values created later in the same millisecond or after clock rollback can sort earlier.
func (s *RejudgeBatchStore) CreateTx(ctx context.Context, tx pgx.Tx, batch RejudgeBatch) error {
	predicate, scopeID := batch.submissionScope()
	_, err := tx.Exec(ctx, `INSERT INTO rejudge_batches (id, assessment_id, problem_id, force_override_reviewed,
		reason, created_at, upper_submission_id, upper_submission_order)
		VALUES ($2,$3,$4,$5,$6,$7,
			(SELECT s.id FROM submissions s WHERE `+predicate+` ORDER BY s.id DESC LIMIT 1),
			COALESCE((SELECT submission_order FROM submissions ORDER BY submission_order DESC LIMIT 1),0))`,
		scopeID, batch.ID, batch.AssessmentID, batch.ProblemID, batch.ForceOverrideReviewed, batch.Reason, batch.CreatedAt)
	if IsForeignKeyViolation(err) {
		return ErrNotFound
	}
	return err
}

const rejudgeBatchColumns = `id, assessment_id, problem_id, force_override_reviewed, reason, cursor,
	evaluations_created, reviewed_skipped, skipped_count, created_at, finished_at, upper_submission_id, upper_submission_order`

func (s *RejudgeBatchStore) Get(ctx context.Context, id uuid.UUID) (RejudgeBatch, error) {
	return scanRejudgeBatch(s.pool.QueryRow(ctx, `SELECT `+rejudgeBatchColumns+` FROM rejudge_batches WHERE id=$1`, id))
}

func (s *RejudgeBatchStore) NextForUpdateTx(ctx context.Context, tx pgx.Tx) (RejudgeBatch, error) {
	return scanRejudgeBatch(tx.QueryRow(ctx, `SELECT `+rejudgeBatchColumns+` FROM rejudge_batches
		WHERE finished_at IS NULL ORDER BY created_at,id LIMIT 1 FOR UPDATE`))
}

func scanRejudgeBatch(row pgx.Row) (b RejudgeBatch, err error) {
	err = row.Scan(&b.ID, &b.AssessmentID, &b.ProblemID, &b.ForceOverrideReviewed, &b.Reason, &b.Cursor,
		&b.EvaluationsCreated, &b.ReviewedSkipped, &b.SkippedCount, &b.CreatedAt, &b.FinishedAt, &b.UpperSubmissionID, &b.UpperSubmissionOrder)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return b, err
}

func (b RejudgeBatch) submissionScope() (string, uuid.UUID) {
	if b.AssessmentID != nil {
		return `s.assessment_id=$1`, *b.AssessmentID
	}
	return `s.problem_id=$1 AND s.assessment_id IS NULL`, *b.ProblemID
}

type RejudgeCandidate struct {
	ID                 uuid.UUID
	HasReviewRecord    bool
	ExecutionMode      string
	PluginEnabled      bool
	ProblemKind        string
	ProblemRevisionID  uuid.UUID
	ActiveEvaluationID *uuid.UUID
}

const frozenRejudgeTarget = `FROM submissions s JOIN problem_revisions r ON r.id=s.problem_revision_id
	LEFT JOIN plugins p ON r.problem_kind='atomic' AND p.plugin_id=r.plugin_id AND p.version=r.plugin_version`

type RejudgeTarget struct {
	RejudgeCandidate
	AssessmentID *uuid.UUID
	ProblemID    uuid.UUID
}

// RejudgeTargetForUpdateTx locks the Submission without fetching its immutable Answer Payload.
func (s *SubmissionStore) RejudgeTargetForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (target RejudgeTarget, err error) {
	err = tx.QueryRow(ctx, `SELECT s.id, s.has_review_record, COALESCE(p.execution_mode, ''), COALESCE(p.enabled, false),
		r.problem_kind, s.problem_revision_id, s.active_evaluation_id, s.assessment_id, s.problem_id
		`+frozenRejudgeTarget+` WHERE s.id=$1 FOR UPDATE OF s`, id).
		Scan(&target.ID, &target.HasReviewRecord, &target.ExecutionMode, &target.PluginEnabled,
			&target.ProblemKind, &target.ProblemRevisionID, &target.ActiveEvaluationID, &target.AssessmentID, &target.ProblemID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return target, err
}

// PageForUpdateTx acquires Submission locks in key order before creating any Evaluations.
func (s *RejudgeBatchStore) PageForUpdateTx(ctx context.Context, tx pgx.Tx, b RejudgeBatch, limit int) ([]RejudgeCandidate, error) {
	if b.UpperSubmissionID == nil {
		return nil, nil
	}
	predicate, scopeID := b.submissionScope()
	rows, err := tx.Query(ctx, `SELECT s.id, s.has_review_record, COALESCE(p.execution_mode, ''), COALESCE(p.enabled, false),
		r.problem_kind, s.problem_revision_id, s.active_evaluation_id
		`+frozenRejudgeTarget+`
		WHERE `+predicate+` AND s.id > COALESCE($2::uuid, '00000000-0000-0000-0000-000000000000')
		AND s.id <= $3 AND s.submission_order <= $4
		ORDER BY s.id LIMIT $5 FOR UPDATE OF s`, scopeID, b.Cursor, b.UpperSubmissionID, b.UpperSubmissionOrder, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[RejudgeCandidate])
}

func (s *RejudgeBatchStore) AdvanceTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, cursor *uuid.UUID, created, reviewedSkipped, skippedCount int, finishedAt *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE rejudge_batches SET cursor=$2, evaluations_created=evaluations_created+$3,
		reviewed_skipped=reviewed_skipped+$4, skipped_count=skipped_count+$5, finished_at=$6 WHERE id=$1`,
		id, cursor, created, reviewedSkipped, skippedCount, finishedAt)
	return err
}
