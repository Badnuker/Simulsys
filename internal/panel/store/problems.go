package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ProblemVisibilityPrivate = "private"
	ProblemVisibilityPublic  = "public"

	ProblemKindAtomic = "atomic"
	ProblemKindGroup  = "group"

	ProblemVisibilityScopeLibrary      = "library"
	ProblemVisibilityScopeGroupPrivate = "group_private"
)

// IsForeignKeyViolation reports whether err wraps a PostgreSQL foreign_key_violation (23503).
func IsForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// Problem represents a mutable authoring Problem entity with optimistic draft_version locking.
type Problem struct {
	ID                 uuid.UUID
	Slug               *string
	Title              string
	StatementMD        string
	Visibility         string
	ProblemKind        string
	VisibilityScope    string
	OwnerGroupID       *uuid.UUID
	PluginID           string
	PluginVersion      string
	DraftConfigJSON    []byte
	DraftDatasetDigest *string
	DraftVersion       int64
	LatestRevisionID   *uuid.UUID
	CreatedBy          uuid.UUID
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// ProblemRevision represents an immutable published snapshot of a Problem.
type ProblemRevision struct {
	ID                 uuid.UUID
	ProblemID          uuid.UUID
	RevisionNo         int
	Title              string
	StatementMD        string
	Visibility         string
	ProblemKind        string
	PluginID           string
	PluginVersion      string
	ProblemConfigJSON  []byte
	DatasetDigest      *string
	DefaultScoringJSON []byte
	ArchivedAt         *time.Time
	PublishedBy        uuid.UUID
	CreatedAt          time.Time
}

// ProblemMaintainer represents a resource-level Problem Maintainer grant on a Problem.
type ProblemMaintainer struct {
	ProblemID uuid.UUID
	UserID    uuid.UUID
	GrantedBy *uuid.UUID
	CreatedAt time.Time
}

// ProblemStore provides typed PostgreSQL access to problems, problem_revisions, and problem_maintainers.
type ProblemStore struct {
	pool *pgxpool.Pool
}

func NewProblemStore(pool *pgxpool.Pool) *ProblemStore {
	return &ProblemStore{pool: pool}
}

func (s *ProblemStore) CreateProblemTx(ctx context.Context, tx pgx.Tx, p Problem) error {
	if p.ProblemKind == "" {
		p.ProblemKind = ProblemKindAtomic
	}
	if p.VisibilityScope == "" {
		p.VisibilityScope = ProblemVisibilityScopeLibrary
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO problems (
			id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
			plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
			created_by, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		p.ID, p.Slug, p.Title, p.StatementMD, p.Visibility, p.ProblemKind, p.VisibilityScope, p.OwnerGroupID,
		p.PluginID, p.PluginVersion, p.DraftConfigJSON, p.DraftDatasetDigest, p.DraftVersion, p.LatestRevisionID,
		p.CreatedBy, p.CreatedAt, p.UpdatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *ProblemStore) NextProblemCodeTx(ctx context.Context, tx pgx.Tx) (string, error) {
	return s.nextCodeTx(ctx, tx, "problem_code_seq", "P")
}

func (s *ProblemStore) NextProblemGroupCodeTx(ctx context.Context, tx pgx.Tx) (string, error) {
	return s.nextCodeTx(ctx, tx, "problem_group_code_seq", "G")
}

func (s *ProblemStore) nextCodeTx(ctx context.Context, tx pgx.Tx, seqName, prefix string) (string, error) {
	for {
		var seq int64
		if err := tx.QueryRow(ctx, `SELECT nextval($1)`, seqName).Scan(&seq); err != nil {
			return "", err
		}
		code := fmt.Sprintf("%s%d", prefix, seq)
		var exists bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM problems WHERE slug = $1)`, code).Scan(&exists)
		if err != nil {
			return "", err
		}
		if !exists {
			return code, nil
		}
	}
}

func (s *ProblemStore) GetProblem(ctx context.Context, id uuid.UUID) (Problem, error) {
	return scanProblem(s.pool.QueryRow(ctx, `
		SELECT id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
		       plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
		       created_by, created_at, updated_at
		FROM problems
		WHERE id = $1`, id))
}

func (s *ProblemStore) GetProblemForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Problem, error) {
	return scanProblem(tx.QueryRow(ctx, `
		SELECT id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
		       plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
		       created_by, created_at, updated_at
		FROM problems
		WHERE id = $1
		FOR UPDATE`, id))
}

func (s *ProblemStore) UpdateProblemDraftTx(ctx context.Context, tx pgx.Tx, p Problem) (Problem, error) {
	return scanProblem(tx.QueryRow(ctx, `
		UPDATE problems
		SET slug = $2,
		    title = $3,
		    statement_md = $4,
		    visibility = $5,
		    draft_config_json = $6,
		    draft_dataset_digest = $7,
		    draft_version = draft_version + 1,
		    updated_at = $8
		WHERE id = $1
		RETURNING id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
		          plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
		          created_by, created_at, updated_at`,
		p.ID, p.Slug, p.Title, p.StatementMD, p.Visibility,
		p.DraftConfigJSON, p.DraftDatasetDigest, p.UpdatedAt,
	))
}

func (s *ProblemStore) BumpDraftVersionTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (Problem, error) {
	return scanProblem(tx.QueryRow(ctx, `
		UPDATE problems
		SET draft_version = draft_version + 1,
		    updated_at = $2
		WHERE id = $1
		RETURNING id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
		          plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
		          created_by, created_at, updated_at`,
		id, now,
	))
}

// PromoteGroupPrivateProblemTx converts a group_private Problem into a standalone library Problem.
func (s *ProblemStore) PromoteGroupPrivateProblemTx(ctx context.Context, tx pgx.Tx, p Problem) (Problem, error) {
	row := tx.QueryRow(ctx, `
		UPDATE problems
		SET slug = $2,
		    title = $3,
		    visibility = $4,
		    visibility_scope = 'library',
		    owner_group_id = NULL,
		    draft_version = draft_version + 1,
		    updated_at = $5
		WHERE id = $1
		RETURNING id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
		          plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
		          created_by, created_at, updated_at`,
		p.ID, p.Slug, p.Title, p.Visibility, p.UpdatedAt,
	)
	updated, err := scanProblem(row)
	if IsUniqueViolation(err) {
		return Problem{}, ErrConflict
	}
	return updated, err
}

func (s *ProblemStore) DeleteProblemTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM problems WHERE id = $1`, id)
	return err
}

func (s *ProblemStore) SetLatestRevisionTx(ctx context.Context, tx pgx.Tx, problemID uuid.UUID, revisionID *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE problems
		SET latest_revision_id = $2, updated_at = $3
		WHERE id = $1`, problemID, revisionID, now)
	return err
}

// PracticeListRow contains no authoring or answer data. Composition always refers to the
// published revision, even when its maintainer is editing a different draft.
type PracticeListRow struct {
	ID                                                      uuid.UUID
	Slug                                                    *string
	Title, Visibility, ProblemKind, PluginID, PluginVersion string
	LatestRevisionID                                        *uuid.UUID
	RevisionNo                                              *int
	MemberPlugins                                           []string
	TotalPoints                                             float64
}

func (s *ProblemStore) ListPracticeProblems(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]PracticeListRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.slug, COALESCE(r.title, p.title), p.visibility, p.problem_kind,
		       p.plugin_id, p.plugin_version, r.id, r.revision_no,
		       array_agg(child.plugin_id) FILTER (WHERE child.id IS NOT NULL),
		       COALESCE(sum(m.points), 0)
		FROM problems p
		LEFT JOIN problem_revisions r ON r.id = p.latest_revision_id AND r.archived_at IS NULL
		LEFT JOIN problem_group_revision_members m ON m.group_revision_id = r.id
		LEFT JOIN problem_revisions child ON child.id = m.child_problem_revision_id
		WHERE p.visibility_scope = 'library'
		  AND ($2 OR p.visibility = 'public' OR EXISTS (
		      SELECT 1 FROM problem_maintainers pm WHERE pm.problem_id = p.id AND pm.user_id = $1
		  ))
		GROUP BY p.id, r.id
		ORDER BY p.created_at DESC, p.id DESC`, userID, isAdmin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PracticeListRow])
}

