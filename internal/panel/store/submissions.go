package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Submission represents an immutable user submission permanently bound to a Problem Revision,
// alongside same-tx maintained effective score projection columns.
type Submission struct {
	ID                       uuid.UUID
	UserID                   uuid.UUID
	ProblemID                uuid.UUID
	ProblemRevisionID        uuid.UUID
	AssessmentID             *uuid.UUID
	AssessmentItemID         *uuid.UUID
	AssessmentAttemptID      *uuid.UUID
	AnswerPayloadJSON        []byte
	IsLate                   bool
	LatePenaltyRatio         float64
	ActiveEvaluationID       *uuid.UUID
	NextEvalSeq              int
	EffectiveStatus          string
	EffectiveVerdict         *string
	EffectiveNormalizedScore *float64
	EffectivePoints          *float64
	HasReviewRecord          bool
	LateWaived               bool
	CreatedAt                time.Time
}

// SubmissionStore provides typed SQL-first PostgreSQL access to submissions.
type SubmissionStore struct {
	pool *pgxpool.Pool
}

func NewSubmissionStore(pool *pgxpool.Pool) *SubmissionStore {
	return &SubmissionStore{pool: pool}
}

// CreateTx inserts an immutable Submission row.
func (s *SubmissionStore) CreateTx(ctx context.Context, tx pgx.Tx, sub Submission) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO submissions (
			id, user_id, problem_id, problem_revision_id,
			assessment_id, assessment_item_id, assessment_attempt_id,
			answer_payload_json, is_late, late_penalty_ratio,
			active_evaluation_id, next_eval_seq,
			effective_status, effective_verdict, effective_normalized_score, effective_points,
			has_review_record, late_waived, created_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7,
			$8, $9, $10,
			$11, $12,
			$13, $14, $15, $16,
			$17, $18, $19
		)`,
		sub.ID, sub.UserID, sub.ProblemID, sub.ProblemRevisionID,
		sub.AssessmentID, sub.AssessmentItemID, sub.AssessmentAttemptID,
		sub.AnswerPayloadJSON, sub.IsLate, sub.LatePenaltyRatio,
		sub.ActiveEvaluationID, sub.NextEvalSeq,
		sub.EffectiveStatus, sub.EffectiveVerdict, sub.EffectiveNormalizedScore, sub.EffectivePoints,
		sub.HasReviewRecord, sub.LateWaived, sub.CreatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// GetByID fetches a Submission by primary key.
func (s *SubmissionStore) GetByID(ctx context.Context, id uuid.UUID) (Submission, error) {
	return scanSubmission(s.pool.QueryRow(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at
		FROM submissions
		WHERE id = $1`, id))
}

// ListAssessment returns a stable, bounded page for activity staff.
func (s *SubmissionStore) ListAssessment(ctx context.Context, assessmentID uuid.UUID, after *uuid.UUID, limit int) ([]Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at
		FROM submissions
		WHERE assessment_id=$1 AND ($2::uuid IS NULL OR submission_order>(
			SELECT submission_order FROM submissions WHERE id=$2 AND assessment_id=$1))
		ORDER BY submission_order LIMIT $3`, assessmentID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Submission, error) {
		return scanSubmission(row)
	})
}

// GetForUpdateTx acquires a row-level FOR UPDATE lock on submissions(id).
// Global locking order invariant: ALWAYS lock submissions BEFORE evaluations.
func (s *SubmissionStore) GetForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Submission, error) {
	return scanSubmission(tx.QueryRow(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at
		FROM submissions
		WHERE id = $1
		FOR UPDATE`, id))
}

// AllocateNextEvalSeqTx atomically locks the submission row and allocates the next strictly
// monotonic eval_seq (starting at 1 for the initial Evaluation).
func (s *SubmissionStore) AllocateNextEvalSeqTx(ctx context.Context, tx pgx.Tx, submissionID uuid.UUID) (int, error) {
	var seq int
	err := tx.QueryRow(ctx, `
		UPDATE submissions
		SET next_eval_seq = next_eval_seq + 1
		WHERE id = $1
		RETURNING next_eval_seq`, submissionID).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return seq, err
}

// SetActiveEvaluationTx updates submissions.active_evaluation_id inside an active transaction.
func (s *SubmissionStore) SetActiveEvaluationTx(ctx context.Context, tx pgx.Tx, submissionID, evaluationID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `
		UPDATE submissions
		SET active_evaluation_id = $2
		WHERE id = $1`, submissionID, evaluationID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateEffectiveProjectionTx updates the same-tx effective score & status projection columns on submissions.
func (s *SubmissionStore) UpdateEffectiveProjectionTx(
	ctx context.Context,
	tx pgx.Tx,
	submissionID uuid.UUID,
	status string,
	verdict *string,
	normalizedScore *float64,
	points *float64,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE submissions
		SET effective_status = $2,
		    effective_verdict = $3,
		    effective_normalized_score = $4,
		    effective_points = $5
		WHERE id = $1`,
		submissionID, status, verdict, normalizedScore, points,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IsRevisionReferenced implements service.RevisionReferenceChecker inside ProblemService.DeleteRevision,
// blocking hard deletion of any Problem Revision referenced by at least one Submission.
func (s *SubmissionStore) IsRevisionReferenced(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM submissions WHERE problem_revision_id = $1
		)`, revisionID).Scan(&exists)
	return exists, err
}

func scanSubmission(row rowScanner) (Submission, error) {
	var sub Submission
	err := row.Scan(
		&sub.ID, &sub.UserID, &sub.ProblemID, &sub.ProblemRevisionID,
		&sub.AssessmentID, &sub.AssessmentItemID, &sub.AssessmentAttemptID,
		&sub.AnswerPayloadJSON, &sub.IsLate, &sub.LatePenaltyRatio,
		&sub.ActiveEvaluationID, &sub.NextEvalSeq,
		&sub.EffectiveStatus, &sub.EffectiveVerdict, &sub.EffectiveNormalizedScore, &sub.EffectivePoints,
		&sub.HasReviewRecord, &sub.LateWaived, &sub.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Submission{}, ErrNotFound
	}
	return sub, err
}
