package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"simulsys/internal/shared/uuidv7"
)

// RetainDraftImagesTx pins only references uploaded to this problem. Lock the
// objects, in digest order, before extending any lifetime (GC uses this lock).
func (s *ProblemStore) RetainDraftImagesTx(ctx context.Context, tx pgx.Tx, problemID uuid.UUID, digests []string, now, expires time.Time) error {
	owner := problemID.String()
	if len(digests) != 0 {
		locked, err := tx.Exec(ctx, `SELECT b.sha256 FROM blob_objects b
            WHERE b.status='active' AND b.sha256=ANY($2::text[]) AND EXISTS (
                SELECT 1 FROM blob_references r WHERE r.owner_type='draft_image'
                AND r.owner_id=$1 AND r.blob_sha256=b.sha256 AND r.pruned_at IS NULL
                AND (r.expires_at IS NULL OR r.expires_at>$3 OR EXISTS (
                    SELECT 1 FROM problem_revisions v JOIN blob_references frozen
                      ON frozen.owner_type='revision_image' AND frozen.owner_id=v.id::text
                    WHERE v.problem_id::text=$1 AND frozen.blob_sha256=b.sha256)))
            ORDER BY b.sha256 FOR UPDATE`, owner, digests, now)
		if err != nil {
			return err
		}
		if int(locked.RowsAffected()) != len(digests) {
			return ErrNotFound
		}
	}
	_, err := tx.Exec(ctx, `UPDATE blob_references SET expires_at=CASE WHEN blob_sha256=ANY($2::text[]) THEN NULL ELSE $3::timestamptz END
        WHERE owner_type='draft_image' AND owner_id=$1 AND pruned_at IS NULL
          AND (expires_at IS NULL) IS DISTINCT FROM (blob_sha256=ANY($2::text[]))`, owner, digests, expires)
	return err
}

func (s *ProblemStore) HasDraftImage(ctx context.Context, problemID uuid.UUID, digest string, now time.Time) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM blob_references WHERE owner_type='draft_image' AND owner_id=$1
        AND blob_sha256=$2 AND pruned_at IS NULL AND (expires_at IS NULL OR expires_at>$3))`, problemID.String(), digest, now).Scan(&ok)
	return ok, err
}

// PinRevisionImageTx copies only a saved, permanent draft reference. The
// caller holds the problem row lock and iterates in digest order.
func (s *ProblemStore) PinRevisionImageTx(ctx context.Context, tx pgx.Tx, rev ProblemRevision, digest, visibility string) error {
	result, err := tx.Exec(ctx, `INSERT INTO blob_references (id,blob_sha256,owner_type,owner_id,visibility,created_at)
        SELECT $1,b.sha256,'revision_image',$2,$3,$4 FROM blob_objects b
        WHERE b.sha256=$5 AND b.status='active' AND EXISTS (
            SELECT 1 FROM blob_references r WHERE r.owner_type='draft_image' AND r.owner_id=$6
            AND r.blob_sha256=b.sha256 AND r.expires_at IS NULL AND r.pruned_at IS NULL)
        FOR UPDATE OF b`, uuidv7.NewAt(rev.CreatedAt), rev.ID.String(), visibility, rev.CreatedAt, digest, rev.ProblemID.String())
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *ProblemStore) HasRevisionImage(ctx context.Context, revision uuid.UUID, digest string, allowPrivate bool) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM blob_references WHERE owner_type='revision_image' AND owner_id=$1
        AND blob_sha256=$2 AND ($3 OR visibility='public'))`, revision.String(), digest, allowPrivate).Scan(&ok)
	return ok, err
}

func (s *ProblemStore) HasEvaluationImage(ctx context.Context, evaluation uuid.UUID, digest string, feedback bool) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM evaluations e JOIN submissions s ON s.id=e.submission_id
        JOIN blob_references r ON r.owner_type='revision_image' AND r.owner_id=coalesce(e.problem_revision_id,s.problem_revision_id)::text
        WHERE e.id=$1 AND r.blob_sha256=$2 AND ($3 OR r.visibility='public'))`, evaluation, digest, feedback).Scan(&ok)
	return ok, err
}

func (s *ProblemStore) DeleteDraftImagesTx(ctx context.Context, tx pgx.Tx, problemID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM blob_references WHERE owner_type='draft_image' AND owner_id IN
        (SELECT id::text FROM problems WHERE id=$1 OR owner_group_id=$1)`, problemID)
	return err
}
