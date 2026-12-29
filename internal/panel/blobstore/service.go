package blobstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

const leaseUploadTTL = 15 * time.Minute

var ErrInactiveUploadLease = errors.New("artifact upload lease is not active")

// LeaseUpload identifies the dispatched Work Unit that owns bytes prior to publication.
type LeaseUpload struct {
	WorkUnitID, LeaseID, NodeID uuid.UUID
	Active                      func() bool
}

func (l LeaseUpload) reference(now time.Time) ReferenceSpec {
	expires := now.Add(leaseUploadTTL)
	return ReferenceSpec{
		OwnerType: store.BlobOwnerLeaseUpload, OwnerID: l.LeaseID.String(),
		Visibility: store.BlobVisibilityHidden, ExpiresAt: &expires,
	}
}

// Quotas defines enforced storage size and file count limits.
type Quotas struct {
	MaxDatasetFiles                int
	MaxDatasetTotalBytes           int64
	MaxSubmissionAttachment        int64
	MaxSubmissionAttachments       int
	MaxSubmissionTotal             int64
	MaxReportAttachment            int64
	MaxIntermediateArtifact        int64
	MaxEvaluationIntermediateTotal int64
}

// DefaultQuotas returns the standard storage quotas.
func DefaultQuotas() Quotas {
	return Quotas{
		MaxDatasetFiles:                DefaultMaxDatasetFiles,
		MaxDatasetTotalBytes:           DefaultMaxDatasetTotalBytes,
		MaxSubmissionAttachment:        DefaultMaxSubmissionAttach,
		MaxSubmissionAttachments:       5,
		MaxSubmissionTotal:             DefaultMaxSubmissionAttach,
		MaxReportAttachment:            DefaultMaxReportAttach,
		MaxIntermediateArtifact:        DefaultMaxIntermediateArtifact,
		MaxEvaluationIntermediateTotal: DefaultMaxEvaluationIntermediateTotal,
	}
}

// ReferenceSpec describes a blob_references entry to register atomically with a blob write or business tx.
type ReferenceSpec struct {
	UploadScope string
	UploadName  string
	BlobSHA256  string
	OwnerType   string
	OwnerID     string
	Visibility  string
	ExpiresAt   *time.Time // nil uses DefaultExpiresAt(OwnerType, now) unless Permanent=true
	Permanent   bool       // explicitly force expires_at = NULL
}

// StoredBlobResult is returned after uploading or committing a blob through Service.
type StoredBlobResult struct {
	SHA256         string
	SizeBytes      int64
	MediaType      string
	Deduplicated   bool
	FellBackToCopy bool
	ReferenceID    string
}

// DefaultExpiresAt computes the standard retention policy expiration timestamp for ownerType.
// Returns nil for permanent/long-term retention classes.
func DefaultExpiresAt(ownerType string, now time.Time) *time.Time {
	switch ownerType {
	case store.BlobOwnerDraftDataset, store.BlobOwnerDraftImage:
		t := now.UTC().Add(DefaultDraftDatasetTTL)
		return &t
	case store.BlobOwnerDiagnosticOverflow:
		t := now.UTC().Add(DefaultDiagnosticOverflowTTL)
		return &t
	case store.BlobOwnerIntermediateArtifact:
		t := now.UTC().Add(DefaultIntermediateArtifactTTL)
		return &t
	case store.BlobOwnerDatasetManifest,
		store.BlobOwnerSubmissionAttachment,
		store.BlobOwnerReportAttachment,
		store.BlobOwnerReportOverflow,
		store.BlobOwnerPluginAsset:
		return nil
	default:
		return nil
	}
}

// Service coordinates BlobStore (LocalFS) with PostgreSQL blob_objects, blob_references,
// and dataset_manifests under strict row-level concurrency exclusion with two-phase GC.
type Service struct {
	pool    *pgxpool.Pool
	dbStore *store.BlobStore
	backend BlobStore
	localFS *LocalFS
	clk     clock.Clock
	quotas  Quotas
}

