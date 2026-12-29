package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	ReviewKindInitial  = "initial_review"
	ReviewKindOverride = "score_override"
)

type ReviewScoreItem struct {
	ScoreItemID string  `json:"score_item_id"`
	Score       float64 `json:"score"`
	MaxScore    float64 `json:"max_score"`
	Comment     string  `json:"comment,omitempty"`
}

type ReviewRecord struct {
	ID               uuid.UUID         `json:"id"`
	EvaluationID     uuid.UUID         `json:"evaluation_id"`
	GroupMemberID    *string           `json:"member_id,omitempty"`
	ReviewSeq        int               `json:"review_seq"`
	Kind             string            `json:"kind"`
	ReviewerID       uuid.UUID         `json:"reviewer_id"`
	NormalizedScore  float64           `json:"normalized_score"`
	ScoreItemScores  []ReviewScoreItem `json:"score_item_scores,omitempty"`
	Comment          string            `json:"comment,omitempty"`
	InternalNote     string            `json:"internal_note,omitempty"`
	WaiveLatePenalty bool              `json:"waive_late_penalty"`
	SelfReview       bool              `json:"self_review"`
	CreatedAt        time.Time         `json:"created_at"`
}

// AppendReviewTx requires the Submission and Evaluation locks (in that order).
// The Evaluation is the sequence allocator; the original Grade Report is never written here.
func (s *EvaluationStore) AppendReviewTx(ctx context.Context, tx pgx.Tx, r ReviewRecord, eval Evaluation) error {
	var detail any
	if r.ScoreItemScores != nil {
		detail = r.ScoreItemScores
	}
	_, err := tx.Exec(ctx, `INSERT INTO review_records
		(id, evaluation_id, review_seq, kind, reviewer_id, normalized_score, score_item_scores, comment,
		 internal_note, waive_late_penalty, self_review, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, r.ID, r.EvaluationID, r.ReviewSeq, r.Kind,
		r.ReviewerID, r.NormalizedScore, detail, r.Comment, r.InternalNote, r.WaiveLatePenalty, r.SelfReview, r.CreatedAt)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE evaluations SET status=$2, verdict=$3, effective_normalized_score=$4,
		latest_review_id=$5, next_review_seq=$6, summary=$7, finished_at=$8, updated_at=$9 WHERE id=$1`,
		eval.ID, eval.Status, eval.Verdict, eval.EffectiveNormalizedScore, r.ID, r.ReviewSeq, eval.Summary, eval.FinishedAt, r.CreatedAt)
	return err
}

func (s *EvaluationStore) ListReviews(ctx context.Context, evaluationID uuid.UUID) ([]ReviewRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, r.evaluation_id, e.group_member_id, r.review_seq, r.kind, r.reviewer_id, r.normalized_score,
		r.score_item_scores, r.comment, r.internal_note, r.waive_late_penalty, r.self_review, r.created_at
		FROM review_records r
		JOIN evaluations e ON e.id = r.evaluation_id
		WHERE r.evaluation_id=$1
		ORDER BY r.review_seq`, evaluationID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ReviewRecord])
}

// ListReviewsByParent returns all Review Records attached to child Evaluations of parentEvaluationID,
// optionally filtered by a specific group_member_id.
func (s *EvaluationStore) ListReviewsByParent(ctx context.Context, parentEvaluationID uuid.UUID, memberID string) ([]ReviewRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id, r.evaluation_id, e.group_member_id, r.review_seq, r.kind, r.reviewer_id, r.normalized_score,
		r.score_item_scores, r.comment, r.internal_note, r.waive_late_penalty, r.self_review, r.created_at
		FROM review_records r
		JOIN evaluations e ON e.id = r.evaluation_id
		WHERE e.parent_evaluation_id=$1
		  AND ($2::text = '' OR e.group_member_id = $2)
		ORDER BY r.created_at ASC, r.review_seq ASC`, parentEvaluationID, memberID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ReviewRecord])
}

// ReviewReportDetail reads only report-safe data. Bound the lookup by the exact review observed
// in the Evaluation snapshot, so a concurrent newer review cannot mix two different scores.
func (s *EvaluationStore) ReviewReportDetail(ctx context.Context, evaluationID, latestID uuid.UUID) ([]ReviewScoreItem, bool, string, error) {
	var comment string
	var items []ReviewScoreItem
	var scalarOverride bool
	err := s.pool.QueryRow(ctx, `SELECT
		COALESCE(latest.score_item_scores, (SELECT prev.score_item_scores FROM review_records prev
			WHERE prev.evaluation_id=$1 AND prev.review_seq < latest.review_seq AND prev.score_item_scores IS NOT NULL
			ORDER BY prev.review_seq DESC LIMIT 1)),
		latest.kind='score_override' AND latest.score_item_scores IS NULL, latest.comment
		FROM review_records latest WHERE latest.evaluation_id=$1 AND latest.id=$2`, evaluationID, latestID).Scan(&items, &scalarOverride, &comment)
	return items, scalarOverride, comment, err
}

// ProjectReviewTx keeps has_review_record true for any Evaluation on the locked Submission.
// Only the active Evaluation can change effective score and waiver projections.
func (s *SubmissionStore) ProjectReviewTx(ctx context.Context, tx pgx.Tx, sub Submission, eval Evaluation) (active bool, err error) {
	if sub.ActiveEvaluationID == nil || *sub.ActiveEvaluationID != eval.ID {
		if !sub.HasReviewRecord {
			_, err = tx.Exec(ctx, `UPDATE submissions SET has_review_record=true WHERE id=$1`, sub.ID)
		}
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE submissions SET has_review_record=true, effective_status=$2, effective_verdict=$3,
		effective_normalized_score=$4, late_waived=EXISTS(SELECT 1 FROM review_records WHERE evaluation_id=$5 AND waive_late_penalty)
		WHERE id=$1`, sub.ID, eval.Status, eval.Verdict, eval.EffectiveNormalizedScore, eval.ID)
	return true, err
}

// ProjectGroupMemberReviewTx marks has_review_record=true on the locked Submission and updates
// late_waived when parentEvalID is the Submission's active Evaluation.
func (s *SubmissionStore) ProjectGroupMemberReviewTx(ctx context.Context, tx pgx.Tx, sub Submission, parentEvalID uuid.UUID) (lateWaived bool, err error) {
	if sub.ActiveEvaluationID == nil || *sub.ActiveEvaluationID != parentEvalID {
		if !sub.HasReviewRecord {
			_, err = tx.Exec(ctx, `UPDATE submissions SET has_review_record=true WHERE id=$1`, sub.ID)
		}
		return sub.LateWaived, err
	}
	err = tx.QueryRow(ctx, `UPDATE submissions SET has_review_record=true,
		late_waived=EXISTS(
			SELECT 1 FROM review_records rr
			JOIN evaluations e ON e.id = rr.evaluation_id
			WHERE e.parent_evaluation_id=$2 AND rr.waive_late_penalty
			  AND NOT EXISTS (SELECT 1 FROM evaluations newer
			      WHERE newer.parent_evaluation_id=$2 AND newer.group_member_id=e.group_member_id
			        AND newer.eval_seq>e.eval_seq)
		)
		WHERE id=$1
		RETURNING late_waived`, sub.ID, parentEvalID).Scan(&lateWaived)
	return lateWaived, err
}
