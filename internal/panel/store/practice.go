package store

import (
	"context"

	"github.com/google/uuid"
)

type PracticeFilter struct {
	Query, Type, Status string
	Limit, Offset       int
}

type PracticePage struct {
	Total    int               `json:"total"`
	Types    map[string]string `json:"types"`
	Problems []PracticeProblem `json:"problems"`
}

type PracticeGroupSummary struct {
	MemberCount     int `json:"member_count"`
	PluginBreakdown []struct {
		PluginID    string `json:"plugin_id"`
		DisplayName string `json:"display_name"`
		Count       int    `json:"count"`
	} `json:"plugin_breakdown"`
}

type PracticeProblem struct {
	ID               uuid.UUID             `json:"id"`
	Slug             string                `json:"slug"`
	Title            string                `json:"title"`
	ProblemKind      string                `json:"problem_kind"`
	PluginID         string                `json:"plugin_id"`
	LatestRevisionID uuid.UUID             `json:"latest_revision_id"`
	Status           string                `json:"status"`
	Attempts         int                   `json:"attempts"`
	Latest           *float64              `json:"latest,omitempty"`
	Best             *float64              `json:"best,omitempty"`
	Maximum          *float64              `json:"maximum,omitempty"`
	BestMaximum      *float64              `json:"best_maximum,omitempty"`
	SelfCheckPoints  float64               `json:"self_check_points,omitempty"`
	GroupSummary     *PracticeGroupSummary `json:"group_summary,omitempty"`
}