// NewService creates a blobstore Service backed by PostgreSQL and a BlobStore implementation.
func NewService(pool *pgxpool.Pool, backend BlobStore, clk clock.Clock, quotas Quotas) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	if quotas.MaxDatasetFiles <= 0 {
		quotas.MaxDatasetFiles = DefaultMaxDatasetFiles
	}
	if quotas.MaxDatasetTotalBytes <= 0 {
		quotas.MaxDatasetTotalBytes = DefaultMaxDatasetTotalBytes
	}
	if quotas.MaxSubmissionAttachment <= 0 {
		quotas.MaxSubmissionAttachment = DefaultMaxSubmissionAttach
	}
	if quotas.MaxSubmissionAttachments <= 0 {
		quotas.MaxSubmissionAttachments = DefaultQuotas().MaxSubmissionAttachments
	}
	if quotas.MaxSubmissionTotal <= 0 {
		quotas.MaxSubmissionTotal = quotas.MaxSubmissionAttachment
	}
	if quotas.MaxReportAttachment <= 0 {
		quotas.MaxReportAttachment = DefaultMaxReportAttach
	}
	if quotas.MaxIntermediateArtifact <= 0 {
		quotas.MaxIntermediateArtifact = DefaultMaxIntermediateArtifact
	}
	if quotas.MaxEvaluationIntermediateTotal <= 0 {
		quotas.MaxEvaluationIntermediateTotal = DefaultMaxEvaluationIntermediateTotal
	}
	lfs, _ := backend.(*LocalFS)
	return &Service{
		pool:    pool,
		dbStore: store.NewBlobStore(pool),
		backend: backend,
		localFS: lfs,
		clk:     clk,
		quotas:  quotas,
	}
}

func (s *Service) Backend() BlobStore { return s.backend }
func (s *Service) LocalFS() *LocalFS  { return s.localFS }
func (s *Service) Clock() clock.Clock { return s.clk }
func (s *Service) Quotas() Quotas     { return s.quotas }

// ListReferencesByOwner returns all blob_references rows for (ownerType, ownerID).
func (s *Service) ListReferencesByOwner(ctx context.Context, ownerType, ownerID string) ([]store.BlobReference, error) {
	return s.dbStore.ListReferencesByOwner(ctx, ownerType, ownerID)
}

// DeleteReferencesByOwnerTx removes all blob_references rows owned by (ownerType, ownerID) inside tx.
func (s *Service) DeleteReferencesByOwnerTx(ctx context.Context, tx pgx.Tx, ownerType, ownerID string) (int64, error) {
	return s.dbStore.DeleteReferencesByOwnerTx(ctx, tx, ownerType, ownerID)
}

// StageStream streams r into a verified temporary file without opening a DB transaction.
// Callers must always invoke Cleanup() on the returned StagedTemp.
func (s *Service) StageStream(ctx context.Context, r io.Reader, opts PutOptions) (*StagedTemp, error) {
	return s.backend.StageStream(ctx, r, opts)
}

// StagedBlobSpec pairs a pre-staged CAS temp file with its MIME media type for batch transactional commit.
type StagedBlobSpec struct {
	Temp      *StagedTemp
	MediaType string
}

// CommitStagedBlobsWithOwnerTx promotes all unique staged blobs into CAS and registers synchronous
// blob_references for (ownerType, ownerID) inside tx, acquiring row-level FOR UPDATE locks in
// lexicographical digest order to prevent deadlocks with GC Phase 1 and concurrent uploads.
func (s *Service) CommitStagedBlobsWithOwnerTx(ctx context.Context, tx pgx.Tx, items []StagedBlobSpec, ownerType, ownerID, visibility string, permanent bool) error {
	if len(items) == 0 {
		return nil
	}
	uniqueTemps := make(map[string]*StagedTemp, len(items))
	uniqueMedia := make(map[string]string, len(items))
	for _, it := range items {
		if it.Temp == nil {
			continue
		}
		if _, exists := uniqueTemps[it.Temp.SHA256]; !exists {
			uniqueTemps[it.Temp.SHA256] = it.Temp
			uniqueMedia[it.Temp.SHA256] = normalizeMediaType(it.MediaType)
		}
	}
	sortedDigests := make([]string, 0, len(uniqueTemps))
	for d := range uniqueTemps {
		sortedDigests = append(sortedDigests, d)
	}
	sort.Strings(sortedDigests)

	now := s.clk.Now().UTC()
	for _, digest := range sortedDigests {
		tmp := uniqueTemps[digest]
		_, promote, err := s.lockOrInsertBlobTx(ctx, tx, digest, tmp.SizeBytes, uniqueMedia[digest], now)
		if err != nil {
			return err
		}
		if promote {
			if _, err := s.backend.PromoteTemp(ctx, tmp); err != nil {
				return err
			}
		}
		if _, err := s.insertRefLockedTx(ctx, tx, ReferenceSpec{
			BlobSHA256: digest,
			OwnerType:  ownerType,
			OwnerID:    ownerID,
			Visibility: visibility,
			Permanent:  permanent,
		}, now); err != nil {
			return err
		}
	}
	return nil
}