// ListVisibleProblems returns all library-scoped problems for Admin, or public + maintained private library problems for other users.
func (s *ProblemStore) ListVisibleProblems(ctx context.Context, userID uuid.UUID, isAdmin bool) ([]Problem, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if isAdmin {
		rows, err = s.pool.Query(ctx, `
			SELECT id, slug, title, statement_md, visibility, problem_kind, visibility_scope, owner_group_id,
			       plugin_id, plugin_version, draft_config_json, draft_dataset_digest, draft_version, latest_revision_id,
			       created_by, created_at, updated_at
			FROM problems
			WHERE visibility_scope = 'library'
			ORDER BY created_at DESC, id DESC`)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT p.id, p.slug, p.title, p.statement_md, p.visibility, p.problem_kind, p.visibility_scope, p.owner_group_id,
			       p.plugin_id, p.plugin_version, p.draft_config_json, p.draft_dataset_digest, p.draft_version, p.latest_revision_id,
			       p.created_by, p.created_at, p.updated_at
			FROM problems p
			WHERE p.visibility_scope = 'library'
			  AND (p.visibility = 'public'
			   OR EXISTS (
			       SELECT 1 FROM problem_maintainers pm
			       WHERE pm.problem_id = p.id AND pm.user_id = $1
			   ))
			ORDER BY p.created_at DESC, p.id DESC`, userID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Problem
	for rows.Next() {
		p, err := scanProblem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *ProblemStore) AddMaintainerTx(ctx context.Context, tx pgx.Tx, m ProblemMaintainer) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO problem_maintainers (problem_id, user_id, granted_by, created_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (problem_id, user_id) DO NOTHING`,
		m.ProblemID, m.UserID, m.GrantedBy, m.CreatedAt)
	return err
}

