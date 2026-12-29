package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Blob lifecycle statuses for two-phase Mark-and-Sweep GC.
const (
	BlobStatusActive   = "active"
	BlobStatusDeleting = "deleting"
)

// Canonical blob_references owner types.
const (
	BlobOwnerDatasetManifest      = "dataset_manifest"
	BlobOwnerDraftDataset         = "draft_dataset"
	BlobOwnerDraftImage           = "draft_image"
	BlobOwnerRevisionImage        = "revision_image"
	BlobOwnerSubmissionAttachment = "submission_attachment"
	BlobOwnerIntermediateArtifact = "intermediate_artifact"
	BlobOwnerReportAttachment     = "report_attachment"
	BlobOwnerReportOverflow       = "report_overflow"
	BlobOwnerDiagnosticOverflow   = "diagnostic_overflow"
	BlobOwnerLeaseUpload          = "lease_upload"
	BlobOwnerPluginAsset          = "plugin_asset"
)

// Canonical blob_references visibility tags.
const (
	BlobVisibilityPublic     = "public"
	BlobVisibilityHidden     = "hidden"
	BlobVisibilityAfterClose = "after_close"
)

// BlobObject mirrors a row in blob_objects.
type BlobObject struct {
	SHA256         string
	SizeBytes      int64
	MediaType      string
	StorageBackend string
	Status         string
	CreatedAt      time.Time
}

// BlobReference mirrors a row in blob_references.
type BlobReference struct {
	UploadScope string
	UploadName  string
	ID          uuid.UUID
	BlobSHA256  string
	OwnerType   string
	OwnerID     string
	Visibility  string
	ExpiresAt   *time.Time
	PrunedAt    *time.Time
	CreatedAt   time.Time
}

// DatasetManifestRecord mirrors a row in dataset_manifests.
type DatasetManifestRecord struct {
	DatasetDigest      string
	ManifestBlobSHA256 string
	ManifestJSON       json.RawMessage
	FileCount          int
	TotalBytes         int64
	CreatedAt          time.Time
}

// BlobStore provides SQL-first PostgreSQL access to blob_objects, blob_references, and dataset_manifests.
type BlobStore struct {
	pool *pgxpool.Pool
}

func NewBlobStore(pool *pgxpool.Pool) *BlobStore {
	return &BlobStore{pool: pool}
}

func (s *BlobStore) Pool() *pgxpool.Pool {
	return s.pool
}

// GetObject fetches a blob_objects row by sha256.
func (s *BlobStore) GetObject(ctx context.Context, sha256 string) (BlobObject, error) {
	var obj BlobObject
	err := s.pool.QueryRow(ctx, `
		SELECT sha256, size_bytes, media_type, storage_backend, status, created_at
		FROM blob_objects
		WHERE sha256 = $1
	`, sha256).Scan(&obj.SHA256, &obj.SizeBytes, &obj.MediaType, &obj.StorageBackend, &obj.Status, &obj.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BlobObject{}, ErrNotFound
		}
		return BlobObject{}, fmt.Errorf("get blob_object: %w", err)
	}
	return obj, nil
}

// LockObjectForUpdateTx acquires a row-level FOR UPDATE lock on blob_objects(sha256).
func (s *BlobStore) LockObjectForUpdateTx(ctx context.Context, tx pgx.Tx, sha256 string) (BlobObject, error) {
	var obj BlobObject
	err := tx.QueryRow(ctx, `
		SELECT sha256, size_bytes, media_type, storage_backend, status, created_at
		FROM blob_objects
		WHERE sha256 = $1
		FOR UPDATE
	`, sha256).Scan(&obj.SHA256, &obj.SizeBytes, &obj.MediaType, &obj.StorageBackend, &obj.Status, &obj.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BlobObject{}, ErrNotFound
		}
		return BlobObject{}, fmt.Errorf("lock blob_object for update: %w", err)
	}
	return obj, nil
}