// ExpireEvaluationIntermediatesTx stamps the 24-hour intermediate artifact TTL onto every
// non-pruned intermediate_artifact reference owned by evaluationID inside a terminal transaction.
func (s *Service) ExpireEvaluationIntermediatesTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, finishedAt time.Time) (int64, error) {
	expiresAt := finishedAt.UTC().Add(DefaultIntermediateArtifactTTL)
	return s.dbStore.SetIntermediateArtifactExpiryTx(ctx, tx, evaluationID.String(), expiresAt)
}

// HasLiveUserUpload reports whether userID currently owns a live submission_attachment upload for digest.
func (s *Service) HasLiveUserUpload(ctx context.Context, userID uuid.UUID, digest string, now time.Time) (bool, error) {
	norm, err := NormalizeSHA256(digest)
	if err != nil {
		return false, err
	}
	return s.dbStore.HasLiveUpload(ctx, nil, userID.String(), norm, now.UTC(), nil)
}

// HasVisibleSubmissionArtifact checks whether digest is an active, visible artifact belonging
// to submissionID or one of its evaluations (and diagnostic_overflow work-unit artifacts when allowDiagnostic is true).
func (s *Service) HasVisibleSubmissionArtifact(ctx context.Context, submissionID uuid.UUID, digest, memberID string, now time.Time, privileged, afterClose, allowDiagnostic bool) (bool, error) {
	norm, err := NormalizeSHA256(digest)
	if err != nil {
		return false, nil
	}
	return s.dbStore.HasVisibleSubmissionArtifact(ctx, submissionID, norm, memberID, now.UTC(), privileged, afterClose, allowDiagnostic)
}

// IsReportOverflow reports whether digest is referenced as an internal report_overflow blob.
func (s *Service) IsReportOverflow(ctx context.Context, digest string) (bool, error) {
	norm, err := NormalizeSHA256(digest)
	if err != nil {
		return false, err
	}
	return s.dbStore.HasActiveReportOverflowRef(ctx, norm)
}

// CheckLeaseArtifactStatus checks whether leaseID already holds an active lease_upload for digest.
// Returns ErrBlobDeleting if GC has marked digest for deletion (so callers can return 409 Retry-After),
// or ErrNotFound if no active lease_upload exists.
func (s *Service) CheckLeaseArtifactStatus(ctx context.Context, leaseID, digest string) (store.BlobObject, error) {
	norm, err := NormalizeSHA256(digest)
	if err != nil {
		return store.BlobObject{}, err
	}
	obj, err := s.dbStore.GetLeaseArtifact(ctx, leaseID, norm, s.clk.Now().UTC())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if _, statusErr := s.CheckBlobStatus(ctx, norm); errors.Is(statusErr, ErrBlobDeleting) {
				return store.BlobObject{}, ErrBlobDeleting
			}
			return store.BlobObject{}, ErrNotFound
		}
		return store.BlobObject{}, err
	}
	if obj.Status == store.BlobStatusDeleting {
		return store.BlobObject{}, ErrBlobDeleting
	}
	if obj.Status != store.BlobStatusActive {
		return store.BlobObject{}, ErrNotFound
	}
	return obj, nil
}

// CheckReady verifies backend storage readability/writability.
func (s *Service) CheckReady(ctx context.Context) error {
	return s.backend.CheckReady(ctx)
}

