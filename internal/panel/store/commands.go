package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Command struct {
	Kind   string    `json:"kind"`
	ID     uuid.UUID `json:"id"`
	Title  string    `json:"title"`
	Slug   string    `json:"slug,omitempty"`
	Manage bool      `json:"manage,omitempty"`
}

func ListCommands(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, admin bool, query string, ids []uuid.UUID) ([]Command, error) {
	rows, err := pool.Query(ctx, `
		WITH library AS NOT MATERIALIZED (
			SELECT p.id, p.title, p.latest_revision_id, COALESCE(p.slug, '') AS slug, p.visibility,
			       ($2 OR EXISTS (SELECT 1 FROM problem_maintainers pm
			           WHERE pm.user_id = $1 AND pm.problem_id = p.id)) AS author
			FROM problems p
			WHERE p.visibility_scope = 'library' AND ($3 <> '' OR p.id = ANY($4::uuid[]))
		), targets AS (
			SELECT 'problem' AS kind, p.id, r.title, p.slug, false AS manage
			FROM library p JOIN problem_revisions r ON r.id = p.latest_revision_id
			WHERE r.archived_at IS NULL AND (p.visibility = 'public' OR p.author)
			UNION ALL
			SELECT 'edit', p.id, p.title, p.slug, false FROM library p WHERE p.author
			UNION ALL
			SELECT 'assessment', a.id, a.title, '', $2 OR EXISTS (
				SELECT 1 FROM assessment_members m WHERE m.user_id = $1 AND m.assessment_id = a.id AND m.role = $5
			)
			FROM assessments a
			WHERE ($3 <> '' OR a.id = ANY($4::uuid[])) AND ($2 OR a.access_mode = 'public' OR EXISTS (
				SELECT 1 FROM assessment_members m WHERE m.user_id = $1 AND m.assessment_id = a.id
			))
		), matches AS (
			SELECT *, row_number() OVER (PARTITION BY kind ORDER BY
				lower(slug) = lower($3) DESC, lower(title) = lower($3) DESC, id DESC) AS rank
			FROM targets WHERE $3 = '' OR strpos(lower(title), lower($3)) > 0 OR strpos(lower(slug), lower($3)) > 0
		)
		SELECT kind, id, title, slug, manage FROM matches WHERE rank <= 8 ORDER BY rank, kind`,
		userID, admin, query, ids, AssessmentRoleManager)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Command])
}