// InsertObjectIfAbsentTx inserts an active blob_objects row, returning inserted=false on PK conflict.
func (s *BlobStore) InsertObjectIfAbsentTx(ctx context.Context, tx pgx.Tx, obj BlobObject) (inserted bool, err error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO blob_objects (sha256, size_bytes, media_type, storage_backend, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (sha256) DO NOTHING
	`, obj.SHA256, obj.SizeBytes, obj.MediaType, obj.StorageBackend, obj.Status, obj.CreatedAt)
	if err != nil {
		return false, fmt.Errorf("insert blob_object: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// TouchObjectCreatedAtTx refreshes created_at on an active blob during dedup upload so freshly
// deduplicated unreferenced blobs receive a fresh GC grace period.
func (s *BlobStore) TouchObjectCreatedAtTx(ctx context.Context, tx pgx.Tx, sha256 string, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE blob_objects
		SET created_at = GREATEST(created_at, $2)
		WHERE sha256 = $1 AND status = 'active'
	`, sha256, now)
	if err != nil {
		return fmt.Errorf("touch blob_object created_at: %w", err)
	}
	return nil
}

// InsertReferenceTx inserts a blob_references row inside an existing transaction.
func (s *BlobStore) InsertReferenceTx(ctx context.Context, tx pgx.Tx, ref BlobReference) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO blob_references (id, blob_sha256, owner_type, owner_id, visibility, expires_at, pruned_at, created_at, upload_scope, upload_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, ref.ID, ref.BlobSHA256, ref.OwnerType, ref.OwnerID, ref.Visibility, ref.ExpiresAt, ref.PrunedAt, ref.CreatedAt, ref.UploadScope, ref.UploadName)
	if err != nil {
		return fmt.Errorf("insert blob_reference: %w", err)
	}
	return nil
}

// HasLiveUpload checks that the user personally uploaded the digest and its reference is still live.
func (s *BlobStore) HasLiveUpload(ctx context.Context, tx pgx.Tx, userID, digest string, now time.Time, scope *string) (bool, error) {
	const query = `SELECT EXISTS (SELECT 1 FROM blob_references WHERE owner_type='submission_attachment'
		AND owner_id=$1 AND blob_sha256=$2 AND visibility='public' AND pruned_at IS NULL
		AND (expires_at IS NULL OR expires_at>$3) AND ($4::text IS NULL OR upload_scope=$4))`
	var row pgx.Row
	if tx == nil {
		row = s.pool.QueryRow(ctx, query, userID, digest, now, scope)
	} else {
		row = tx.QueryRow(ctx, query, userID, digest, now, scope)
	}
	var found bool
	err := row.Scan(&found)
	return found, err
}

type AnswerUpload struct {
	ID     uuid.UUID
	Name   string
	SHA256 string
	Size   int64
}

// AnswerUploads resolves scoped, live uploads independently of any supplied file metadata.
func AnswerUploads(ctx context.Context, tx pgx.Tx, user uuid.UUID, scope string, ids []uuid.UUID, now time.Time) ([]AnswerUpload, error) {
	rows, err := tx.Query(ctx, `SELECT r.id,r.upload_name,r.blob_sha256,b.size_bytes
 FROM blob_references r JOIN blob_objects b ON b.sha256=r.blob_sha256
 WHERE r.owner_type='submission_attachment' AND r.owner_id=$1 AND r.upload_scope=$2 AND r.id=ANY($3)
 AND r.pruned_at IS NULL AND (r.expires_at IS NULL OR r.expires_at>$4) AND b.status='active'`, user.String(), scope, ids, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AnswerUpload])
}

