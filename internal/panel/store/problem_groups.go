package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProblemGroupDraftMember represents an ordered member inside a Problem Group's mutable draft.
type ProblemGroupDraftMember struct {
	GroupProblemID         uuid.UUID
	MemberID               string
	Ordinal                int
	Points                 float64
	SourceProblemID        uuid.UUID
	PinnedSourceRevisionID *uuid.UUID
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// ProblemGroupRevisionMember represents an immutable frozen member snapshot inside a published Problem Group Revision.
type ProblemGroupRevisionMember struct {
	GroupRevisionID        uuid.UUID
	MemberID               string
	Ordinal                int
	Points                 float64
	ChildProblemID         uuid.UUID
	ChildProblemRevisionID uuid.UUID
}

// ReplaceGroupDraftMembersTx replaces all draft members of groupProblemID atomically inside tx.
func (s *ProblemStore) ReplaceGroupDraftMembersTx(ctx context.Context, tx pgx.Tx, groupProblemID uuid.UUID, members []ProblemGroupDraftMember) error {
	if _, err := tx.Exec(ctx, `DELETE FROM problem_group_draft_members WHERE group_problem_id = $1`, groupProblemID); err != nil {
		return err
	}
	for _, m := range members {
		_, err := tx.Exec(ctx, `
			INSERT INTO problem_group_draft_members (
				group_problem_id, member_id, ordinal, points,
				source_problem_id, pinned_source_revision_id, created_at, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			groupProblemID, m.MemberID, m.Ordinal, m.Points,
			m.SourceProblemID, m.PinnedSourceRevisionID, m.CreatedAt, m.UpdatedAt,
		)
		if err != nil {
			if IsUniqueViolation(err) {
				return ErrConflict
			}
			return err
		}
	}
	return nil
}

// ListGroupDraftMembers returns all draft members of groupProblemID ordered by ordinal ASC.
func (s *ProblemStore) ListGroupDraftMembers(ctx context.Context, groupProblemID uuid.UUID) ([]ProblemGroupDraftMember, error) {
	return listGroupDraftMembers(ctx, s.pool, groupProblemID)
}

// ListGroupDraftMembersTx returns all draft members of groupProblemID inside tx ordered by ordinal ASC.
func (s *ProblemStore) ListGroupDraftMembersTx(ctx context.Context, tx pgx.Tx, groupProblemID uuid.UUID) ([]ProblemGroupDraftMember, error) {
	return listGroupDraftMembers(ctx, tx, groupProblemID)
}

func listGroupDraftMembers(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, groupProblemID uuid.UUID,
) ([]ProblemGroupDraftMember, error) {
	rows, err := q.Query(ctx, `
		SELECT group_problem_id, member_id, ordinal, points,
		       source_problem_id, pinned_source_revision_id, created_at, updated_at
		FROM problem_group_draft_members
		WHERE group_problem_id = $1
		ORDER BY ordinal ASC`, groupProblemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ProblemGroupDraftMember
	for rows.Next() {
		var m ProblemGroupDraftMember
		if err := rows.Scan(
			&m.GroupProblemID, &m.MemberID, &m.Ordinal, &m.Points,
			&m.SourceProblemID, &m.PinnedSourceRevisionID, &m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateGroupRevisionMembersTx inserts immutable frozen members for groupRevisionID inside tx.
func (s *ProblemStore) CreateGroupRevisionMembersTx(ctx context.Context, tx pgx.Tx, groupRevisionID uuid.UUID, members []ProblemGroupRevisionMember) error {
	for _, m := range members {
		_, err := tx.Exec(ctx, `
			INSERT INTO problem_group_revision_members (
				group_revision_id, member_id, ordinal, points,
				child_problem_id, child_problem_revision_id
			) VALUES ($1,$2,$3,$4,$5,$6)`,
			groupRevisionID, m.MemberID, m.Ordinal, m.Points,
			m.ChildProblemID, m.ChildProblemRevisionID,
		)
		if err != nil {
			if IsUniqueViolation(err) {
				return ErrConflict
			}
			return err
		}
	}
	return nil
}

// FrozenProblemGroupMember includes the pinned Problem Revision fields needed for solver projection.
type FrozenProblemGroupMember struct {
	ProblemGroupRevisionMember
	RevisionNo                                  int
	Title, StatementMD, PluginID, PluginVersion string
	ProblemConfigJSON, DefaultScoringJSON       []byte
}

// ListFrozenProblemGroupMembers reads the members with their pinned revisions in publication order.
func (s *ProblemStore) ListFrozenProblemGroupMembers(ctx context.Context, revisionID uuid.UUID) ([]FrozenProblemGroupMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.member_id, m.ordinal, m.points, m.child_problem_id, m.child_problem_revision_id,
		       r.revision_no, r.title, r.statement_md, r.plugin_id, r.plugin_version,
		       r.problem_config_json, r.default_scoring_json
		FROM problem_group_revision_members m
		JOIN problem_revisions r ON r.id = m.child_problem_revision_id
		WHERE m.group_revision_id = $1
		ORDER BY m.ordinal`, revisionID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (FrozenProblemGroupMember, error) {
		var member FrozenProblemGroupMember
		member.GroupRevisionID = revisionID
		err := row.Scan(&member.MemberID, &member.Ordinal, &member.Points, &member.ChildProblemID, &member.ChildProblemRevisionID,
			&member.RevisionNo, &member.Title, &member.StatementMD, &member.PluginID, &member.PluginVersion,
			&member.ProblemConfigJSON, &member.DefaultScoringJSON)
		return member, err
	})
}

// ListGroupRevisionMembers returns all frozen members of groupRevisionID ordered by ordinal ASC.
func (s *ProblemStore) ListGroupRevisionMembers(ctx context.Context, groupRevisionID uuid.UUID) ([]ProblemGroupRevisionMember, error) {
	return listGroupRevisionMembers(ctx, s.pool, groupRevisionID)
}

// ListGroupRevisionMembersTx returns all frozen members of groupRevisionID inside tx ordered by ordinal ASC.
func (s *ProblemStore) ListGroupRevisionMembersTx(ctx context.Context, tx pgx.Tx, groupRevisionID uuid.UUID) ([]ProblemGroupRevisionMember, error) {
	return listGroupRevisionMembers(ctx, tx, groupRevisionID)
}

func listGroupRevisionMembers(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, groupRevisionID uuid.UUID,
) ([]ProblemGroupRevisionMember, error) {
	rows, err := q.Query(ctx, `
		SELECT group_revision_id, member_id, ordinal, points,
		       child_problem_id, child_problem_revision_id
		FROM problem_group_revision_members
		WHERE group_revision_id = $1
		ORDER BY ordinal ASC`, groupRevisionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ProblemGroupRevisionMember
	for rows.Next() {
		var m ProblemGroupRevisionMember
		if err := rows.Scan(
			&m.GroupRevisionID, &m.MemberID, &m.Ordinal, &m.Points,
			&m.ChildProblemID, &m.ChildProblemRevisionID,
		); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpdateGroupDraftMemberPinnedRevisionTx updates pinned_source_revision_id for a single draft member inside tx.
func (s *ProblemStore) UpdateGroupDraftMemberPinnedRevisionTx(
	ctx context.Context,
	tx pgx.Tx,
	groupProblemID uuid.UUID,
	memberID string,
	pinnedRevisionID *uuid.UUID,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE problem_group_draft_members
		SET pinned_source_revision_id = $3,
		    updated_at = $4
		WHERE group_problem_id = $1 AND member_id = $2`,
		groupProblemID, memberID, pinnedRevisionID, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IsRevisionReferenced reports whether revisionID is referenced by any frozen Problem Group revision
// or pinned by a Problem Group draft member, implementing service.RevisionReferenceChecker.
func (s *ProblemStore) IsRevisionReferenced(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (bool, error) {
	var referenced bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM problem_group_revision_members WHERE child_problem_revision_id = $1
			UNION ALL
			SELECT 1 FROM problem_group_draft_members WHERE pinned_source_revision_id = $1
		)`, revisionID).Scan(&referenced)
	return referenced, err
}
