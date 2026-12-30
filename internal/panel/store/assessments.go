package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	AssessmentRoleManager     = "manager"
	AssessmentRoleGrader      = "grader"
	AssessmentRoleParticipant = "participant"
)

type AssessmentPolicy struct {
	LatePolicy         string          `json:"late_policy"`
	LateDeadline       *time.Time      `json:"late_deadline"`
	LatePenaltyConfig  json.RawMessage `json:"late_penalty_config"`
	MaxSubmissions     *int            `json:"max_submissions"`
	CooldownSeconds    int             `json:"cooldown_seconds"`
	ScoringAggregation string          `json:"scoring_aggregation"`
	DuringAssessment   string          `json:"during_assessment"`
	AfterAssessment    string          `json:"after_assessment"`
	ShuffleItems       bool            `json:"shuffle_items"`
	ShuffleOptions     bool            `json:"shuffle_options"`
}

type Assessment struct {
	ID              uuid.UUID  `json:"id"`
	Title           string     `json:"title"`
	DescriptionMD   string     `json:"description_md"`
	AccessMode      string     `json:"access_mode"`
	InviteCodeHash  []byte     `json:"-"`
	StartsAt        time.Time  `json:"starts_at"`
	EndsAt          time.Time  `json:"ends_at"`
	ClosedAt        *time.Time `json:"closed_at"`
	DurationSeconds *int       `json:"duration_seconds"`
	AssessmentPolicy
	CreatedBy uuid.UUID `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

type AssessmentItem struct {
	ID               uuid.UUID       `json:"id"`
	AssessmentID     uuid.UUID       `json:"assessment_id"`
	ProblemID        uuid.UUID       `json:"problem_id"`
	PinnedRevisionID uuid.UUID       `json:"problem_revision_id"`
	Ordinal          int             `json:"ordinal"`
	MaxPoints        float64         `json:"max_points"`
	PolicyOverrides  json.RawMessage `json:"policy_overrides"`
	CreatedAt        time.Time       `json:"created_at"`
	MemberCount      int             `json:"member_count,omitempty"`
}

type AssessmentMember struct {
	UserID uuid.UUID `json:"user_id"`
	Role   string    `json:"role"`
}

type AssessmentAttempt struct {
	ID                uuid.UUID `json:"id"`
	AssessmentID      uuid.UUID `json:"assessment_id"`
	UserID            uuid.UUID `json:"user_id"`
	StartedAt         time.Time `json:"started_at"`
	EffectiveDeadline time.Time `json:"effective_deadline"`
}

type AssessmentStore struct{ pool *pgxpool.Pool }

func NewAssessmentStore(pool *pgxpool.Pool) *AssessmentStore { return &AssessmentStore{pool: pool} }

const assessmentColumns = `id,title,description_md,access_mode,invite_code_hash,starts_at,ends_at,closed_at,duration_seconds,
 late_policy,late_deadline,late_penalty_config_json,max_submissions,cooldown_seconds,scoring_aggregation,visibility_during,visibility_after,shuffle_items,shuffle_options,created_by,created_at`

func scanAssessment(row pgx.Row) (a Assessment, err error) {
	err = row.Scan(&a.ID, &a.Title, &a.DescriptionMD, &a.AccessMode, &a.InviteCodeHash, &a.StartsAt, &a.EndsAt, &a.ClosedAt, &a.DurationSeconds,
		&a.LatePolicy, &a.LateDeadline, &a.LatePenaltyConfig, &a.MaxSubmissions, &a.CooldownSeconds, &a.ScoringAggregation, &a.DuringAssessment, &a.AfterAssessment, &a.ShuffleItems, &a.ShuffleOptions, &a.CreatedBy, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *AssessmentStore) CreateTx(ctx context.Context, tx pgx.Tx, a Assessment) error {
	_, err := tx.Exec(ctx, `INSERT INTO assessments (`+assessmentColumns+`,updated_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$21)`,
		a.ID, a.Title, a.DescriptionMD, a.AccessMode, a.InviteCodeHash, a.StartsAt, a.EndsAt, a.ClosedAt, a.DurationSeconds,
		a.LatePolicy, a.LateDeadline, a.LatePenaltyConfig, a.MaxSubmissions, a.CooldownSeconds, a.ScoringAggregation, a.DuringAssessment, a.AfterAssessment, a.ShuffleItems, a.ShuffleOptions, a.CreatedBy, a.CreatedAt)
	return err
}

func (s *AssessmentStore) UpdateShuffleTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, shuffleItems, shuffleOptions bool, now time.Time) (Assessment, error) {
	return scanAssessment(tx.QueryRow(ctx, `UPDATE assessments SET shuffle_items=$2,shuffle_options=$3,updated_at=$4 WHERE id=$1 RETURNING `+assessmentColumns, id, shuffleItems, shuffleOptions, now))
}

func (s *AssessmentStore) Get(ctx context.Context, id uuid.UUID) (Assessment, error) {
	return scanAssessment(s.pool.QueryRow(ctx, `SELECT `+assessmentColumns+` FROM assessments WHERE id=$1`, id))
}

func (s *AssessmentStore) ListVisible(ctx context.Context, userID uuid.UUID, isAdmin bool, roles []string, after *uuid.UUID, limit int) ([]Assessment, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+assessmentColumns+` FROM assessments
 WHERE ($1::bool OR ($5::text[] IS NULL AND access_mode='public') OR EXISTS (
   SELECT 1 FROM assessment_members m WHERE m.assessment_id=assessments.id AND m.user_id=$2
     AND ($5 IS NULL OR m.role = ANY($5))))
   AND ($3::uuid IS NULL OR id < $3)
 ORDER BY id DESC
 LIMIT $4`, isAdmin, userID, after, limit, roles)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Assessment
	for rows.Next() {
		a, err := scanAssessment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AssessmentCollaboration describes explicit grants, not global administrator access.
type AssessmentCollaboration struct {
	Manage bool `json:"manage"`
	Review bool `json:"review"`
}

func (s *AssessmentStore) Collaboration(ctx context.Context, userID uuid.UUID) (AssessmentCollaboration, error) {
	var access AssessmentCollaboration
	err := s.pool.QueryRow(ctx, `SELECT
 EXISTS (SELECT 1 FROM assessment_members WHERE user_id=$1 AND role=$2),
 EXISTS (SELECT 1 FROM assessment_members WHERE user_id=$1 AND role IN ($2,$3))`,
		userID, AssessmentRoleManager, AssessmentRoleGrader).Scan(&access.Manage, &access.Review)
	return access, err
}

func (s *AssessmentStore) UserRolesForAssessments(ctx context.Context, userID uuid.UUID, assessmentIDs []uuid.UUID) (map[uuid.UUID][]string, error) {
	result := make(map[uuid.UUID][]string, len(assessmentIDs))
	if len(assessmentIDs) == 0 {
		return result, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT assessment_id, role FROM assessment_members WHERE user_id=$1 AND assessment_id = ANY($2::uuid[]) ORDER BY assessment_id, role`, userID, assessmentIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var aid uuid.UUID
		var role string
		if err := rows.Scan(&aid, &role); err != nil {
			return nil, err
		}
		result[aid] = append(result[aid], role)
	}
	return result, rows.Err()
}