// SiblingUploadUsage counts other members' currently selected uploads. Only
// live references on this paper contribute; binding rechecks the whole payload.
func SiblingUploadUsage(ctx context.Context, tx pgx.Tx, user uuid.UUID, prefix, scope string, ids []uuid.UUID, now time.Time) (int, int64, error) {
	var count int
	var size int64
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE right(r.upload_scope,7)<>'/inline'), coalesce(sum(b.size_bytes),0)
        FROM blob_references r JOIN blob_objects b ON b.sha256=r.blob_sha256
        WHERE r.owner_type='submission_attachment' AND r.owner_id=$1 AND starts_with(r.upload_scope,$2)
          AND r.upload_scope NOT IN ($3, $3 || '/inline') AND r.id=ANY($4)
          AND r.pruned_at IS NULL AND (r.expires_at IS NULL OR r.expires_at>$5) AND b.status='active'`, user.String(), prefix, scope, ids, now).Scan(&count, &size)
	return count, size, err
}

// HasVisibleSubmissionArtifact restricts a digest lookup to this submission and its evaluations.
// When allowDiagnostic is true (Admin only), live diagnostic_overflow artifacts belonging to
// this submission's evaluation work units are also permitted.
func (s *BlobStore) HasVisibleSubmissionArtifact(ctx context.Context, sub uuid.UUID, digest, memberID string, now time.Time, privileged, afterClose, allowDiagnostic bool) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM blob_references r WHERE r.blob_sha256=$2 AND r.pruned_at IS NULL
			AND (r.expires_at IS NULL OR r.expires_at>$3)
			AND ($4 OR r.visibility='public' OR ($5 AND r.visibility='after_close'))
			AND ((r.owner_type='submission_attachment' AND r.owner_id=$1::uuid::text AND r.upload_scope=$7)
				OR ($7='' AND r.owner_type='report_attachment' AND EXISTS (
					SELECT 1 FROM evaluations e WHERE e.submission_id=$1 AND e.id::text=r.owner_id))
				OR ($7='' AND $6 AND r.owner_type='diagnostic_overflow' AND EXISTS (
					SELECT 1 FROM work_units w JOIN evaluations e ON e.id=w.evaluation_id
					WHERE e.submission_id=$1 AND w.id::text=r.owner_id))))`,
		sub, digest, now, privileged, afterClose, allowDiagnostic, memberID).Scan(&allowed)
	return allowed, err
}

// DeleteReferencesByOwnerTx removes all blob_references rows for (owner_type, owner_id) inside a transaction.
func (s *BlobStore) DeleteReferencesByOwnerTx(ctx context.Context, tx pgx.Tx, ownerType, ownerID string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM blob_references
		WHERE owner_type = $1 AND owner_id = $2
	`, ownerType, ownerID)
	if err != nil {
		return 0, fmt.Errorf("delete blob_references by owner: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ListReferencesByOwner returns all blob_references rows for a given (owner_type, owner_id).
func (s *BlobStore) ListReferencesByOwner(ctx context.Context, ownerType, ownerID string) ([]BlobReference, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, blob_sha256, owner_type, owner_id, visibility, expires_at, pruned_at, created_at, upload_scope, upload_name
		FROM blob_references
		WHERE owner_type = $1 AND owner_id = $2
		ORDER BY created_at ASC
	`, ownerType, ownerID)
	if err != nil {
		return nil, fmt.Errorf("list blob_references by owner: %w", err)
	}
	defer rows.Close()
	return scanBlobReferences(rows)
}

// ListReferencesByBlob returns all blob_references rows for a given blob_sha256.
func (s *BlobStore) ListReferencesByBlob(ctx context.Context, sha256 string) ([]BlobReference, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, blob_sha256, owner_type, owner_id, visibility, expires_at, pruned_at, created_at, upload_scope, upload_name
		FROM blob_references
		WHERE blob_sha256 = $1
		ORDER BY created_at ASC
	`, sha256)
	if err != nil {
		return nil, fmt.Errorf("list blob_references by blob: %w", err)
	}
	defer rows.Close()
	return scanBlobReferences(rows)
}

// HasActiveReportOverflowRef reports whether sha256 is referenced as an internal report_overflow artifact.
func (s *BlobStore) HasActiveReportOverflowRef(ctx context.Context, sha256 string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM blob_references
			WHERE blob_sha256 = $1
			  AND owner_type = 'report_overflow'
			  AND pruned_at IS NULL
		)
	`, sha256).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check report_overflow ref: %w", err)
	}
	return exists, nil
}

