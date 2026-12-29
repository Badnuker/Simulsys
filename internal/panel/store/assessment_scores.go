package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AssessmentItemScore struct {
	AssessmentID     uuid.UUID  `json:"assessment_id"`
	UserID           uuid.UUID  `json:"user_id"`
	AssessmentItemID uuid.UUID  `json:"assessment_item_id"`
	SubmissionID     *uuid.UUID `json:"best_or_latest_submission_id"`
	NormalizedScore  *float64   `json:"effective_normalized_score"`
	Points           *float64   `json:"effective_points"`
	Verdict          *string    `json:"effective_verdict"`
	SubmissionCount  int        `json:"submission_count"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

const scoreColumns = `assessment_id,user_id,assessment_item_id,best_or_latest_submission_id,effective_normalized_score,effective_points,effective_verdict,submission_count,updated_at`

func (s *AssessmentStore) Scores(ctx context.Context, id uuid.UUID) ([]AssessmentItemScore, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+scoreColumns+` FROM assessment_item_scores WHERE assessment_id=$1 ORDER BY user_id,assessment_item_id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AssessmentItemScore])
}

// ProjectScoresTx rebuilds scores from active Evaluations and immutable Review Records,
// not from the cached Submission or Evaluation score and waiver projections.
// A transaction advisory lock serializes writes after any attachment and submission locks.
func (s *AssessmentStore) ProjectScoresTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, user, item *uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::uuid::text, 8708))`, id); err != nil {
		return err
	}
	if user == nil {
		if _, err := tx.Exec(ctx, `DELETE FROM assessment_item_scores WHERE assessment_id=$1`, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `WITH source AS (
 SELECT s.assessment_id,s.user_id,s.assessment_item_id,s.id,s.submission_order,
 CASE WHEN latest.normalized_score IS NOT NULL AND EXISTS(
        SELECT 1 FROM review_records WHERE evaluation_id=e.id AND review_seq=1 AND kind='initial_review')
      THEN 'Graded' ELSE e.verdict END AS verdict,
 CASE WHEN e.status='Completed'
      THEN COALESCE(latest.normalized_score,e.effective_normalized_score,e.auto_normalized_score)
      END AS normalized_score,
 CASE WHEN EXISTS(
        SELECT 1 FROM review_records rr
        WHERE (rr.evaluation_id=e.id OR rr.evaluation_id IN (
          SELECT DISTINCT ON (c.group_member_id) c.id FROM evaluations c
          WHERE c.parent_evaluation_id=e.id ORDER BY c.group_member_id,c.eval_seq DESC))
          AND rr.waive_late_penalty
      )
      THEN 0 ELSE s.late_penalty_ratio END AS penalty,
 i.max_points,COALESCE(i.policy_overrides_json->>'scoring_aggregation',a.scoring_aggregation) AS aggregation,
 COALESCE(latest.created_at,e.finished_at,s.created_at) AS event_time
 FROM submissions s JOIN evaluations e ON e.id=s.active_evaluation_id
 JOIN assessment_items i ON i.id=s.assessment_item_id JOIN assessments a ON a.id=s.assessment_id
 LEFT JOIN LATERAL (
   SELECT normalized_score,created_at FROM review_records WHERE evaluation_id=e.id ORDER BY review_seq DESC LIMIT 1
 ) latest ON true
 WHERE s.assessment_id=$1 AND ($2::uuid IS NULL OR s.user_id=$2 AND s.assessment_item_id=$3)
 ), ranked AS (
 SELECT *, CASE WHEN normalized_score IS NOT NULL THEN greatest(0,normalized_score-penalty)*max_points END AS points,
 count(*) FILTER(WHERE verdict IS DISTINCT FROM 'SystemError') OVER w AS submission_count,
 max(event_time) OVER w AS updated_at
 FROM source WINDOW w AS (PARTITION BY user_id,assessment_item_id)
 ), selected AS (
 SELECT DISTINCT ON (user_id,assessment_item_id) * FROM ranked
 ORDER BY user_id,assessment_item_id,(verdict IS DISTINCT FROM 'SystemError') DESC,
 CASE WHEN aggregation='best_score' THEN points END DESC NULLS LAST,submission_order DESC
 )
 INSERT INTO assessment_item_scores (`+scoreColumns+`)
 SELECT assessment_id,user_id,assessment_item_id,CASE WHEN submission_count>0 THEN id END,
 normalized_score,points,CASE WHEN submission_count>0 THEN verdict END,submission_count,updated_at FROM selected
 ON CONFLICT (assessment_id,user_id,assessment_item_id) DO UPDATE SET
 (best_or_latest_submission_id,effective_normalized_score,effective_points,effective_verdict,submission_count,updated_at)=
 (excluded.best_or_latest_submission_id,excluded.effective_normalized_score,excluded.effective_points,excluded.effective_verdict,excluded.submission_count,excluded.updated_at)`, id, user, item)
	return err
}

func (s *AssessmentStore) ProjectSubmissionPointsTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE submissions s SET effective_points=CASE WHEN s.effective_normalized_score IS NOT NULL
 THEN greatest(0,s.effective_normalized_score-CASE WHEN s.late_waived THEN 0 ELSE s.late_penalty_ratio END)*i.max_points END
 FROM assessment_items i WHERE s.id=$1 AND i.id=s.assessment_item_id`, id)
	return err
}