func (s *AssessmentStore) GetAttempt(ctx context.Context, id, user uuid.UUID) (a AssessmentAttempt, err error) {
	err = s.pool.QueryRow(ctx, `SELECT id,assessment_id,user_id,started_at,effective_deadline FROM assessment_attempts WHERE assessment_id=$1 AND user_id=$2`, id, user).
		Scan(&a.ID, &a.AssessmentID, &a.UserID, &a.StartedAt, &a.EffectiveDeadline)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *AssessmentStore) LockTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Assessment, error) {
	return scanAssessment(tx.QueryRow(ctx, `SELECT `+assessmentColumns+` FROM assessments WHERE id=$1 FOR NO KEY UPDATE`, id))
}

// ShareTx holds the admission and window stable while an individual attempt submits.
func (s *AssessmentStore) ShareTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Assessment, error) {
	return scanAssessment(tx.QueryRow(ctx, `SELECT `+assessmentColumns+` FROM assessments WHERE id=$1 FOR SHARE`, id))
}

func (s *AssessmentStore) CloseTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE assessments SET closed_at=$2,updated_at=$2 WHERE id=$1 AND closed_at IS NULL`, id, now)
	return err
}

func (s *AssessmentStore) Roles(ctx context.Context, tx pgx.Tx, id, user uuid.UUID) (manager, grader, participant bool, err error) {
	q := `SELECT COALESCE(bool_or(role='manager'),false), COALESCE(bool_or(role='grader'),false), COALESCE(bool_or(role='participant'),false) FROM assessment_members WHERE assessment_id=$1 AND user_id=$2`
	row := pgx.Row(nil)
	if tx != nil {
		row = tx.QueryRow(ctx, q, id, user)
	} else {
		row = s.pool.QueryRow(ctx, q, id, user)
	}
	err = row.Scan(&manager, &grader, &participant)
	return
}

func (s *AssessmentStore) Members(ctx context.Context, id uuid.UUID) ([]AssessmentMember, error) {
	rows, err := s.pool.Query(ctx, `SELECT user_id,role FROM assessment_members WHERE assessment_id=$1 ORDER BY user_id,role`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AssessmentMember])
}

func (s *AssessmentStore) GrantTx(ctx context.Context, tx pgx.Tx, id, user, actor uuid.UUID, role string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO assessment_members (assessment_id,user_id,role,granted_by,created_at) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, id, user, role, actor, now)
	return tag.RowsAffected() > 0, err
}

func (s *AssessmentStore) RevokeTx(ctx context.Context, tx pgx.Tx, id, user uuid.UUID, role string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM assessment_members WHERE assessment_id=$1 AND user_id=$2 AND role=$3`, id, user, role)
	return tag.RowsAffected() > 0, err
}