func (s *ProblemStore) RemoveMaintainerTx(ctx context.Context, tx pgx.Tx, problemID, userID uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM problem_maintainers
		WHERE problem_id = $1 AND user_id = $2`, problemID, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *ProblemStore) IsMaintainer(ctx context.Context, problemID, userID uuid.UUID) (bool, error) {
	return isProblemMaintainer(ctx, s.pool, problemID, userID)
}

func (s *ProblemStore) IsMaintainerTx(ctx context.Context, tx pgx.Tx, problemID, userID uuid.UUID) (bool, error) {
	return isProblemMaintainer(ctx, tx, problemID, userID)
}

func isProblemMaintainer(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, problemID, userID uuid.UUID,
) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM problem_maintainers
			WHERE problem_id = $1 AND user_id = $2
		)`, problemID, userID).Scan(&ok)
	return ok, err
}

func (s *ProblemStore) ListMaintainers(ctx context.Context, problemID uuid.UUID) ([]ProblemMaintainer, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT problem_id, user_id, granted_by, created_at
		FROM problem_maintainers
		WHERE problem_id = $1
		ORDER BY created_at ASC`, problemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProblemMaintainer
	for rows.Next() {
		var m ProblemMaintainer
		if err := rows.Scan(&m.ProblemID, &m.UserID, &m.GrantedBy, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UserMaintainsDataset reports whether userID is a Problem Maintainer of ANY Problem whose
// current draft_dataset_digest OR any ProblemRevision.dataset_digest equals datasetDigest.
func (s *ProblemStore) UserMaintainsDataset(ctx context.Context, userID uuid.UUID, datasetDigest string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM problems p
			JOIN problem_maintainers pm ON pm.problem_id = p.id
			WHERE pm.user_id = $1
			  AND p.draft_dataset_digest = $2
			UNION ALL
			SELECT 1
			FROM problem_revisions r
			JOIN problem_maintainers pm ON pm.problem_id = r.problem_id
			WHERE pm.user_id = $1
			  AND r.dataset_digest = $2
		)`, userID, datasetDigest).Scan(&ok)
	return ok, err
}

