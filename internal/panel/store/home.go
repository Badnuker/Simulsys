package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type PendingAssessment struct {
	ID              uuid.UUID `json:"id"`
	Title           string    `json:"title"`
	Deadline        time.Time `json:"deadline"`
	Started         bool      `json:"started"`
	DurationSeconds *int      `json:"duration_seconds"`
}

func (s *AssessmentStore) Pending(ctx context.Context, user uuid.UUID, now time.Time) ([]PendingAssessment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.title, COALESCE(t.effective_deadline, a.ends_at) AS deadline,
		       t.id IS NOT NULL, a.duration_seconds
		FROM assessments a
		LEFT JOIN assessment_attempts t ON t.assessment_id=a.id AND t.user_id=$1
		LEFT JOIN assessment_members m ON m.assessment_id=a.id AND m.user_id=$1 AND m.role=$3
		WHERE (m.user_id IS NOT NULL OR (a.access_mode='public' AND t.id IS NOT NULL))
		  AND a.closed_at IS NULL AND a.starts_at <= $2 AND a.ends_at > $2
		  AND t.submitted_at IS NULL AND (t.id IS NULL OR t.effective_deadline > $2)
		  AND EXISTS (
		    SELECT 1 FROM assessment_items i WHERE i.assessment_id=a.id AND NOT EXISTS (
		      SELECT 1 FROM submissions s WHERE s.assessment_id=a.id AND s.user_id=$1
		        AND s.assessment_item_id=i.id AND s.assessment_attempt_id=t.id
		    )
		  )
		ORDER BY (t.id IS NOT NULL AND a.duration_seconds IS NOT NULL) DESC, deadline, a.id`,
		user, now, AssessmentRoleParticipant)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PendingAssessment])
}

type TeachingAssessment struct {
	ID      uuid.UUID `json:"id"`
	Title   string    `json:"title"`
	Manage  bool      `json:"manage"`
	Pending int       `json:"pending"`
}

// Collapse grants before joining submissions: two roles or multiple group members still mean one paper.
func (s *AssessmentStore) Teaching(ctx context.Context, user uuid.UUID) ([]TeachingAssessment, error) {
	rows, err := s.pool.Query(ctx, `
		WITH mine AS (
			SELECT assessment_id, bool_or(role=$2) AS manage
			FROM assessment_members WHERE user_id=$1 AND role IN ($2,$3)
			GROUP BY assessment_id
		)
		SELECT a.id, a.title, m.manage, count(s.id) AS pending
		FROM mine m JOIN assessments a ON a.id=m.assessment_id
		LEFT JOIN submissions s ON s.assessment_id=a.id AND s.user_id<>$1 AND s.effective_status='AwaitingReview'
		GROUP BY a.id, m.manage ORDER BY pending DESC, a.ends_at DESC, a.id`,
		user, AssessmentRoleManager, AssessmentRoleGrader)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TeachingAssessment])
}

type ManagedAssessment struct {
	ID       uuid.UUID `json:"id"`
	Title    string    `json:"title"`
	RecentAt time.Time `json:"recent_at"`
}

func (s *AssessmentStore) RecentManagement(ctx context.Context, user uuid.UUID) ([]ManagedAssessment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.title, GREATEST(a.updated_at, m.created_at) AS recent_at
		FROM assessment_members m JOIN assessments a ON a.id=m.assessment_id
		WHERE m.user_id=$1 AND m.role=$2
		ORDER BY recent_at DESC, a.id DESC LIMIT 4`, user, AssessmentRoleManager)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ManagedAssessment])
}

type MaintainedProblem struct {
	ID        uuid.UUID `json:"id"`
	Slug      *string   `json:"slug"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *ProblemStore) RecentMaintenance(ctx context.Context, user uuid.UUID) ([]MaintainedProblem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.slug, p.title, p.updated_at
		FROM problem_maintainers m JOIN problems p ON p.id=m.problem_id
		WHERE m.user_id=$1 AND p.visibility_scope='library'
		ORDER BY p.updated_at DESC, p.id DESC LIMIT 4`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MaintainedProblem])
}

type RecentPractice struct {
	ID    uuid.UUID `json:"id"`
	Slug  string    `json:"slug"`
	Title string    `json:"title"`
}