// PracticeCatalog reads only the submission projection: rejudges replace an
// existing contribution when effective and never change submission order.
func (s *ProblemStore) PracticeCatalog(ctx context.Context, userID uuid.UUID, filter PracticeFilter) (PracticePage, error) {
	var page PracticePage
	err := s.pool.QueryRow(ctx, `
		WITH published AS (
			SELECT p.id, p.slug, r.title, r.problem_kind, r.plugin_id, r.plugin_version,
			       CASE WHEN r.problem_kind = 'group' THEN 'group' ELSE r.plugin_id END AS type,
			       r.id AS revision_id, p.created_at
			FROM problems p
			JOIN problem_revisions r ON r.id = p.latest_revision_id AND r.archived_at IS NULL
			WHERE p.visibility_scope = 'library' AND p.visibility = 'public'
		), candidates AS (
			SELECT * FROM published
			WHERE ($2 = '' OR strpos(lower(title), lower($2)) > 0 OR strpos(lower(slug), lower($2)) > 0)
			  AND ($3 = '' OR type = $3)
		), attempts AS (
			SELECT s.problem_id, s.submission_order, s.active_evaluation_id, s.effective_status,
			       s.effective_verdict, s.effective_normalized_score, p.problem_kind
			FROM submissions s JOIN candidates p ON p.revision_id = s.problem_revision_id
			WHERE s.user_id = $1 AND s.assessment_id IS NULL
		), members AS (
			-- A member rejudge replaces only its slot within the active parent.
			SELECT DISTINCT ON (e.parent_evaluation_id, e.group_member_id)
			       e.parent_evaluation_id, e.verdict, e.effective_normalized_score AS score, e.member_points
			FROM attempts a JOIN evaluations e ON e.parent_evaluation_id = a.active_evaluation_id
			WHERE a.problem_kind = 'group'
			ORDER BY e.parent_evaluation_id, e.group_member_id, e.eval_seq DESC
		), portions AS (
			SELECT parent_evaluation_id, sum(score * member_points) AS earned,
			       sum(member_points) FILTER (WHERE score IS NOT NULL) AS maximum,
			       sum(member_points) FILTER (WHERE verdict = 'SelfCheck') AS self_check_points
			FROM members GROUP BY parent_evaluation_id
		), results AS (
			SELECT a.problem_id, a.submission_order, a.effective_status = 'Completed' AS complete,
			       CASE WHEN a.effective_status <> 'Completed' THEN a.effective_status
			            WHEN a.effective_verdict = 'SelfCheck' AND m.earned IS NOT NULL THEN 'Mixed'
			            ELSE a.effective_verdict END AS status,
			       CASE WHEN a.problem_kind = 'group' THEN m.earned ELSE 100 * a.effective_normalized_score END AS earned,
			       CASE WHEN a.problem_kind = 'group' THEN m.maximum
			            WHEN a.effective_normalized_score IS NOT NULL THEN 100 END AS maximum,
			       CASE WHEN m.earned IS NOT NULL THEN m.self_check_points END AS self_check_points
			FROM attempts a LEFT JOIN portions m ON m.parent_evaluation_id = a.active_evaluation_id
		), progress AS (
			SELECT DISTINCT ON (problem_id) problem_id, status, count(*) OVER w AS attempts,
			       earned AS latest, maximum, self_check_points,
			       -- Compare points, keeping the selected score and its denominator together.
			       max(ARRAY[earned, maximum]) FILTER (WHERE complete AND earned IS NOT NULL) OVER w AS best
			FROM results
			WINDOW w AS (PARTITION BY problem_id)
			ORDER BY problem_id, submission_order DESC
		), catalog AS (
			SELECT p.id, p.slug, p.title, p.problem_kind, p.plugin_id, p.revision_id AS latest_revision_id, p.created_at,
			       COALESCE(g.status, CASE WHEN EXISTS (
			           SELECT 1 FROM submissions s WHERE s.problem_id = p.id AND s.user_id = $1 AND s.assessment_id IS NULL
			       ) THEN 'Previous' ELSE 'Unsubmitted' END) AS status,
			       COALESCE(g.attempts, 0) AS attempts, g.latest, g.maximum, g.self_check_points,
			       g.best[1] AS best, g.best[2] AS best_maximum
			FROM candidates p LEFT JOIN progress g ON g.problem_id = p.id
		), filtered AS (
			SELECT * FROM catalog WHERE $4 = '' OR status = $4
		), page AS (
			SELECT * FROM filtered ORDER BY created_at DESC, id DESC LIMIT $5 OFFSET $6
		), composition AS (
			SELECT m.group_revision_id, child.plugin_id, count(*) AS count,
			       COALESCE(max(pl.manifest_json->>'display_name'), '') AS display_name
			FROM page p JOIN problem_group_revision_members m ON m.group_revision_id = p.latest_revision_id
			JOIN problem_revisions child ON child.id = m.child_problem_revision_id
			LEFT JOIN plugins pl ON pl.plugin_id = child.plugin_id AND pl.version = child.plugin_version
			GROUP BY m.group_revision_id, child.plugin_id
		), summaries AS (
			SELECT group_revision_id, json_build_object('member_count', sum(count),
			       'plugin_breakdown', json_agg(json_build_object('plugin_id', plugin_id,
			       'display_name', display_name, 'count', count) ORDER BY plugin_id)) AS group_summary
			FROM composition GROUP BY group_revision_id
		), items AS (
			SELECT p.*, s.group_summary FROM page p LEFT JOIN summaries s ON s.group_revision_id = p.latest_revision_id
		), types AS (
			SELECT DISTINCT ON (type) type, plugin_id, plugin_version FROM published
			ORDER BY type, created_at DESC, id DESC
		)
		SELECT (SELECT count(*) FROM filtered),
		       (SELECT COALESCE(json_object_agg(t.type, COALESCE(pl.manifest_json->>'display_name', '')), '{}')
		        FROM types t LEFT JOIN plugins pl ON pl.plugin_id = t.plugin_id AND pl.version = t.plugin_version),
		       (SELECT COALESCE(json_agg(items ORDER BY created_at DESC, id DESC), '[]') FROM items)`,
		userID, filter.Query, filter.Type, filter.Status, filter.Limit, filter.Offset,
	).Scan(&page.Total, &page.Types, &page.Problems)
	return page, err
}