// PruneOversizedReportAttachments sets pruned_at tombstones on report_attachment references whose
// underlying blob meets minSizeBytes and whose created_at <= cutoff.
func (s *BlobStore) PruneOversizedReportAttachments(ctx context.Context, minSizeBytes int64, cutoff time.Time, prunedAt time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE blob_references r
		SET pruned_at = $3
		FROM blob_objects b
		WHERE r.blob_sha256 = b.sha256
		  AND r.owner_type = 'report_attachment'
		  AND r.pruned_at IS NULL
		  AND b.size_bytes >= $1
		  AND r.created_at <= $2
	`, minSizeBytes, cutoff, prunedAt)
	if err != nil {
		return 0, fmt.Errorf("prune oversized report attachments: %w", err)
	}
	return tag.RowsAffected(), nil
}

// UpsertDatasetManifestTx stores an immutable dataset_manifests record idempotently.
func (s *BlobStore) UpsertDatasetManifestTx(ctx context.Context, tx pgx.Tx, rec DatasetManifestRecord) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO dataset_manifests (dataset_digest, manifest_blob_sha256, manifest_json, file_count, total_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (dataset_digest) DO NOTHING
	`, rec.DatasetDigest, rec.ManifestBlobSHA256, rec.ManifestJSON, rec.FileCount, rec.TotalBytes, rec.CreatedAt)
	if err != nil {
		return fmt.Errorf("upsert dataset_manifest: %w", err)
	}
	return nil
}

// GetDatasetManifest retrieves a dataset_manifests record by dataset_digest.
func (s *BlobStore) GetDatasetManifest(ctx context.Context, tx pgx.Tx, datasetDigest string) (DatasetManifestRecord, error) {
	queryRow := s.pool.QueryRow
	if tx != nil {
		queryRow = tx.QueryRow
	}
	var rec DatasetManifestRecord
	err := queryRow(ctx, `
		SELECT dataset_digest, manifest_blob_sha256, manifest_json, file_count, total_bytes, created_at
		FROM dataset_manifests
		WHERE dataset_digest = $1
	`, datasetDigest).Scan(&rec.DatasetDigest, &rec.ManifestBlobSHA256, &rec.ManifestJSON, &rec.FileCount, &rec.TotalBytes, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DatasetManifestRecord{}, ErrNotFound
		}
		return DatasetManifestRecord{}, fmt.Errorf("get dataset_manifest: %w", err)
	}
	return rec, nil
}

// ListAllDatasetManifests returns every dataset_manifests row ordered by created_at ASC (for rebuild-datasets).
func (s *BlobStore) ListAllDatasetManifests(ctx context.Context) ([]DatasetManifestRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT dataset_digest, manifest_blob_sha256, manifest_json, file_count, total_bytes, created_at
		FROM dataset_manifests
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list dataset_manifests: %w", err)
	}
	defer rows.Close()

	var out []DatasetManifestRecord
	for rows.Next() {
		var rec DatasetManifestRecord
		if err := rows.Scan(&rec.DatasetDigest, &rec.ManifestBlobSHA256, &rec.ManifestJSON, &rec.FileCount, &rec.TotalBytes, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan dataset_manifest: %w", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate dataset_manifests: %w", err)
	}
	return out, nil
}