// CheckBlobStatus inspects a blob's DB state for dedup / HEAD checks.
// Returns ErrNotFound if absent, ErrBlobDeleting if status=='deleting'.
func (s *Service) CheckBlobStatus(ctx context.Context, sha256 string) (store.BlobObject, error) {
	norm, err := NormalizeSHA256(sha256)
	if err != nil {
		return store.BlobObject{}, err
	}
	obj, err := s.dbStore.GetObject(ctx, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.BlobObject{}, ErrNotFound
		}
		return store.BlobObject{}, err
	}
	if obj.Status == store.BlobStatusDeleting {
		return store.BlobObject{}, ErrBlobDeleting
	}
	return obj, nil
}

// OpenBlob opens an active blob for streaming/Range reads.
// Returns ErrBlobDeleting if the blob is currently being deleted by GC.
func (s *Service) OpenBlob(ctx context.Context, sha256 string) (ReadSeekCloser, store.BlobObject, ObjectInfo, error) {
	obj, err := s.CheckBlobStatus(ctx, sha256)
	if err != nil {
		return nil, store.BlobObject{}, ObjectInfo{}, err
	}
	rc, info, err := s.backend.Open(ctx, obj.SHA256)
	if err != nil {
		return nil, store.BlobObject{}, ObjectInfo{}, err
	}
	return rc, obj, info, nil
}

// PutBlob streams a blob into storage with SHA-256/length/quota verification and deduplication.
// It strictly respects two-phase GC: if the same sha256 is in status='deleting', it returns
// ErrBlobDeleting without touching the target blob path.
func (s *Service) PutBlob(ctx context.Context, r io.Reader, opts PutOptions) (StoredBlobResult, error) {
	return s.putBlobInternal(ctx, r, opts, nil, nil)
}

// PutBlobWithReference streams a blob and registers a blob_references row atomically in the same DB transaction.
func (s *Service) PutBlobWithReference(ctx context.Context, r io.Reader, opts PutOptions, ref ReferenceSpec) (StoredBlobResult, error) {
	return s.putBlobInternal(ctx, r, opts, &ref, nil)
}

// PutStagedWithReference commits a verified upload after format inspection.
func (s *Service) PutStagedWithReference(ctx context.Context, staged *StagedTemp, media string, ref ReferenceSpec) (StoredBlobResult, error) {
	return s.persistPreparedBlob(ctx, staged, media, &ref, nil)
}

// PutLeaseArtifact stages the full request before taking the lease's row lock.
func (s *Service) PutLeaseArtifact(ctx context.Context, r io.Reader, opts PutOptions, lease LeaseUpload) (StoredBlobResult, error) {
	return s.putBlobInternal(ctx, r, opts, nil, &lease)
}

// PutBlobWithReferenceTx makes a server-owned artifact and its reference part of a business transaction.
func (s *Service) PutBlobWithReferenceTx(ctx context.Context, tx pgx.Tx, r io.Reader, opts PutOptions, ref ReferenceSpec) (StoredBlobResult, error) {
	staged, err := s.backend.StageStream(ctx, r, opts)
	if err != nil {
		return StoredBlobResult{}, err
	}
	defer staged.Cleanup()
	return s.promoteBlobTx(ctx, tx, staged, normalizeMediaType(opts.MediaType), &ref, nil, s.clk.Now().UTC())
}

func (s *Service) putBlobInternal(ctx context.Context, r io.Reader, opts PutOptions, refSpec *ReferenceSpec, lease *LeaseUpload) (StoredBlobResult, error) {
	// 1. Stream & verify into temp file first — never touch blobs/<aa>/<bb>/<sha256> before locking DB!
	staged, err := s.backend.StageStream(ctx, r, opts)
	if err != nil {
		return StoredBlobResult{}, err
	}
	defer staged.Cleanup()
	return s.persistPreparedBlob(ctx, staged, opts.MediaType, refSpec, lease)
}

func (s *Service) persistPreparedBlob(ctx context.Context, staged *StagedTemp, media string, refSpec *ReferenceSpec, lease *LeaseUpload) (result StoredBlobResult, err error) {
	now := s.clk.Now().UTC()
	mediaType := normalizeMediaType(media)

	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if lease != nil {
			err := store.LockArtifactUploadLeaseTx(ctx, tx, lease.WorkUnitID, lease.NodeID, lease.LeaseID)
			if errors.Is(err, store.ErrNotFound) {
				return ErrInactiveUploadLease
			}
			if err != nil {
				return err
			}
			ref := lease.reference(now)
			refSpec = &ref
		}
		result, err = s.promoteBlobTx(ctx, tx, staged, mediaType, refSpec, lease, now)
		return err
	})
	if err != nil {
		return StoredBlobResult{}, err
	}
	return result, nil
}

