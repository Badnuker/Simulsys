package blobstore_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func TestGC_OrphanGracePeriod_RetentionPolicies_AndPrunedAtTombstone(t *testing.T) {
	svc, fc, _, _ := newTestBlobService(t, blobstore.DefaultQuotas())
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()

	// 1. Orphan blob (no blob_references at all).
	orphanRes, err := svc.PutBlob(ctx, bytes.NewReader([]byte("orphan-upload-payload")), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("PutBlob orphan: %v", err)
	}

	// 2. Managed blobs covering all retention classes.
	pubDS, err := svc.CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "1.in", Mode: 0o644, Reader: bytes.NewReader([]byte("published-data"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatalf("CreateDataset published: %v", err)
	}
	draftDS, err := svc.CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "1.in", Mode: 0o644, Reader: bytes.NewReader([]byte("draft-only-data"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDraftDataset})
	if err != nil {
		t.Fatalf("CreateDataset draft: %v", err)
	}
	intermRes, err := svc.PutBlobWithReference(ctx, bytes.NewReader([]byte("intermediate-artifact-bytes")), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType: store.BlobOwnerIntermediateArtifact,
		OwnerID:   "eval-1",
	})
	if err != nil {
		t.Fatalf("PutBlob intermediate: %v", err)
	}
	diagRes, err := svc.PutBlobWithReference(ctx, bytes.NewReader([]byte("diagnostic-overflow-bytes")), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType: store.BlobOwnerDiagnosticOverflow,
		OwnerID:   "wu-1",
	})
	if err != nil {
		t.Fatalf("PutBlob diag: %v", err)
	}
	subAttachRes, err := svc.PutBlobWithReference(ctx, bytes.NewReader([]byte("submission-attachment-bytes")), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerSubmissionAttachment,
		OwnerID:    "sub-1",
		Visibility: store.BlobVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("PutBlob submission_attachment: %v", err)
	}
	smallReportRes, err := svc.PutBlobWithReference(ctx, bytes.NewReader([]byte("small-report")), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerReportAttachment,
		OwnerID:    "eval-2",
		Visibility: store.BlobVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("PutBlob small report_attachment: %v", err)
	}
	largeReportRes, err := svc.PutBlobWithReference(ctx, bytes.NewReader(bytes.Repeat([]byte("R"), 500)), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerReportAttachment,
		OwnerID:    "eval-3",
		Visibility: store.BlobVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("PutBlob large report_attachment: %v", err)
	}

	// At +59m59s: orphan is still within 1h grace period -> MUST NOT be deleted.
	fc.Advance(59*time.Minute + 59*time.Second)
	stat, err := gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 59m59s: %v", err)
	}
	if stat.Marked != 0 || stat.DeletedBlobs != 0 {
		t.Fatalf("expected 0 swept inside 1h grace period, got %+v", stat)
	}
	if _, err := svc.CheckBlobStatus(ctx, orphanRes.SHA256); err != nil {
		t.Fatalf("expected orphan alive before 1h grace, got %v", err)
	}

	// At +1h00m01s: orphan exceeds 1h grace -> swept from both disk and DB.
	fc.Advance(2 * time.Second)
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 1h00m01s: %v", err)
	}
	if stat.Marked != 1 || stat.DeletedBlobs != 1 {
		t.Fatalf("expected 1 orphan swept, got %+v", stat)
	}
	if _, err := svc.CheckBlobStatus(ctx, orphanRes.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected orphan DB row deleted, got %v", err)
	}
	if _, err := svc.Backend().Stat(ctx, orphanRes.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected orphan disk file deleted, got %v", err)
	}

	// At +24h01m: intermediate_artifact (24h TTL) expires and is swept; draft (7d) & diag (14d) survive.
	fc.Advance(23*time.Hour + 1*time.Minute)
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 24h: %v", err)
	}
	if stat.DeletedBlobs != 1 {
		t.Fatalf("expected only intermediate_artifact swept at 24h, got %+v", stat)
	}
	if _, err := svc.CheckBlobStatus(ctx, intermRes.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected intermediate_artifact deleted, got %v", err)
	}
	if _, err := svc.CheckBlobStatus(ctx, draftDS.DatasetDigest); err != nil {
		t.Fatalf("expected draft dataset alive before 7d, got %v", err)
	}

	// At +7d01h: draft_dataset (7d TTL) expires and is swept (both manifest + file + datasets view); diag (14d) survives.
	fc.Advance(6*24*time.Hour + time.Hour)
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 7d: %v", err)
	}
	if stat.DeletedBlobs != 2 { // draft manifest + draft file
		t.Fatalf("expected 2 draft dataset blobs swept at 7d, got %+v", stat)
	}
	if _, err := os.Stat(draftDS.DatasetDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired draft dataset view dir removed, stat err=%v", err)
	}
	if _, err := svc.CheckBlobStatus(ctx, diagRes.SHA256); err != nil {
		t.Fatalf("expected diagnostic_overflow alive before 14d, got %v", err)
	}

	// At +14d01h: diagnostic_overflow (14d TTL) expires and is swept.
	fc.Advance(7*24*time.Hour + time.Hour)
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 14d: %v", err)
	}
	if stat.DeletedBlobs != 1 {
		t.Fatalf("expected diagnostic_overflow swept at 14d, got %+v", stat)
	}

	// Even after 180 days: published dataset, submission_attachment, and unpruned report_attachments survive.
	fc.Advance(180 * 24 * time.Hour)
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep at 180d: %v", err)
	}
	if stat.DeletedBlobs != 0 {
		t.Fatalf("expected 0 permanent/long-term blobs swept, got %+v", stat)
	}
	for _, keep := range []string{pubDS.DatasetDigest, pubDS.Manifest.Entries[0].SHA256, subAttachRes.SHA256, smallReportRes.SHA256, largeReportRes.SHA256} {
		if _, err := svc.CheckBlobStatus(ctx, keep); err != nil {
			t.Fatalf("expected permanent/long-term blob %s to survive, got %v", keep, err)
		}
	}

	// Prune oversized report attachments (>= 200 bytes, older than 30 days) -> writes pruned_at tombstone.
	pruned, err := svc.PruneOversizedReportAttachments(ctx, 200, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("PruneOversizedReportAttachments: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 oversized report attachment pruned, got %d", pruned)
	}

	// Next GC sweep deletes the pruned large report blob, preserves small report blob AND preserves the pruned_at tombstone row!
	stat, err = gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep after prune: %v", err)
	}
	if stat.DeletedBlobs != 1 {
		t.Fatalf("expected 1 pruned report attachment blob swept, got %+v", stat)
	}
	if _, err := svc.CheckBlobStatus(ctx, largeReportRes.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected pruned report blob removed, got %v", err)
	}
	if _, err := svc.CheckBlobStatus(ctx, smallReportRes.SHA256); err != nil {
		t.Fatalf("expected small report blob preserved, got %v", err)
	}
	tombstones, err := svc.Store().ListReferencesByOwner(ctx, store.BlobOwnerReportAttachment, "eval-3")
	if err != nil {
		t.Fatalf("ListReferencesByOwner tombstone: %v", err)
	}
	if len(tombstones) != 1 || tombstones[0].PrunedAt == nil {
		t.Fatalf("expected preserved pruned_at tombstone row, got %+v", tombstones)
	}
}