// MarkGCTargets locks a bounded batch and rechecks references in a fresh READ COMMITTED snapshot.
func (s *BlobStore) MarkGCTargets(ctx context.Context, graceCutoff, now time.Time, limit int32) (marked []string, more bool, err error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT b.sha256
		FROM blob_objects b
		WHERE b.status = 'active'
		  AND b.created_at <= $1
		  AND NOT EXISTS (
			SELECT 1 FROM blob_references r
			WHERE r.blob_sha256 = b.sha256
			  AND r.pruned_at IS NULL
			  AND (r.expires_at IS NULL OR r.expires_at > $2)
		  )
		ORDER BY b.created_at, b.sha256
		LIMIT $3
		FOR UPDATE OF b SKIP LOCKED
	`, graceCutoff, now, limit)
	if err != nil {
		return nil, false, fmt.Errorf("lock GC candidates: %w", err)
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, false, fmt.Errorf("lock GC candidates: %w", err)
	}
	if len(locked) == 0 {
		return nil, false, nil
	}

	// A writer can commit a live reference between the first snapshot and row lock.
	// Every reference writer takes the same object lock; this recheck sees that commit.
	markedRows, err := tx.Query(ctx, `
		UPDATE blob_objects b
		SET status = 'deleting'
		WHERE b.sha256 = ANY($1::text[])
		  AND b.status = 'active'
		  AND b.created_at <= $2
		  AND NOT EXISTS (
			SELECT 1 FROM blob_references r
			WHERE r.blob_sha256 = b.sha256
			  AND r.pruned_at IS NULL
			  AND (r.expires_at IS NULL OR r.expires_at > $3)
		  )
		RETURNING b.sha256
	`, locked, graceCutoff, now)
	if err != nil {
		return nil, false, fmt.Errorf("mark locked GC candidates: %w", err)
	}
	marked, err = pgx.CollectRows(markedRows, pgx.RowTo[string])
	if err != nil {
		return nil, false, fmt.Errorf("mark locked GC candidates: %w", err)
	}
	return marked, len(locked) == int(limit), tx.Commit(ctx)
}

func (s *BlobStore) GetLeaseArtifact(ctx context.Context, leaseID, digest string, now time.Time) (BlobObject, error) {
	return scanLeaseArtifact(s.pool.QueryRow(ctx, selectLeaseArtifactSQL, digest, leaseID, now))
}

func (s *BlobStore) GetLeaseArtifactTx(ctx context.Context, tx pgx.Tx, leaseID, digest string, now time.Time) (BlobObject, error) {
	return scanLeaseArtifact(tx.QueryRow(ctx, selectLeaseArtifactSQL, digest, leaseID, now))
}

const selectLeaseArtifactSQL = `
	SELECT b.sha256, b.size_bytes, b.media_type, b.storage_backend, b.status, b.created_at
	FROM blob_objects b
	WHERE b.sha256 = $1
	  AND EXISTS (
		SELECT 1 FROM blob_references r
		WHERE r.blob_sha256 = b.sha256
		  AND r.owner_type = 'lease_upload'
		  AND r.owner_id = $2
		  AND r.visibility = 'hidden'
		  AND r.pruned_at IS NULL
		  AND r.expires_at > $3
	  )`

func scanLeaseArtifact(row pgx.Row) (BlobObject, error) {
	var obj BlobObject
	err := row.Scan(&obj.SHA256, &obj.SizeBytes, &obj.MediaType, &obj.StorageBackend, &obj.Status, &obj.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BlobObject{}, ErrNotFound
	}
	return obj, err
}

// ListIntermediateArtifactSizesTx returns distinct active intermediate_artifact blobs (sha256 -> size_bytes)
// currently registered for evaluationID inside an active transaction.
func (s *BlobStore) ListIntermediateArtifactSizesTx(ctx context.Context, tx pgx.Tx, evaluationID string) (map[string]int64, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT r.blob_sha256, b.size_bytes
		FROM blob_references r
		JOIN blob_objects b ON b.sha256 = r.blob_sha256
		WHERE r.owner_type = 'intermediate_artifact'
		  AND r.owner_id = $1
		  AND r.pruned_at IS NULL
	`, evaluationID)
	if err != nil {
		return nil, fmt.Errorf("list intermediate artifact sizes: %w", err)
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var sha string
		var sz int64
		if err := rows.Scan(&sha, &sz); err != nil {
			return nil, fmt.Errorf("scan intermediate artifact size: %w", err)
		}
		out[sha] = sz
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate intermediate artifact sizes: %w", err)
	}
	return out, nil
}