func (s *SubmissionStore) RecentPractice(ctx context.Context, user uuid.UUID) ([]RecentPractice, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.slug, r.title
		FROM submissions s JOIN problems p ON p.id=s.problem_id
		JOIN problem_revisions r ON r.id=p.latest_revision_id
		WHERE s.user_id=$1 AND s.assessment_id IS NULL AND p.visibility_scope='library'
		  AND p.visibility='public' AND r.archived_at IS NULL
		GROUP BY p.id, r.title ORDER BY max(s.submission_order) DESC LIMIT 4`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[RecentPractice])
}

type Feedback struct {
	ID                       uuid.UUID      `json:"id"`
	ProblemID                uuid.UUID      `json:"problem_id"`
	Title                    string         `json:"title"`
	CreatedAt                time.Time      `json:"created_at"`
	EffectiveVerdict         string         `json:"effective_verdict"`
	EffectiveNormalizedScore *float64       `json:"effective_normalized_score"`
	EffectivePoints          *float64       `json:"effective_points,omitempty"`
	MaxPoints                *float64       `json:"max_points,omitempty"`
	HasReviewRecord          bool           `json:"has_review_record"`
	RejudgeInProgress        bool           `json:"rejudge_in_progress"`
	ScoredPortion            *ScoredPortion `json:"scored_portion,omitempty"`
}

type FeedbackCandidate struct {
	Feedback
	Order     int64
	Activity  Assessment
	Overrides json.RawMessage
}

// Fetch policy and effective results together; never load answers or draft titles.
func (s *SubmissionStore) FeedbackCandidates(ctx context.Context, user uuid.UUID, before int64, limit int) ([]FeedbackCandidate, error) {
	rows, err := s.pool.Query(ctx, `
		WITH recent AS (
			SELECT id, problem_id, problem_revision_id, assessment_id, assessment_item_id, created_at,
			       effective_verdict, effective_normalized_score, effective_points, has_review_record,
			       submission_order`+submissionResultColumns+`
			FROM submissions WHERE user_id=$1 AND effective_status='Completed' AND effective_verdict IS NOT NULL
			  AND ($2::bigint=0 OR submission_order < $2)
			  AND (assessment_id IS NULL OR EXISTS (
			    SELECT 1 FROM assessments a JOIN assessment_items i ON i.assessment_id=a.id
			    WHERE a.id=submissions.assessment_id AND i.id=submissions.assessment_item_id
			      AND (a.access_mode='public' OR EXISTS (
			        SELECT 1 FROM assessment_members m WHERE m.assessment_id=a.id AND m.user_id=$1
			      ))
			  ))
			ORDER BY submission_order DESC LIMIT $3
		)
		SELECT s.id, s.problem_id, COALESCE(a.title, r.title, ''), s.created_at,
		       s.effective_verdict, s.effective_normalized_score, s.effective_points, i.max_points,
		       s.has_review_record, s.rejudging, s.portion, s.submission_order,
		       a.ends_at, a.closed_at, a.visibility_during, a.visibility_after, i.policy_overrides_json
		FROM recent s
		LEFT JOIN problem_revisions r ON s.assessment_id IS NULL AND r.id=s.problem_revision_id
		  AND r.visibility='public' AND r.archived_at IS NULL
		LEFT JOIN assessments a ON a.id=s.assessment_id
		LEFT JOIN assessment_items i ON i.id=s.assessment_item_id AND i.assessment_id=a.id
		ORDER BY s.submission_order DESC`, user, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (FeedbackCandidate, error) {
		var c FeedbackCandidate
		var end *time.Time
		var during, after *string
		err := row.Scan(&c.ID, &c.ProblemID, &c.Title, &c.CreatedAt, &c.EffectiveVerdict,
			&c.EffectiveNormalizedScore, &c.EffectivePoints, &c.MaxPoints, &c.HasReviewRecord,
			&c.RejudgeInProgress, &c.ScoredPortion, &c.Order, &end, &c.Activity.ClosedAt,
			&during, &after, &c.Overrides)
		if err == nil && end != nil {
			c.Activity.EndsAt, c.Activity.DuringAssessment, c.Activity.AfterAssessment = *end, *during, *after
		}
		return c, err
	})
}