func TestGC_DeletingRaceProtection_AndCrashRecoveryResume(t *testing.T) {
	svc, fc, _, _ := newTestBlobService(t, blobstore.DefaultQuotas())
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()

	payload := []byte("race-sensitive-blob-payload")
	res, err := svc.PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	blobPath, _ := svc.LocalFS().BlobPath(res.SHA256)

	// Advance past 1h grace period and execute ONLY Phase 1 (Mark -> status='deleting').
	fc.Advance(2 * time.Hour)
	marked, err := gc.RunMarkPhase(ctx)
	if err != nil {
		t.Fatalf("RunMarkPhase: %v", err)
	}
	if len(marked) != 1 || marked[0] != res.SHA256 {
		t.Fatalf("expected [%s] marked deleting, got %v", res.SHA256, marked)
	}

	// 1. Concurrent upload/dedup of same sha256 during 'deleting' MUST be rejected with ErrBlobDeleting
	// and MUST NOT overwrite or revive the blob!
	if _, err := svc.PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{}); !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting on concurrent PutBlob during deleting, got %v", err)
	}
	if _, err := svc.CheckBlobStatus(ctx, res.SHA256); !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting on CheckBlobStatus during deleting, got %v", err)
	}
	err = store.WithTx(ctx, svc.Store().Pool(), func(ctx context.Context, tx pgx.Tx) error {
		_, rErr := svc.RegisterReferenceTx(ctx, tx, blobstore.ReferenceSpec{
			BlobSHA256: res.SHA256,
			OwnerType:  store.BlobOwnerSubmissionAttachment,
			OwnerID:    "sub-race",
		})
		return rErr
	})
	if !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting on RegisterReferenceTx during deleting, got %v", err)
	}
	// File is still present on disk before Phase 2 runs (simulating crash right after Phase 1 commit).
	if _, err := os.Stat(blobPath); err != nil {
		t.Fatalf("expected blob still on disk before Phase 2, got %v", err)
	}

	// 2. Crash recovery: a fresh GC instance (simulating Panel restart after crash) automatically
	// resumes 'deleting' rows and completes idempotent disk + DB cleanup!
	gcAfterRestart := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	stat, err := gcAfterRestart.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep after crash recovery: %v", err)
	}
	if stat.DeletedBlobs != 1 {
		t.Fatalf("expected 1 resumed deleting blob swept, got %+v", stat)
	}
	if _, err := os.Stat(blobPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected blob removed from disk after crash recovery, stat err=%v", err)
	}
	if _, err := svc.CheckBlobStatus(ctx, res.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected blob DB row deleted after crash recovery, got %v", err)
	}

	// 3. After cleanup completes, re-uploading the exact same content succeeds cleanly and is readable.
	reupload, err := svc.PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("re-upload after GC cleanup: %v", err)
	}
	if reupload.Deduplicated {
		t.Fatalf("expected fresh upload after GC cleanup (Deduplicated=false)")
	}
	rc, _, _, err := svc.OpenBlob(ctx, reupload.SHA256)
	if err != nil {
		t.Fatalf("OpenBlob after re-upload: %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("re-uploaded content mismatch: got %q", string(got))
	}

	// 4. Crash recovery idempotency when disk file was ALREADY deleted before DB row delete (ENOENT).
	fc.Advance(2 * time.Hour)
	if _, err := gcAfterRestart.RunMarkPhase(ctx); err != nil {
		t.Fatalf("RunMarkPhase #2: %v", err)
	}
	if err := svc.Backend().Delete(ctx, reupload.SHA256); err != nil {
		t.Fatalf("pre-delete disk file: %v", err)
	}
	stat2, err := gcAfterRestart.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep ENOENT recovery: %v", err)
	}
	if stat2.DeletedBlobs != 1 {
		t.Fatalf("expected ENOENT deleting row finalized cleanly, got %+v", stat2)
	}
	if _, err := svc.CheckBlobStatus(ctx, reupload.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected ENOENT blob row deleted, got %v", err)
	}
}

