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
	RejudgeInProgress        bool
	ScoredPortion            *ScoredPortion
	GradebookPoints          *float64
}

// ScoredPortion describes a mixed practice group, never a whole-group grade.
type ScoredPortion struct {
	Earned    float64 `json:"earned"`
	Maximum   float64 `json:"maximum"`
	SelfCheck float64 `json:"self_check"`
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

// practicePortions takes the caller's practice_parents, counting only the latest
// run per member. Zero contributes to the maximum; self-checks never do.
const practicePortions = `
	SELECT parent_evaluation_id, sum(score * member_points) AS earned,
	       sum(member_points) FILTER (WHERE score IS NOT NULL) AS maximum,
	       sum(member_points) FILTER (WHERE verdict = 'SelfCheck') AS self_check_points
	FROM (
		SELECT DISTINCT ON (e.parent_evaluation_id, e.group_member_id)
		       e.parent_evaluation_id, e.verdict, e.effective_normalized_score AS score, e.member_points
		FROM practice_parents a JOIN evaluations e ON e.parent_evaluation_id = a.active_evaluation_id
		ORDER BY e.parent_evaluation_id, e.group_member_id, e.eval_seq DESC
	) members GROUP BY parent_evaluation_id`

// Keep the projection, progress hint and latest member runs in one MVCC snapshot.
// Only a mixed practice group has both a SelfCheck verdict and scored members.
const submissionResultColumns = `, EXISTS (SELECT 1 FROM evaluations e
	WHERE e.submission_id=submissions.id AND e.trigger_kind <> 'initial' AND e.status IN ('Pending','Running')) AS rejudging,
	CASE WHEN assessment_id IS NULL AND effective_verdict = 'SelfCheck' THEN (
		WITH practice_parents AS (SELECT submissions.active_evaluation_id)
		SELECT json_build_object('earned', earned, 'maximum', maximum, 'self_check', self_check_points)
		FROM (` + practicePortions + `) portion WHERE earned IS NOT NULL
	) END AS portion,
	(SELECT g.effective_points FROM assessment_item_scores g
	 WHERE g.assessment_id=submissions.assessment_id AND g.user_id=submissions.user_id
	 AND g.assessment_item_id=submissions.assessment_item_id AND g.best_or_latest_submission_id=submissions.id) AS gradebook_points`

// GetByID fetches a Submission by primary key.
func (s *SubmissionStore) GetByID(ctx context.Context, id uuid.UUID) (Submission, error) {
	return scanSubmission(s.pool.QueryRow(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at`+submissionResultColumns+`
		FROM submissions
		WHERE id = $1`, id), true)
}

// SubmissionFilter parameterizes cursor-paginated Submission listing ordered newest-first.
type SubmissionFilter struct {
	ExcludeUserID *uuid.UUID
	UserID        *uuid.UUID
	ProblemID     *uuid.UUID
	AssessmentID  *uuid.UUID
	Status        string
	Verdict       string
	After         *uuid.UUID
	Limit         int
}

// List returns a cursor-paginated slice of Submissions ordered by submission_order DESC.
func (s *SubmissionStore) List(ctx context.Context, f SubmissionFilter) ([]Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at`+submissionResultColumns+`
		FROM submissions
		WHERE ($1::uuid IS NULL OR user_id = $1)
		  AND ($2::uuid IS NULL OR problem_id = $2)
		  AND ($3::uuid IS NULL OR assessment_id = $3)
		  AND ($4::text = '' OR effective_status = $4)
		  AND ($5::text = '' OR effective_verdict = $5)
		  AND ($6::uuid IS NULL OR submission_order < (SELECT submission_order FROM submissions WHERE id = $6))
		  AND ($8::uuid IS NULL OR user_id <> $8)
		ORDER BY submission_order DESC
		LIMIT $7`,
		f.UserID, f.ProblemID, f.AssessmentID, f.Status, f.Verdict, f.After, f.Limit, f.ExcludeUserID,
	)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Submission, error) {
		return scanSubmission(row, true)
	})
}

// ListAssessment returns a stable, bounded page for activity staff.
func (s *SubmissionStore) ListAssessment(ctx context.Context, assessmentID uuid.UUID, after *uuid.UUID, limit int) ([]Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, problem_id, problem_revision_id,
		       assessment_id, assessment_item_id, assessment_attempt_id,
		       answer_payload_json, is_late, late_penalty_ratio,
		       active_evaluation_id, next_eval_seq,
		       effective_status, effective_verdict, effective_normalized_score, effective_points,
		       has_review_record, late_waived, created_at`+submissionResultColumns+`
		FROM submissions
		WHERE assessment_id=$1 AND ($2::uuid IS NULL OR submission_order>(
			SELECT submission_order FROM submissions WHERE id=$2 AND assessment_id=$1))
		ORDER BY submission_order LIMIT $3`, assessmentID, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Submission, error) {
		return scanSubmission(row, true)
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
		FOR UPDATE`, id), false)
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

// ActivateReadyRejudgeTx requires the Submission lock and a just-finalized, still-unreviewed
// candidate. The new active run must not inherit a waiver from the previous active run.
func (s *SubmissionStore) ActivateReadyRejudgeTx(ctx context.Context, tx pgx.Tx, sub Submission, eval Evaluation) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE submissions s
		SET active_evaluation_id=$2, late_waived=false
		FROM evaluations current
		WHERE s.id=$1 AND current.id=s.active_evaluation_id AND current.eval_seq < $3`,
		sub.ID, eval.ID, eval.EvalSeq)
	return tag.RowsAffected() != 0, err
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

func scanSubmission(row rowScanner, includeResults bool) (Submission, error) {
	var sub Submission
	dest := []any{
		&sub.ID, &sub.UserID, &sub.ProblemID, &sub.ProblemRevisionID,
		&sub.AssessmentID, &sub.AssessmentItemID, &sub.AssessmentAttemptID,
		&sub.AnswerPayloadJSON, &sub.IsLate, &sub.LatePenaltyRatio,
		&sub.ActiveEvaluationID, &sub.NextEvalSeq,
		&sub.EffectiveStatus, &sub.EffectiveVerdict, &sub.EffectiveNormalizedScore, &sub.EffectivePoints,
		&sub.HasReviewRecord, &sub.LateWaived, &sub.CreatedAt,
	}
	if includeResults {
		dest = append(dest, &sub.RejudgeInProgress, &sub.ScoredPortion, &sub.GradebookPoints)
	}
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Submission{}, ErrNotFound
	}
	return sub, err
}