func (s *Service) promoteBlobTx(ctx context.Context, tx pgx.Tx, staged *StagedTemp, mediaType string, refSpec *ReferenceSpec, lease *LeaseUpload, now time.Time) (StoredBlobResult, error) {
	dedup, promote, err := s.lockOrInsertBlobTx(ctx, tx, staged.SHA256, staged.SizeBytes, mediaType, now)
	if err != nil {
		return StoredBlobResult{}, err
	}
	// Recheck the live control-plane binding after waiting for the CAS row lock.
	// The Work Unit's row stays locked until this transaction commits.
	if lease != nil && !lease.Active() {
		return StoredBlobResult{}, ErrInactiveUploadLease
	}
	if promote {
		if _, err := s.backend.PromoteTemp(ctx, staged); err != nil {
			return StoredBlobResult{}, err
		}
	}
	result := StoredBlobResult{
		SHA256: staged.SHA256, SizeBytes: staged.SizeBytes, MediaType: mediaType, Deduplicated: dedup,
	}
	if refSpec != nil {
		spec := *refSpec
		spec.BlobSHA256 = staged.SHA256
		rec, err := s.insertRefLockedTx(ctx, tx, spec, now)
		if err != nil {
			return StoredBlobResult{}, err
		}
		result.ReferenceID = rec.ID.String()
	}
	return result, nil
}

// CommitStagedBlob verifies local staging and commits the Panel-owned result under CAS/GC exclusion.
func (s *Service) CommitStagedBlob(ctx context.Context, nodeID, relPath string, opts PutOptions, refSpec *ReferenceSpec) (StoredBlobResult, error) {
	return s.commitStagedBlob(ctx, nodeID, relPath, opts, refSpec, nil)
}

// CommitStagedLeaseArtifact makes LocalFS staging and HTTP PUT use the same lease provenance.
func (s *Service) CommitStagedLeaseArtifact(ctx context.Context, relPath string, opts PutOptions, lease LeaseUpload) (StoredBlobResult, error) {
	return s.commitStagedBlob(ctx, lease.NodeID.String(), relPath, opts, nil, &lease)
}

func (s *Service) commitStagedBlob(ctx context.Context, nodeID, relPath string, opts PutOptions, refSpec *ReferenceSpec, lease *LeaseUpload) (StoredBlobResult, error) {
	if s.localFS == nil {
		return StoredBlobResult{}, errors.New("staging commit is only supported on LocalFS backend")
	}
	staged, copied, finish, err := s.localFS.prepareStagedBlob(ctx, nodeID, relPath, opts)
	if err != nil {
		return StoredBlobResult{}, err
	}
	committed := false
	defer staged.Cleanup()
	defer func() { finish(committed) }()
	result, err := s.persistPreparedBlob(ctx, staged, opts.MediaType, refSpec, lease)
	if err != nil {
		return StoredBlobResult{}, err
	}
	committed = true
	result.FellBackToCopy = copied
	return result, nil
}

// RegisterReferenceTx synchronously registers a blob_references entry inside a caller's DB transaction.
// It acquires FOR UPDATE on blob_objects(sha256) to guarantee mutual exclusion with GC Phase 1.
// Returns ErrNotFound if blob does not exist, or ErrBlobDeleting if GC has marked it for deletion.
func (s *Service) RegisterReferenceTx(ctx context.Context, tx pgx.Tx, spec ReferenceSpec) (store.BlobReference, error) {
	norm, err := NormalizeSHA256(spec.BlobSHA256)
	if err != nil {
		return store.BlobReference{}, err
	}
	obj, err := s.dbStore.LockObjectForUpdateTx(ctx, tx, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.BlobReference{}, ErrNotFound
		}
		return store.BlobReference{}, err
	}
	if obj.Status == store.BlobStatusDeleting {
		return store.BlobReference{}, ErrBlobDeleting
	}
	spec.BlobSHA256 = norm
	return s.insertRefLockedTx(ctx, tx, spec, s.clk.Now().UTC())
}