func TestStagingCommit_SameVolumeAtomicRename_AndCrossVolumeEXDEVFallback(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()
	if _, err := migrations.Run(ctx, tdb.Pool, fc); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}

	// 1. Same-volume atomic rename.
	root1 := t.TempDir()
	lfs1, err := blobstore.NewLocalFS(root1, blobstore.WithSealedLocalStaging(true))
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	svc1 := blobstore.NewService(tdb.Pool, lfs1, fc, blobstore.DefaultQuotas())
	nodeStagingDir, err := lfs1.NodeStagingDir("node-1")
	if err != nil {
		t.Fatalf("NodeStagingDir: %v", err)
	}
	if err := os.MkdirAll(nodeStagingDir, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}
	data1 := []byte("staged-artifact-same-volume")
	stagedPath1 := filepath.Join(nodeStagingDir, "out.bin")
	if err := os.WriteFile(stagedPath1, data1, 0o644); err != nil {
		t.Fatalf("write staged file: %v", err)
	}

	res1, err := svc1.CommitStagedBlob(ctx, "node-1", "out.bin", blobstore.PutOptions{
		ExpectedSHA256: sha256Hex(data1),
		ExpectedSize:   int64(len(data1)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, &blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerReportAttachment,
		OwnerID:    "eval-100",
		Visibility: store.BlobVisibilityPublic,
	})
	if err != nil {
		t.Fatalf("CommitStagedBlob same-volume: %v", err)
	}
	if res1.FellBackToCopy {
		t.Fatalf("expected atomic rename without copy fallback")
	}
	if _, err := os.Stat(stagedPath1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged source file moved out of staging/")
	}

	// 2. Simulated cross-volume EXDEV -> automatic verified streaming copy fallback!
	root2 := t.TempDir()
	lfs2, err := blobstore.NewLocalFS(root2, blobstore.WithSealedLocalStaging(true), blobstore.WithRenameFunc(func(oldpath, newpath string) error {
		// Fail the source-to-quarantine move with EXDEV, not Panel's CAS promotion.
		if filepath.Dir(oldpath) == filepath.Join(root2, "staging", "node-2") {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
		}
		return os.Rename(oldpath, newpath)
	}))
	if err != nil {
		t.Fatalf("NewLocalFS #2: %v", err)
	}
	svc2 := blobstore.NewService(tdb.Pool, lfs2, fc, blobstore.DefaultQuotas())
	nodeStagingDir2, _ := lfs2.NodeStagingDir("node-2")
	_ = os.MkdirAll(nodeStagingDir2, 0o755)
	data2 := []byte("staged-artifact-cross-volume-exdev")
	stagedPath2 := filepath.Join(nodeStagingDir2, "wave.vcd")
	_ = os.WriteFile(stagedPath2, data2, 0o644)

	res2, err := svc2.CommitStagedBlob(ctx, "node-2", "wave.vcd", blobstore.PutOptions{
		ExpectedSHA256: sha256Hex(data2),
		ExpectedSize:   int64(len(data2)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil)
	if err != nil {
		t.Fatalf("CommitStagedBlob EXDEV fallback: %v", err)
	}
	if !res2.FellBackToCopy {
		t.Fatalf("expected EXDEV to trigger streaming copy fallback")
	}
	if _, err := os.Stat(stagedPath2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged source file removed after cross-volume copy")
	}
	rc, _, _, err := svc2.OpenBlob(ctx, res2.SHA256)
	if err != nil {
		t.Fatalf("OpenBlob after EXDEV fallback: %v", err)
	}
	got2, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got2, data2) {
		t.Fatalf("cross-volume copied content mismatch: got %q", string(got2))
	}
}
