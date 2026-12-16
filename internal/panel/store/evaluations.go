package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Evaluation trigger kinds.
const (
	EvalTriggerInitial       = "initial"
	EvalTriggerSingleRejudge = "single_rejudge"
	EvalTriggerBatchRejudge  = "batch_rejudge"
)

// Evaluation mirrors a narrow row in the evaluations table (NO large JSON payloads).
type Evaluation struct {
	ID                       uuid.UUID
	SubmissionID             uuid.UUID
	ParentEvaluationID       *uuid.UUID
	GroupMemberID            *string
	ProblemRevisionID        *uuid.UUID
	MemberPoints             *float64
	MemberAnswerPayloadJSON  []byte
	EvalSeq                  int
	TriggerKind              string
	ForceOverrideReviewed    bool
	RejudgeBatchID           *uuid.UUID
	RejudgeReason            *string
	Status                   string
	Verdict                  *string
	AutoNormalizedScore      *float64
	EffectiveNormalizedScore *float64
	LatestReviewID           *uuid.UUID
	NextReviewSeq            int
	Summary                  string
	StartedAt                *time.Time
	FinishedAt               *time.Time
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// EvaluationPlan mirrors a 1:1 row in evaluation_plans storing the validated Execution Plan topology.
type EvaluationPlan struct {
	EvaluationID uuid.UUID
	PlanJSON     []byte
	CreatedAt    time.Time
}

// EvaluationReport mirrors a 1:1 immutable row in evaluation_reports.
type EvaluationReport struct {
	EvaluationID             uuid.UUID
	ReportJSON               []byte
	InternalFullReportSHA256 *string
	CreatedAt                time.Time
}

// EvaluationStore provides typed SQL-first PostgreSQL access to evaluations and evaluation_reports.
type EvaluationStore struct {
	pool *pgxpool.Pool
}

func NewEvaluationStore(pool *pgxpool.Pool) *EvaluationStore {
	return &EvaluationStore{pool: pool}
}

const evaluationSelectCols = `id, submission_id, parent_evaluation_id, group_member_id, problem_revision_id,
		member_points, member_answer_payload_json, eval_seq, trigger_kind,
		force_override_reviewed, rejudge_batch_id, rejudge_reason,
		status, verdict, auto_normalized_score, effective_normalized_score,
		latest_review_id, next_review_seq, summary,
		started_at, finished_at, created_at, updated_at`

func (s *EvaluationStore) CreateTx(ctx context.Context, tx pgx.Tx, e Evaluation) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO evaluations (
			id, submission_id, parent_evaluation_id, group_member_id, problem_revision_id,
			member_points, member_answer_payload_json, eval_seq, trigger_kind,
			force_override_reviewed, rejudge_batch_id, rejudge_reason,
			status, verdict, auto_normalized_score, effective_normalized_score,
			latest_review_id, next_review_seq, summary,
			started_at, finished_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9,
			$10, $11, $12,
			$13, $14, $15, $16,
			$17, $18, $19,
			$20, $21, $22, $23
		)`,
		e.ID, e.SubmissionID, e.ParentEvaluationID, e.GroupMemberID, e.ProblemRevisionID,
		e.MemberPoints, e.MemberAnswerPayloadJSON, e.EvalSeq, e.TriggerKind,
		e.ForceOverrideReviewed, e.RejudgeBatchID, e.RejudgeReason,
		e.Status, e.Verdict, e.AutoNormalizedScore, e.EffectiveNormalizedScore,
		e.LatestReviewID, e.NextReviewSeq, e.Summary,
		e.StartedAt, e.FinishedAt, e.CreatedAt, e.UpdatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *EvaluationStore) GetByID(ctx context.Context, id uuid.UUID) (Evaluation, error) {
	return scanEvaluation(s.pool.QueryRow(ctx, `
		SELECT `+evaluationSelectCols+`
		FROM evaluations
		WHERE id = $1`, id))
}

func (s *EvaluationStore) GetForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Evaluation, error) {
	return scanEvaluation(tx.QueryRow(ctx, `
		SELECT `+evaluationSelectCols+`
		FROM evaluations
		WHERE id = $1
		FOR UPDATE`, id))
}

func (s *EvaluationStore) ListBySubmission(ctx context.Context, submissionID uuid.UUID) ([]Evaluation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+evaluationSelectCols+`
		FROM evaluations
		WHERE submission_id = $1 AND parent_evaluation_id IS NULL
		ORDER BY eval_seq DESC`, submissionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Evaluation
	for rows.Next() {
		ev, err := scanEvaluation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ListChildrenByParent returns the latest child Evaluation per group_member_id for parentEvaluationID.
func (s *EvaluationStore) ListChildrenByParent(ctx context.Context, parentEvaluationID uuid.UUID) ([]Evaluation, error) {
	return listChildrenByParent(ctx, s.pool, parentEvaluationID)
}

// ListChildrenByParentTx returns the latest child Evaluation per group_member_id inside tx.
func (s *EvaluationStore) ListChildrenByParentTx(ctx context.Context, tx pgx.Tx, parentEvaluationID uuid.UUID) ([]Evaluation, error) {
	return listChildrenByParent(ctx, tx, parentEvaluationID)
}

// GetLatestChildForUpdateTx locks and returns the latest child Evaluation for (parentEvaluationID, memberID).
func (s *EvaluationStore) GetLatestChildForUpdateTx(ctx context.Context, tx pgx.Tx, parentEvaluationID uuid.UUID, memberID string) (Evaluation, error) {
	return scanEvaluation(tx.QueryRow(ctx, `
		SELECT `+evaluationSelectCols+`
		FROM evaluations
		WHERE parent_evaluation_id = $1 AND group_member_id = $2
		ORDER BY eval_seq DESC
		LIMIT 1
		FOR UPDATE`, parentEvaluationID, memberID))
}

// HasReviewForParentMemberTx reports whether any child Evaluation for (parentEvaluationID, memberID)
// has at least one committed Review Record.
func (s *EvaluationStore) HasReviewForParentMemberTx(ctx context.Context, tx pgx.Tx, parentEvaluationID uuid.UUID, memberID string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM evaluations e
			JOIN review_records r ON r.evaluation_id = e.id
			WHERE e.parent_evaluation_id = $1 AND e.group_member_id = $2
		)`, parentEvaluationID, memberID).Scan(&exists)
	return exists, err
}

