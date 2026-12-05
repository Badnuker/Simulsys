package blobstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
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

	// 1. Same-volume atomic rename (default config, no opt-in toggle required).
	root1 := t.TempDir()
	lfs1, err := blobstore.NewLocalFS(root1)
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

	// 1b. Hardlinked staged file (nlink > 1) MUST fall back to verified copy into a fresh Panel-owned file
	// so mutating the remaining hardlink cannot tamper with CAS bytes.
	hardlinkData := []byte("staged-artifact-hardlinked-nlink-2")
	hardlinkAlias := filepath.Join(nodeStagingDir, "alias.bin")
	hardlinkStaged := filepath.Join(nodeStagingDir, "linked.bin")
	if err := os.WriteFile(hardlinkAlias, hardlinkData, 0o644); err != nil {
		t.Fatalf("write hardlink alias: %v", err)
	}
	if err := os.Link(hardlinkAlias, hardlinkStaged); err != nil {
		t.Fatalf("create hardlink: %v", err)
	}
	resHard, err := svc1.CommitStagedBlob(ctx, "node-1", "linked.bin", blobstore.PutOptions{
		ExpectedSHA256: sha256Hex(hardlinkData),
		ExpectedSize:   int64(len(hardlinkData)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil)
	if err != nil {
		t.Fatalf("CommitStagedBlob hardlinked file: %v", err)
	}
	if !resHard.FellBackToCopy {
		t.Fatalf("expected nlink > 1 hardlinked file to fall back to copy (FellBackToCopy=true)")
	}
	if err := os.WriteFile(hardlinkAlias, []byte("TAMPERED-AFTER-COMMIT-XXXXXXXXXXXX"), 0o644); err != nil {
		t.Fatalf("mutate hardlink alias: %v", err)
	}
	rcHard, _, _, err := svc1.OpenBlob(ctx, resHard.SHA256)
	if err != nil {
		t.Fatalf("OpenBlob after hardlink mutation: %v", err)
	}
	gotHard, _ := io.ReadAll(rcHard)
	rcHard.Close()
	if !bytes.Equal(gotHard, hardlinkData) {
		t.Fatalf("CAS blob was corrupted through hardlink alias: got %q, want %q", string(gotHard), string(hardlinkData))
	}

	// 2. Simulated cross-volume EXDEV -> automatic verified streaming copy fallback!
	root2 := t.TempDir()
	lfs2, err := blobstore.NewLocalFS(root2, blobstore.WithRenameFunc(func(oldpath, newpath string) error {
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

func TestStagingCommit_PreservesSourceOnRetryableDeletingError_SameVolumeAndHardlink(t *testing.T) {
	svc, fc, _, _ := newTestBlobService(t, blobstore.DefaultQuotas())
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()

	nodeStagingDir, err := svc.LocalFS().NodeStagingDir("node-retry")
	if err != nil {
		t.Fatalf("NodeStagingDir: %v", err)
	}
	if err := os.MkdirAll(nodeStagingDir, 0o755); err != nil {
		t.Fatalf("mkdir staging: %v", err)
	}

	// 1. Same-volume (nlink == 1): seed an orphan blob with identical content and mark it 'deleting'.
	payload1 := []byte("staged-retry-same-volume-payload")
	sha1 := sha256Hex(payload1)
	if _, err := svc.PutBlob(ctx, bytes.NewReader(payload1), blobstore.PutOptions{}); err != nil {
		t.Fatalf("seed blob 1: %v", err)
	}
	// 2. Hardlink (nlink > 1): seed a second orphan blob and mark it 'deleting'.
	payload2 := []byte("staged-retry-hardlink-nlink-2-payload")
	sha2 := sha256Hex(payload2)
	if _, err := svc.PutBlob(ctx, bytes.NewReader(payload2), blobstore.PutOptions{}); err != nil {
		t.Fatalf("seed blob 2: %v", err)
	}

	fc.Advance(2 * time.Hour)
	marked, err := gc.RunMarkPhase(ctx)
	if err != nil {
		t.Fatalf("RunMarkPhase: %v", err)
	}
	if len(marked) != 2 {
		t.Fatalf("expected 2 blobs marked deleting, got %v", marked)
	}

	// Stage both files in node staging directory.
	staged1 := filepath.Join(nodeStagingDir, "retry-same.bin")
	if err := os.WriteFile(staged1, payload1, 0o644); err != nil {
		t.Fatalf("write staged1: %v", err)
	}
	alias2 := filepath.Join(nodeStagingDir, "retry-alias.bin")
	staged2 := filepath.Join(nodeStagingDir, "retry-linked.bin")
	if err := os.WriteFile(alias2, payload2, 0o644); err != nil {
		t.Fatalf("write alias2: %v", err)
	}
	if err := os.Link(alias2, staged2); err != nil {
		t.Fatalf("link staged2: %v", err)
	}

	// Attempting CommitStagedBlob while digest is 'deleting' MUST return ErrBlobDeleting AND preserve the staged source!
	if _, err := svc.CommitStagedBlob(ctx, "node-retry", "retry-same.bin", blobstore.PutOptions{
		ExpectedSHA256: sha1,
		ExpectedSize:   int64(len(payload1)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil); !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting for same-volume staging commit, got %v", err)
	}
	if _, err := os.Stat(staged1); err != nil {
		t.Fatalf("same-volume staged source was lost after retryable ErrBlobDeleting: %v", err)
	}

	if _, err := svc.CommitStagedBlob(ctx, "node-retry", "retry-linked.bin", blobstore.PutOptions{
		ExpectedSHA256: sha2,
		ExpectedSize:   int64(len(payload2)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil); !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting for hardlink staging commit, got %v", err)
	}
	if _, err := os.Stat(staged2); err != nil {
		t.Fatalf("hardlink staged source was lost after retryable ErrBlobDeleting: %v", err)
	}

	// Complete GC sweep so both 'deleting' rows are finalized and removed.
	stat, err := gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep: %v", err)
	}
	if stat.DeletedBlobs != 2 {
		t.Fatalf("expected 2 deleting blobs swept, got %+v", stat)
	}

	// Retry CommitStagedBlob with the EXACT same staged_path -> both MUST now succeed!
	res1, err := svc.CommitStagedBlob(ctx, "node-retry", "retry-same.bin", blobstore.PutOptions{
		ExpectedSHA256: sha1,
		ExpectedSize:   int64(len(payload1)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil)
	if err != nil {
		t.Fatalf("retry CommitStagedBlob same-volume: %v", err)
	}
	if res1.FellBackToCopy {
		t.Fatalf("expected same-volume retry to stay zero-copy (FellBackToCopy=false)")
	}
	if res1.SHA256 != sha1 {
		t.Fatalf("got sha256 %s, want %s", res1.SHA256, sha1)
	}
	if _, err := os.Stat(staged1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged1 removed after successful retry, stat err=%v", err)
	}
	rc1, _, _, err := svc.OpenBlob(ctx, sha1)
	if err != nil {
		t.Fatalf("OpenBlob sha1: %v", err)
	}
	got1, _ := io.ReadAll(rc1)
	rc1.Close()
	if !bytes.Equal(got1, payload1) {
		t.Fatalf("blob1 content mismatch: got %q, want %q", string(got1), string(payload1))
	}

	res2, err := svc.CommitStagedBlob(ctx, "node-retry", "retry-linked.bin", blobstore.PutOptions{
		ExpectedSHA256: sha2,
		ExpectedSize:   int64(len(payload2)),
		MaxSize:        blobstore.DefaultMaxReportAttach,
	}, nil)
	if err != nil {
		t.Fatalf("retry CommitStagedBlob hardlink: %v", err)
	}
	if !res2.FellBackToCopy {
		t.Fatalf("expected hardlink retry to use copy fallback (FellBackToCopy=true)")
	}
	if _, err := os.Stat(staged2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged2 removed after successful retry, stat err=%v", err)
	}
	rc2, _, _, err := svc.OpenBlob(ctx, sha2)
	if err != nil {
		t.Fatalf("OpenBlob sha2: %v", err)
	}
	got2, _ := io.ReadAll(rc2)
	rc2.Close()
	if !bytes.Equal(got2, payload2) {
		t.Fatalf("blob2 content mismatch: got %q, want %q", string(got2), string(payload2))
	}
}

func TestGC_ReadCommittedConcurrentRegisterReferencePreventsDeletion(t *testing.T) {
	svc, fc, _, _ := newTestBlobService(t, blobstore.DefaultQuotas())
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()

	// 1. Deterministic two-connection Read Committed test:
	// Conn 1 selects the old orphan as a GC candidate BEFORE Conn 2 commits a new reference via RegisterReferenceTx.
	// Conn 1 then executes the Read Committed lock + recheck phase: it MUST see Conn 2's committed reference
	// and MUST NOT mark the blob deleting or delete its disk file.
	orphanPayload := []byte("read-committed-race-protected-blob")
	orphanRes, err := svc.PutBlob(ctx, bytes.NewReader(orphanPayload), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("PutBlob orphan: %v", err)
	}
	fc.Advance(2 * time.Hour)
	now := fc.Now().UTC()
	graceCutoff := now.Add(-blobstore.DefaultGCGracePeriod)

	conn1, err := svc.Store().Pool().Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn1: %v", err)
	}
	defer conn1.Release()
	conn2, err := svc.Store().Pool().Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn2: %v", err)
	}
	defer conn2.Release()

	// Conn 1 opens a Read Committed transaction and observes the orphan as an unreferenced candidate.
	gcTx, err := conn1.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatalf("begin gcTx: %v", err)
	}
	defer gcTx.Rollback(ctx)
	var candidateSHA string
	if err := gcTx.QueryRow(ctx, `
		SELECT b.sha256
		FROM blob_objects b
		WHERE b.sha256 = $1
		  AND b.status = 'active'
		  AND b.created_at <= $2
		  AND NOT EXISTS (
			SELECT 1 FROM blob_references r
			WHERE r.blob_sha256 = b.sha256
			  AND r.pruned_at IS NULL
			  AND (r.expires_at IS NULL OR r.expires_at > $3)
		  )
	`, orphanRes.SHA256, graceCutoff, now).Scan(&candidateSHA); err != nil {
		t.Fatalf("conn1 candidate pre-selection failed: %v", err)
	}

	// Conn 2 concurrently acquires FOR UPDATE via RegisterReferenceTx and commits a live reference.
	refTx, err := conn2.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatalf("begin refTx: %v", err)
	}
	if _, err := svc.RegisterReferenceTx(ctx, refTx, blobstore.ReferenceSpec{
		BlobSHA256: orphanRes.SHA256,
		OwnerType:  store.BlobOwnerSubmissionAttachment,
		OwnerID:    "sub-concurrent-winner",
		Visibility: store.BlobVisibilityPublic,
	}); err != nil {
		_ = refTx.Rollback(ctx)
		t.Fatalf("conn2 RegisterReferenceTx: %v", err)
	}
	if err := refTx.Commit(ctx); err != nil {
		t.Fatalf("commit refTx: %v", err)
	}

	// Conn 1 now attempts the post-lock Read Committed recheck inside the same transaction
	// (matching MarkGCTargets's second statement after locking the candidate row).
	var lockedSHA string
	if err := gcTx.QueryRow(ctx, `SELECT sha256 FROM blob_objects WHERE sha256 = $1 FOR UPDATE`, candidateSHA).Scan(&lockedSHA); err != nil {
		t.Fatalf("conn1 lock candidate: %v", err)
	}
	markedTag, err := gcTx.Exec(ctx, `
		UPDATE blob_objects b
		SET status = 'deleting'
		WHERE b.sha256 = $1
		  AND b.status = 'active'
		  AND b.created_at <= $2
		  AND NOT EXISTS (
			SELECT 1 FROM blob_references r
			WHERE r.blob_sha256 = b.sha256
			  AND r.pruned_at IS NULL
			  AND (r.expires_at IS NULL OR r.expires_at > $3)
		  )
	`, lockedSHA, graceCutoff, now)
	if err != nil {
		t.Fatalf("conn1 recheck update: %v", err)
	}
	if markedTag.RowsAffected() != 0 {
		t.Fatalf("Read Committed recheck marked referenced blob deleting: rows=%d", markedTag.RowsAffected())
	}
	if err := gcTx.Commit(ctx); err != nil {
		t.Fatalf("commit gcTx: %v", err)
	}

	// Full GC sweep must also leave the newly referenced blob active and its disk file intact.
	stat, err := gc.RunSweep(ctx)
	if err != nil {
		t.Fatalf("RunSweep after concurrent reference: %v", err)
	}
	if stat.Marked != 0 || stat.DeletedBlobs != 0 {
		t.Fatalf("expected 0 marked/deleted after concurrent reference commit, got %+v", stat)
	}
	if _, err := svc.CheckBlobStatus(ctx, orphanRes.SHA256); err != nil {
		t.Fatalf("expected blob still active, got %v", err)
	}
	rc, _, _, err := svc.OpenBlob(ctx, orphanRes.SHA256)
	if err != nil {
		t.Fatalf("expected disk file intact after GC, got %v", err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, orphanPayload) {
		t.Fatalf("blob bytes mismatch: got %q", string(got))
	}

	// 2. Real two-connection concurrent race between gc.RunSweep and RegisterReferenceTx across 20 aged orphans:
	// Whenever RegisterReferenceTx commits without ErrBlobDeleting, the blob MUST remain active and readable on disk.
	const rounds = 20
	for i := range rounds {
		payload := []byte(fmt.Sprintf("concurrent-gc-vs-ref-blob-%02d", i))
		res, err := svc.PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{})
		if err != nil {
			t.Fatalf("round %d PutBlob: %v", i, err)
		}
		fc.Advance(2 * time.Hour)

		start := make(chan struct{})
		var refErr, gcErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			refErr = store.WithTx(ctx, svc.Store().Pool(), func(ctx context.Context, tx pgx.Tx) error {
				_, err := svc.RegisterReferenceTx(ctx, tx, blobstore.ReferenceSpec{
					BlobSHA256: res.SHA256,
					OwnerType:  store.BlobOwnerSubmissionAttachment,
					OwnerID:    fmt.Sprintf("sub-race-%02d", i),
					Visibility: store.BlobVisibilityPublic,
				})
				return err
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, gcErr = gc.RunSweep(ctx)
		}()
		close(start)
		wg.Wait()

		if gcErr != nil {
			t.Fatalf("round %d RunSweep error: %v", i, gcErr)
		}
		if refErr == nil {
			// Reference won: blob MUST NOT be marked deleting or removed from disk even after another GC sweep.
			if _, err := gc.RunSweep(ctx); err != nil {
				t.Fatalf("round %d follow-up RunSweep: %v", i, err)
			}
			if _, err := svc.CheckBlobStatus(ctx, res.SHA256); err != nil {
				t.Fatalf("round %d referenced blob lost active status: %v", i, err)
			}
			r, _, _, err := svc.OpenBlob(ctx, res.SHA256)
			if err != nil {
				t.Fatalf("round %d referenced blob missing from disk: %v", i, err)
			}
			b, _ := io.ReadAll(r)
			r.Close()
			if !bytes.Equal(b, payload) {
				t.Fatalf("round %d blob bytes corrupted: got %q", i, string(b))
			}
		} else if !errors.Is(refErr, blobstore.ErrBlobDeleting) && !errors.Is(refErr, blobstore.ErrNotFound) {
			t.Fatalf("round %d unexpected RegisterReferenceTx error: %v", i, refErr)
		}
	}
}