// PruneOversizedReportAttachments marks report_attachment references exceeding minSizeBytes and
// older than olderThan with pruned_at tombstones so GC can reclaim the underlying blobs while
// preserving grades, report summaries, and tombstone audit records.
func (s *Service) PruneOversizedReportAttachments(ctx context.Context, minSizeBytes int64, olderThan time.Duration) (int64, error) {
	if minSizeBytes < 0 {
		minSizeBytes = 0
	}
	if olderThan < 0 {
		olderThan = 0
	}
	now := s.clk.Now().UTC()
	cutoff := now.Add(-olderThan)
	return s.dbStore.PruneOversizedReportAttachments(ctx, minSizeBytes, cutoff, now)
}

// lockOrInsertBlobTx enforces strict mutual exclusion with GC deleting rows.
// Returns deduplicated=true if an active row already existed, or promote=true if a brand-new row was inserted.
func (s *Service) lockOrInsertBlobTx(ctx context.Context, tx pgx.Tx, digest string, sizeBytes int64, mediaType string, now time.Time) (deduplicated bool, promote bool, err error) {
	obj, err := s.dbStore.LockObjectForUpdateTx(ctx, tx, digest)
	if err == nil {
		if obj.Status == store.BlobStatusDeleting {
			return false, false, ErrBlobDeleting
		}
		if obj.SizeBytes != sizeBytes {
			return false, false, fmt.Errorf("%w: active blob %s has size %d, upload has %d", ErrSizeMismatch, digest, obj.SizeBytes, sizeBytes)
		}
		if err := s.dbStore.TouchObjectCreatedAtTx(ctx, tx, digest, now); err != nil {
			return false, false, err
		}
		return true, false, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false, false, err
	}

	inserted, err := s.dbStore.InsertObjectIfAbsentTx(ctx, tx, store.BlobObject{
		SHA256:         digest,
		SizeBytes:      sizeBytes,
		MediaType:      mediaType,
		StorageBackend: s.backend.BackendName(),
		Status:         store.BlobStatusActive,
		CreatedAt:      now,
	})
	if err != nil {
		return false, false, err
	}
	if !inserted {
		// Another concurrent transaction inserted the row between our SELECT and INSERT.
		obj, err = s.dbStore.LockObjectForUpdateTx(ctx, tx, digest)
		if err != nil {
			return false, false, err
		}
		if obj.Status == store.BlobStatusDeleting {
			return false, false, ErrBlobDeleting
		}
		if err := s.dbStore.TouchObjectCreatedAtTx(ctx, tx, digest, now); err != nil {
			return false, false, err
		}
		return true, false, nil
	}
	return false, true, nil
}

func (s *Service) insertRefLockedTx(ctx context.Context, tx pgx.Tx, spec ReferenceSpec, now time.Time) (store.BlobReference, error) {
	ownerType := strings.TrimSpace(spec.OwnerType)
	if ownerType == "" {
		return store.BlobReference{}, errors.New("blob reference owner_type is required")
	}
	ownerID := strings.TrimSpace(spec.OwnerID)
	if ownerID == "" {
		return store.BlobReference{}, errors.New("blob reference owner_id is required")
	}
	vis := strings.TrimSpace(spec.Visibility)
	if vis == "" {
		vis = store.BlobVisibilityHidden
	}
	var expiresAt *time.Time
	if !spec.Permanent {
		if spec.ExpiresAt != nil {
			t := spec.ExpiresAt.UTC()
			expiresAt = &t
		} else {
			expiresAt = DefaultExpiresAt(ownerType, now)
		}
	}
	rec := store.BlobReference{
		UploadScope: spec.UploadScope, UploadName: spec.UploadName,
		ID:         uuidv7.NewAt(now),
		BlobSHA256: spec.BlobSHA256,
		OwnerType:  ownerType,
		OwnerID:    ownerID,
		Visibility: vis,
		ExpiresAt:  expiresAt,
		CreatedAt:  now,
	}
	if err := s.dbStore.InsertReferenceTx(ctx, tx, rec); err != nil {
		return store.BlobReference{}, err
	}
	return rec, nil
}

func normalizeMediaType(mt string) string {
	s := strings.TrimSpace(mt)
	if s == "" {
		return "application/octet-stream"
	}
	return s
}