func listChildrenByParent(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, parentEvaluationID uuid.UUID,
) ([]Evaluation, error) {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT ON (group_member_id) `+evaluationSelectCols+`
		FROM evaluations
		WHERE parent_evaluation_id = $1
		ORDER BY group_member_id ASC, eval_seq DESC`, parentEvaluationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Evaluation
	for rows.Next() {
		ev, err := scanEvaluation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// UpdateGroupAggregateTx updates a parent Problem Group Evaluation's aggregated status, verdict, scores, and summary.
func (s *EvaluationStore) UpdateGroupAggregateTx(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	status string,
	verdict *string,
	autoNormalizedScore *float64,
	effectiveNormalizedScore *float64,
	summary string,
	finishedAt *time.Time,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE evaluations
		SET status = $2,
		    verdict = $3,
		    auto_normalized_score = $4,
		    effective_normalized_score = $5,
		    summary = $6,
		    started_at = COALESCE(started_at, $8),
		    finished_at = $7,
		    updated_at = $8
		WHERE id = $1`,
		id, status, verdict, autoNormalizedScore, effectiveNormalizedScore, summary, finishedAt, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CancelChildrenByParentTx cancels all open or AwaitingReview child Evaluations belonging to parentEvaluationID.
func (s *EvaluationStore) CancelChildrenByParentTx(ctx context.Context, tx pgx.Tx, parentEvaluationID uuid.UUID, now time.Time) ([]Evaluation, error) {
	rows, err := tx.Query(ctx, `
		UPDATE evaluations
		SET status = 'Canceled',
		    verdict = NULL,
		    auto_normalized_score = NULL,
		    effective_normalized_score = NULL,
		    summary = '',
		    finished_at = $2,
		    updated_at = $2
		WHERE parent_evaluation_id = $1 AND status IN ('Pending', 'Running', 'AwaitingReview')
		RETURNING `+evaluationSelectCols, parentEvaluationID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Evaluation
	for rows.Next() {
		ev, err := scanEvaluation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// MarkRunningTx transitions a Pending Evaluation to Running (verdict remains NULL) on first Work Unit dispatch.
// Already-Running Evaluations keep their started_at and never regress to Pending.
func (s *EvaluationStore) MarkRunningTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	tag, err := tx.Exec(ctx, `
		UPDATE evaluations
		SET status = 'Running',
		    verdict = NULL,
		    started_at = COALESCE(started_at, $2),
		    updated_at = $2
		WHERE id = $1 AND status IN ('Pending', 'Running')`,
		id, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// CompleteAutoTx transitions a Running/Pending Evaluation into Completed, AwaitingReview, or Failed.
func (s *EvaluationStore) CompleteAutoTx(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	status string,
	verdict *string,
	autoNormalizedScore *float64,
	summary string,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE evaluations
		SET status = $2,
		    verdict = $3,
		    auto_normalized_score = $4,
		    effective_normalized_score = $4,
		    summary = $5,
		    finished_at = $6,
		    updated_at = $6
		WHERE id = $1 AND status IN ('Pending', 'Running')`,
		id, status, verdict, autoNormalizedScore, summary, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// CancelTx transitions an open Evaluation to Canceled without preserving an automatic score.
func (s *EvaluationStore) CancelTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	tag, err := tx.Exec(ctx, `
		UPDATE evaluations SET status = 'Canceled', verdict = NULL, auto_normalized_score = NULL,
			effective_normalized_score = NULL, summary = '', finished_at = $2, updated_at = $2
		WHERE id = $1 AND status IN ('Pending', 'Running', 'AwaitingReview')`, id, now)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return err
}

// InsertPlanOnceTx inserts the 1:1 evaluation_plans record once after Plan validation succeeds.
func (s *EvaluationStore) InsertPlanOnceTx(ctx context.Context, tx pgx.Tx, p EvaluationPlan) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO evaluation_plans (evaluation_id, plan_json, created_at)
		VALUES ($1, $2, $3)`,
		p.EvaluationID, p.PlanJSON, p.CreatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// GetPlan fetches the 1:1 evaluation_plans record for evaluationID.
func (s *EvaluationStore) GetPlan(ctx context.Context, evaluationID uuid.UUID) (EvaluationPlan, error) {
	return scanEvaluationPlan(s.pool.QueryRow(ctx, `
		SELECT evaluation_id, plan_json, created_at
		FROM evaluation_plans
		WHERE evaluation_id = $1`, evaluationID))
}

// GetPlanTx fetches the 1:1 evaluation_plans record within an active transaction.
func (s *EvaluationStore) GetPlanTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID) (EvaluationPlan, error) {
	return scanEvaluationPlan(tx.QueryRow(ctx, `
		SELECT evaluation_id, plan_json, created_at
		FROM evaluation_plans
		WHERE evaluation_id = $1`, evaluationID))
}

// ListPlansForNonTerminal loads all evaluation_plans rows belonging to Pending or Running evaluations
// for Panel startup DAG reconciliation.
func (s *EvaluationStore) ListPlansForNonTerminal(ctx context.Context) ([]EvaluationPlan, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.evaluation_id, p.plan_json, p.created_at
		FROM evaluation_plans p
		JOIN evaluations e ON e.id = p.evaluation_id
		WHERE e.status IN ('Pending', 'Running')
		ORDER BY p.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EvaluationPlan
	for rows.Next() {
		p, err := scanEvaluationPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scanEvaluationPlan(row rowScanner) (EvaluationPlan, error) {
	var p EvaluationPlan
	err := row.Scan(&p.EvaluationID, &p.PlanJSON, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return EvaluationPlan{}, ErrNotFound
	}
	return p, err
}

// InsertReportOnceTx inserts the 1:1 immutable evaluation_reports record (written ONCE, never modified).
func (s *EvaluationStore) InsertReportOnceTx(ctx context.Context, tx pgx.Tx, r EvaluationReport) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO evaluation_reports (evaluation_id, report_json, internal_full_report_sha256, created_at)
		VALUES ($1, $2, $3, $4)`,
		r.EvaluationID, r.ReportJSON, r.InternalFullReportSHA256, r.CreatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// GetReport fetches the 1:1 immutable evaluation_reports record for evaluationID.
func (s *EvaluationStore) GetReport(ctx context.Context, evaluationID uuid.UUID) (EvaluationReport, error) {
	var r EvaluationReport
	err := s.pool.QueryRow(ctx, `
		SELECT evaluation_id, report_json, internal_full_report_sha256, created_at
		FROM evaluation_reports
		WHERE evaluation_id = $1`, evaluationID).Scan(
		&r.EvaluationID, &r.ReportJSON, &r.InternalFullReportSHA256, &r.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return EvaluationReport{}, ErrNotFound
	}
	return r, err
}

// ListNonTerminal returns all Pending or Running evaluations for Panel restart recovery.
func (s *EvaluationStore) ListNonTerminal(ctx context.Context) ([]Evaluation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+evaluationSelectCols+`
		FROM evaluations
		WHERE status IN ('Pending', 'Running')
		ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Evaluation
	for rows.Next() {
		ev, err := scanEvaluation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func scanEvaluation(row rowScanner) (Evaluation, error) {
	var e Evaluation
	err := row.Scan(
		&e.ID, &e.SubmissionID, &e.ParentEvaluationID, &e.GroupMemberID, &e.ProblemRevisionID,
		&e.MemberPoints, &e.MemberAnswerPayloadJSON, &e.EvalSeq, &e.TriggerKind,
		&e.ForceOverrideReviewed, &e.RejudgeBatchID, &e.RejudgeReason,
		&e.Status, &e.Verdict, &e.AutoNormalizedScore, &e.EffectiveNormalizedScore,
		&e.LatestReviewID, &e.NextReviewSeq, &e.Summary,
		&e.StartedAt, &e.FinishedAt, &e.CreatedAt, &e.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Evaluation{}, ErrNotFound
	}
	return e, err
}
