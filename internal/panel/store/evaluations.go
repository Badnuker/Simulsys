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

func (s *EvaluationStore) CreateTx(ctx context.Context, tx pgx.Tx, e Evaluation) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO evaluations (
			id, submission_id, eval_seq, trigger_kind,
			force_override_reviewed, rejudge_batch_id, rejudge_reason,
			status, verdict, auto_normalized_score, effective_normalized_score,
			latest_review_id, next_review_seq, summary,
			started_at, finished_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4,
			$5, $6, $7,
			$8, $9, $10, $11,
			$12, $13, $14,
			$15, $16, $17, $18
		)`,
		e.ID, e.SubmissionID, e.EvalSeq, e.TriggerKind,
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
		SELECT id, submission_id, eval_seq, trigger_kind,
		       force_override_reviewed, rejudge_batch_id, rejudge_reason,
		       status, verdict, auto_normalized_score, effective_normalized_score,
		       latest_review_id, next_review_seq, summary,
		       started_at, finished_at, created_at, updated_at
		FROM evaluations
		WHERE id = $1`, id))
}

func (s *EvaluationStore) GetForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Evaluation, error) {
	return scanEvaluation(tx.QueryRow(ctx, `
		SELECT id, submission_id, eval_seq, trigger_kind,
		       force_override_reviewed, rejudge_batch_id, rejudge_reason,
		       status, verdict, auto_normalized_score, effective_normalized_score,
		       latest_review_id, next_review_seq, summary,
		       started_at, finished_at, created_at, updated_at
		FROM evaluations
		WHERE id = $1
		FOR UPDATE`, id))
}

func (s *EvaluationStore) ListBySubmission(ctx context.Context, submissionID uuid.UUID) ([]Evaluation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, submission_id, eval_seq, trigger_kind,
		       force_override_reviewed, rejudge_batch_id, rejudge_reason,
		       status, verdict, auto_normalized_score, effective_normalized_score,
		       latest_review_id, next_review_seq, summary,
		       started_at, finished_at, created_at, updated_at
		FROM evaluations
		WHERE submission_id = $1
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

// ListNonTerminal returns all Pending or Running evaluations (seam for Panel restart recovery / Ticket 07).
func (s *EvaluationStore) ListNonTerminal(ctx context.Context) ([]Evaluation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, submission_id, eval_seq, trigger_kind,
		       force_override_reviewed, rejudge_batch_id, rejudge_reason,
		       status, verdict, auto_normalized_score, effective_normalized_score,
		       latest_review_id, next_review_seq, summary,
		       started_at, finished_at, created_at, updated_at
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
		&e.ID, &e.SubmissionID, &e.EvalSeq, &e.TriggerKind,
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