func (s *ProblemStore) NextRevisionNoTx(ctx context.Context, tx pgx.Tx, problemID uuid.UUID) (int, error) {
	var next int
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(MAX(revision_no), 0) + 1
		FROM problem_revisions
		WHERE problem_id = $1`, problemID).Scan(&next)
	return next, err
}

func (s *ProblemStore) CreateRevisionTx(ctx context.Context, tx pgx.Tx, rev ProblemRevision) error {
	if rev.ProblemKind == "" {
		rev.ProblemKind = ProblemKindAtomic
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO problem_revisions (
			id, problem_id, revision_no, title, statement_md, problem_kind, plugin_id, plugin_version,
			problem_config_json, dataset_digest, default_scoring_json, archived_at,
			published_by, created_at, visibility
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		rev.ID, rev.ProblemID, rev.RevisionNo, rev.Title, rev.StatementMD, rev.ProblemKind,
		rev.PluginID, rev.PluginVersion, rev.ProblemConfigJSON, rev.DatasetDigest,
		rev.DefaultScoringJSON, rev.ArchivedAt, rev.PublishedBy, rev.CreatedAt, rev.Visibility,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *ProblemStore) GetRevision(ctx context.Context, revisionID uuid.UUID) (ProblemRevision, error) {
	return getProblemRevision(ctx, s.pool, revisionID)
}

func (s *ProblemStore) GetRevisionTx(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (ProblemRevision, error) {
	return getProblemRevision(ctx, tx, revisionID)
}

func getProblemRevision(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, revisionID uuid.UUID,
) (ProblemRevision, error) {
	return scanRevision(q.QueryRow(ctx, `
		SELECT id, problem_id, revision_no, title, statement_md, problem_kind, plugin_id, plugin_version,
		       problem_config_json, dataset_digest, default_scoring_json, archived_at,
		       published_by, created_at, visibility
		FROM problem_revisions
		WHERE id = $1`, revisionID))
}

func (s *ProblemStore) GetRevisionForUpdateTx(ctx context.Context, tx pgx.Tx, problemID, revisionID uuid.UUID) (ProblemRevision, error) {
	return scanRevision(tx.QueryRow(ctx, `
		SELECT id, problem_id, revision_no, title, statement_md, problem_kind, plugin_id, plugin_version,
		       problem_config_json, dataset_digest, default_scoring_json, archived_at,
		       published_by, created_at, visibility
		FROM problem_revisions
		WHERE problem_id = $1 AND id = $2
		FOR UPDATE`, problemID, revisionID))
}

func (s *ProblemStore) ListRevisions(ctx context.Context, problemID uuid.UUID, includeArchived bool) ([]ProblemRevision, error) {
	query := `
		SELECT id, problem_id, revision_no, title, statement_md, problem_kind, plugin_id, plugin_version,
		       problem_config_json, dataset_digest, default_scoring_json, archived_at,
		       published_by, created_at, visibility
		FROM problem_revisions
		WHERE problem_id = $1`
	if !includeArchived {
		query += ` AND archived_at IS NULL`
	}
	query += ` ORDER BY revision_no DESC`

	rows, err := s.pool.Query(ctx, query, problemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProblemRevision
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *ProblemStore) ArchiveRevisionTx(ctx context.Context, tx pgx.Tx, problemID, revisionID uuid.UUID, now time.Time) (ProblemRevision, error) {
	return scanRevision(tx.QueryRow(ctx, `
		UPDATE problem_revisions
		SET archived_at = COALESCE(archived_at, $3)
		WHERE problem_id = $1 AND id = $2
		RETURNING id, problem_id, revision_no, title, statement_md, problem_kind, plugin_id, plugin_version,
		          problem_config_json, dataset_digest, default_scoring_json, archived_at,
		          published_by, created_at, visibility`,
		problemID, revisionID, now))
}

func (s *ProblemStore) DeleteRevisionTx(ctx context.Context, tx pgx.Tx, problemID, revisionID uuid.UUID) error {
	tag, err := tx.Exec(ctx, `
		DELETE FROM problem_revisions
		WHERE problem_id = $1 AND id = $2`, problemID, revisionID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *ProblemStore) LatestRemainingRevisionIDTx(ctx context.Context, tx pgx.Tx, problemID, excludeRevisionID uuid.UUID) (*uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id
		FROM problem_revisions
		WHERE problem_id = $1 AND id <> $2
		ORDER BY revision_no DESC
		LIMIT 1`, problemID, excludeRevisionID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func scanProblem(row rowScanner) (Problem, error) {
	var p Problem
	err := row.Scan(
		&p.ID, &p.Slug, &p.Title, &p.StatementMD, &p.Visibility, &p.ProblemKind, &p.VisibilityScope, &p.OwnerGroupID,
		&p.PluginID, &p.PluginVersion, &p.DraftConfigJSON, &p.DraftDatasetDigest, &p.DraftVersion, &p.LatestRevisionID,
		&p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Problem{}, ErrNotFound
	}
	if IsUniqueViolation(err) {
		return Problem{}, ErrConflict
	}
	return p, err
}

func scanRevision(row rowScanner) (ProblemRevision, error) {
	var r ProblemRevision
	err := row.Scan(
		&r.ID, &r.ProblemID, &r.RevisionNo, &r.Title, &r.StatementMD, &r.ProblemKind, &r.PluginID, &r.PluginVersion,
		&r.ProblemConfigJSON, &r.DatasetDigest, &r.DefaultScoringJSON, &r.ArchivedAt,
		&r.PublishedBy, &r.CreatedAt, &r.Visibility,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProblemRevision{}, ErrNotFound
	}
	return r, err
}