func (s *AssessmentStore) ManagerCountTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM assessment_members WHERE assessment_id=$1 AND role='manager'`, id).Scan(&count)
	return count, err
}

type ReviewWorkload struct {
	Count     int     `json:"count"`
	Points    float64 `json:"points"`
	Reviewers int     `json:"reviewers"`
}

// ReviewWorkload uses the pinned revision, counting each manually graded member
// separately and scaling its weight to the Assessment Item's actual points.
func (s *AssessmentStore) ReviewWorkload(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ReviewWorkload, error) {
	const query = `WITH parts AS (
		SELECT i.max_points, COALESCE(m.points / sum(m.points) OVER (PARTITION BY i.id), 1) AS weight,
		       r.problem_config_json #>> '{manual_grading,mode}' AS grading_mode
		FROM assessment_items i
		LEFT JOIN problem_group_revision_members m ON m.group_revision_id = i.pinned_revision_id
		JOIN problem_revisions r ON r.id = COALESCE(m.child_problem_revision_id, i.pinned_revision_id)
		WHERE i.assessment_id = $1
	)
	SELECT count(*), COALESCE(sum(max_points * weight), 0),
	       (SELECT count(DISTINCT m.user_id) FROM assessment_members m JOIN users u ON u.id = m.user_id
	        WHERE m.assessment_id = $1 AND m.role IN ('manager','grader') AND u.is_active)
	FROM parts WHERE grading_mode IN ('holistic','analytic')`
	var w ReviewWorkload
	var row pgx.Row
	if tx != nil {
		row = tx.QueryRow(ctx, query, id)
	} else {
		row = s.pool.QueryRow(ctx, query, id)
	}
	err := row.Scan(&w.Count, &w.Points, &w.Reviewers)
	return w, err
}

const assessmentItemColumns = `id,assessment_id,problem_id,pinned_revision_id,ordinal,max_points,policy_overrides_json,created_at`

func (s *AssessmentStore) CreateItemTx(ctx context.Context, tx pgx.Tx, item *AssessmentItem) error {
	return tx.QueryRow(ctx, `INSERT INTO assessment_items (`+assessmentItemColumns+`)
 VALUES ($1,$2,$3,$4,COALESCE($5,(SELECT COALESCE(max(ordinal),0)+1 FROM assessment_items WHERE assessment_id=$2)),$6,$7,$8) RETURNING ordinal`,
		item.ID, item.AssessmentID, item.ProblemID, item.PinnedRevisionID, positiveOrdinal(item.Ordinal), item.MaxPoints, item.PolicyOverrides, item.CreatedAt).Scan(&item.Ordinal)
}

func positiveOrdinal(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

func (s *AssessmentStore) GetItem(ctx context.Context, tx pgx.Tx, id, item uuid.UUID) (a AssessmentItem, err error) {
	q := `SELECT ` + assessmentItemColumns + ` FROM assessment_items WHERE assessment_id=$1 AND id=$2`
	row := pgx.Row(nil)
	if tx != nil {
		row = tx.QueryRow(ctx, q, id, item)
	} else {
		row = s.pool.QueryRow(ctx, q, id, item)
	}
	err = row.Scan(&a.ID, &a.AssessmentID, &a.ProblemID, &a.PinnedRevisionID, &a.Ordinal, &a.MaxPoints, &a.PolicyOverrides, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *AssessmentStore) Items(ctx context.Context, id uuid.UUID) ([]AssessmentItem, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+assessmentItemColumns+`,
		(SELECT count(*) FROM problem_group_revision_members m WHERE m.group_revision_id=i.pinned_revision_id)
		FROM assessment_items i WHERE assessment_id=$1 ORDER BY ordinal`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AssessmentItem])
}

func (s *AssessmentStore) UpdateItemPolicyOverridesTx(ctx context.Context, tx pgx.Tx, assessmentID, itemID uuid.UUID, overrides json.RawMessage) (a AssessmentItem, err error) {
	err = tx.QueryRow(ctx, `UPDATE assessment_items SET policy_overrides_json=$3 WHERE assessment_id=$1 AND id=$2 RETURNING `+assessmentItemColumns, assessmentID, itemID, overrides).
		Scan(&a.ID, &a.AssessmentID, &a.ProblemID, &a.PinnedRevisionID, &a.Ordinal, &a.MaxPoints, &a.PolicyOverrides, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (s *AssessmentStore) StartAttemptTx(ctx context.Context, tx pgx.Tx, a AssessmentAttempt) (AssessmentAttempt, error) {
	_, err := tx.Exec(ctx, `INSERT INTO assessment_attempts (id,assessment_id,user_id,started_at,effective_deadline) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (assessment_id,user_id) DO NOTHING`, a.ID, a.AssessmentID, a.UserID, a.StartedAt, a.EffectiveDeadline)
	if err != nil {
		return AssessmentAttempt{}, err
	}
	return s.AttemptTx(ctx, tx, a.AssessmentID, a.UserID)
}

func (s *AssessmentStore) AttemptTx(ctx context.Context, tx pgx.Tx, id, user uuid.UUID) (a AssessmentAttempt, err error) {
	err = tx.QueryRow(ctx, `SELECT id,assessment_id,user_id,started_at,effective_deadline FROM assessment_attempts WHERE assessment_id=$1 AND user_id=$2 FOR NO KEY UPDATE`, id, user).
		Scan(&a.ID, &a.AssessmentID, &a.UserID, &a.StartedAt, &a.EffectiveDeadline)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// AssessmentAnswerPart is internal input to answer completeness, never a public revision or report.
type AssessmentAnswerPart struct {
	ItemID     uuid.UUID
	Widget     string
	Layout     string
	CodeField  string
	AnswerText bool
	Config     []byte
	Content    []byte
	Attached   bool
}

// LatestAnswerParts selects one submission per item before expanding groups. The
// pinned manifest describes the submitted payload, independent of grading and rejudges.
func (s *AssessmentStore) LatestAnswerParts(ctx context.Context, attempt AssessmentAttempt) ([]AssessmentAnswerPart, error) {
	rows, err := s.pool.Query(ctx, `WITH latest AS (
		SELECT DISTINCT ON (s.assessment_item_id) s.assessment_item_id, s.problem_revision_id, s.answer_payload_json AS payload
		FROM submissions s JOIN assessment_items i ON i.id = s.assessment_item_id AND i.assessment_id = s.assessment_id
			AND i.pinned_revision_id = s.problem_revision_id
		WHERE s.assessment_id = $1 AND s.user_id = $2 AND s.assessment_attempt_id = $3
		ORDER BY s.assessment_item_id, s.submission_order DESC
	)
	SELECT l.assessment_item_id, COALESCE(p.manifest_json #>> '{ui_schema,answer_input,widget}', ''),
	       COALESCE(p.manifest_json #>> '{ui_schema,answer_input,layout}', ''),
	       COALESCE(NULLIF(p.manifest_json #>> '{ui_schema,answer_input,code_field}', ''), 'source_code'),
	       p.manifest_json @> '{"answer_payload_schema":{"x-answer-text":true}}', r.problem_config_json,
	       CASE WHEN m.member_id IS NULL THEN l.payload->'content' ELSE l.payload->'content'->m.member_id END,
	       EXISTS (SELECT 1 FROM jsonb_array_elements(NULLIF(l.payload->'attachments','null'::jsonb)) f
	               WHERE f->>'member_id' IS NOT DISTINCT FROM m.member_id)
	FROM latest l LEFT JOIN problem_group_revision_members m ON m.group_revision_id = l.problem_revision_id
	JOIN problem_revisions r ON r.id = COALESCE(m.child_problem_revision_id, l.problem_revision_id)
	JOIN plugins p ON p.plugin_id = r.plugin_id AND p.version = r.plugin_version`, attempt.AssessmentID, attempt.UserID, attempt.ID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AssessmentAnswerPart])
}

func (s *AssessmentStore) SubmissionUsageTx(ctx context.Context, tx pgx.Tx, attempt AssessmentAttempt, item uuid.UUID) (count int, last *time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*),max(s.created_at) FROM submissions s JOIN evaluations e ON e.id=s.active_evaluation_id
 WHERE s.assessment_id=$1 AND s.user_id=$2 AND s.assessment_item_id=$3 AND e.verdict IS DISTINCT FROM 'SystemError'`, attempt.AssessmentID, attempt.UserID, item).Scan(&count, &last)
	return
}