// SetIntermediateArtifactExpiryTx stamps expires_at onto all non-pruned intermediate_artifact
// references belonging to evaluationID when the Evaluation transitions to any terminal state.
func (s *BlobStore) SetIntermediateArtifactExpiryTx(ctx context.Context, tx pgx.Tx, evaluationID string, expiresAt time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE blob_references
		SET expires_at = $2
		WHERE owner_type = 'intermediate_artifact'
		  AND owner_id = $1
		  AND pruned_at IS NULL
	`, evaluationID, expiresAt.UTC())
	if err != nil {
		return 0, fmt.Errorf("set intermediate artifact expiry: %w", err)
	}
	return tag.RowsAffected(), nil
}

// GetEvaluationReportAttachmentTx verifies that evaluationID already owns an active report_attachment
// reference for digest with the requested visibility (e.g. exported by an upstream ExecuteUnit and
// later cited in Aggregate's Grade Report).
func (s *BlobStore) GetEvaluationReportAttachmentTx(ctx context.Context, tx pgx.Tx, evaluationID, digest, visibility string) (BlobObject, error) {
	return scanLeaseArtifact(tx.QueryRow(ctx, `
		SELECT b.sha256, b.size_bytes, b.media_type, b.storage_backend, b.status, b.created_at
		FROM blob_objects b
		WHERE b.sha256 = $1
		  AND b.status = 'active'
		  AND EXISTS (
			SELECT 1 FROM blob_references r
			WHERE r.blob_sha256 = b.sha256
			  AND r.owner_type = 'report_attachment'
			  AND r.owner_id = $2
			  AND r.visibility = $3
			  AND r.pruned_at IS NULL
		  )
	`, digest, evaluationID, visibility))
}

// ListDeletingObjects returns blob_objects currently in status='deleting' (for GC Phase 2 & crash recovery).
func (s *BlobStore) ListDeletingObjects(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `
		SELECT sha256
		FROM blob_objects
		WHERE status = 'deleting'
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list deleting blob_objects: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			return nil, fmt.Errorf("scan deleting blob_object: %w", err)
		}
		out = append(out, digest)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate deleting blob_objects: %w", err)
	}
	return out, nil
}

// FinalizeDeletingObjectTx completes GC Phase 2 in PostgreSQL after the disk object has been deleted:
// removes expired non-tombstone blob_references (preserving pruned_at tombstones), returns any dataset_digests
// whose manifest blob was swept and removes their dataset_manifests row, and deletes the blob_objects row.
func (s *BlobStore) FinalizeDeletingObjectTx(ctx context.Context, tx pgx.Tx, sha256 string, now time.Time) (removedDatasetDigests []string, err error) {
	// Clean expired non-tombstone references; keep pruned_at tombstones intact.
	if _, err := tx.Exec(ctx, `
		DELETE FROM blob_references
		WHERE blob_sha256 = $1
		  AND pruned_at IS NULL
		  AND expires_at IS NOT NULL
		  AND expires_at <= $2
	`, sha256, now); err != nil {
		return nil, fmt.Errorf("delete expired blob_references: %w", err)
	}

	// Clean any dataset_manifests pointing to this manifest blob.
	dmRows, err := tx.Query(ctx, `
		DELETE FROM dataset_manifests
		WHERE manifest_blob_sha256 = $1
		RETURNING dataset_digest
	`, sha256)
	if err != nil {
		return nil, fmt.Errorf("delete swept dataset_manifests: %w", err)
	}
	for dmRows.Next() {
		var d string
		if err := dmRows.Scan(&d); err != nil {
			dmRows.Close()
			return nil, fmt.Errorf("scan deleted dataset_digest: %w", err)
		}
		removedDatasetDigests = append(removedDatasetDigests, d)
	}
	dmRows.Close()
	if err := dmRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate deleted dataset_manifests: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM blob_objects
		WHERE sha256 = $1 AND status = 'deleting'
	`, sha256); err != nil {
		return nil, fmt.Errorf("delete deleting blob_object: %w", err)
	}
	return removedDatasetDigests, nil
}

func scanBlobReferences(rows pgx.Rows) ([]BlobReference, error) {
	var out []BlobReference
	for rows.Next() {
		var r BlobReference
		if err := rows.Scan(&r.ID, &r.BlobSHA256, &r.OwnerType, &r.OwnerID, &r.Visibility, &r.ExpiresAt, &r.PrunedAt, &r.CreatedAt, &r.UploadScope, &r.UploadName); err != nil {
			return nil, fmt.Errorf("scan blob_reference: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate blob_references: %w", err)
	}
	return out, nil
}
