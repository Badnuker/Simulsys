package blobstore_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
)

func TestService_BindSubmissionAttachmentsTx_QuotasOwnershipAndDeletingExclusion(t *testing.T) {
	svc, fc, tdb, _ := newTestBlobService(t, blobstore.Quotas{
		MaxSubmissionAttachment: 64,
	})
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()
	now := fc.Now().UTC()

	userA := uuid.New()
	userB := uuid.New()
	subID := uuid.New()

	payload := bytes.Repeat([]byte("A"), 40)
	up, err := svc.PutBlobWithReference(ctx, bytes.NewReader(payload), blobstore.PutOptions{
		MediaType: "text/plain",
		MaxSize:   64,
	}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerSubmissionAttachment,
		OwnerID:    userA.String(),
		Visibility: store.BlobVisibilityPublic,
		Permanent:  true,
	})
	if err != nil {
		t.Fatalf("PutBlobWithReference userA: %v", err)
	}

	// 1. Non-owner binding is rejected with ErrInvalidSubmissionAttachment.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return svc.BindSubmissionAttachmentsTx(ctx, tx, userB, subID, []blobstore.SubmissionAttachmentClaim{
			{SHA256: up.SHA256, SizeBytes: up.SizeBytes},
		}, now)
	})
	if !errors.Is(err, blobstore.ErrInvalidSubmissionAttachment) {
		t.Fatalf("expected ErrInvalidSubmissionAttachment for wrong owner, got %v", err)
	}

	// 2. Declared size mismatch is rejected.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return svc.BindSubmissionAttachmentsTx(ctx, tx, userA, subID, []blobstore.SubmissionAttachmentClaim{
			{SHA256: up.SHA256, SizeBytes: up.SizeBytes - 1},
		}, now)
	})
	if !errors.Is(err, blobstore.ErrInvalidSubmissionAttachment) {
		t.Fatalf("expected ErrInvalidSubmissionAttachment for size mismatch, got %v", err)
	}

	// 3. Cumulative submission attachment cap (40 + 40 > 64) is rejected.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return svc.BindSubmissionAttachmentsTx(ctx, tx, userA, subID, []blobstore.SubmissionAttachmentClaim{
			{SHA256: up.SHA256, SizeBytes: up.SizeBytes},
			{SHA256: up.SHA256, SizeBytes: up.SizeBytes},
		}, now)
	})
	if !errors.Is(err, blobstore.ErrInvalidSubmissionAttachment) {
		t.Fatalf("expected ErrInvalidSubmissionAttachment for quota exceeded, got %v", err)
	}

	// 4. Valid owner binding succeeds and registers permanent submission_attachment ref.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return svc.BindSubmissionAttachmentsTx(ctx, tx, userA, subID, []blobstore.SubmissionAttachmentClaim{
			{SHA256: up.SHA256, SizeBytes: up.SizeBytes},
		}, now)
	})
	if err != nil {
		t.Fatalf("BindSubmissionAttachmentsTx valid: %v", err)
	}
	refs, err := svc.ListReferencesByOwner(ctx, store.BlobOwnerSubmissionAttachment, subID.String())
	if err != nil || len(refs) != 1 || refs[0].BlobSHA256 != up.SHA256 || refs[0].ExpiresAt != nil {
		t.Fatalf("unexpected bound submission refs: err=%v refs=%+v", err, refs)
	}
	owned, err := svc.HasLiveUserUpload(ctx, userA, up.SHA256, now)
	if err != nil || !owned {
		t.Fatalf("expected HasLiveUserUpload=true, got (%v, %v)", owned, err)
	}

	// 5. Blob marked 'deleting' by GC Phase 1 MUST be rejected with ErrBlobDeleting.
	orphan, err := svc.PutBlob(ctx, bytes.NewReader([]byte("orphan-for-delete")), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("PutBlob orphan: %v", err)
	}
	fc.Advance(2 * time.Hour)
	marked, err := gc.RunMarkPhase(ctx)
	if err != nil || len(marked) != 1 || marked[0] != orphan.SHA256 {
		t.Fatalf("RunMarkPhase: marked=%v err=%v", marked, err)
	}
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return svc.BindSubmissionAttachmentsTx(ctx, tx, userA, uuid.New(), []blobstore.SubmissionAttachmentClaim{
			{SHA256: orphan.SHA256, SizeBytes: orphan.SizeBytes},
		}, fc.Now().UTC())
	})
	if !errors.Is(err, blobstore.ErrBlobDeleting) {
		t.Fatalf("expected ErrBlobDeleting for deleting blob, got %v", err)
	}
}

func TestService_WorkUnitArtifacts_PrepareCommitQuotasAggregateSavepointAndTTL(t *testing.T) {
	svc, fc, tdb, _ := newTestBlobService(t, blobstore.Quotas{
		MaxReportAttachment:            80,
		MaxIntermediateArtifact:        100,
		MaxEvaluationIntermediateTotal: 150,
	})
	gc := blobstore.NewGC(svc, blobstore.DefaultGCGracePeriod)
	ctx := context.Background()
	now := fc.Now().UTC()

	evalID := uuid.New()
	lease1 := uuid.New()
	lease2 := uuid.New()
	leaseExp := now.Add(15 * time.Minute)

	putLeaseBlob := func(leaseID uuid.UUID, data []byte, mediaType string) blobstore.StoredBlobResult {
		t.Helper()
		res, err := svc.PutBlobWithReference(ctx, bytes.NewReader(data), blobstore.PutOptions{
			MediaType: mediaType,
		}, blobstore.ReferenceSpec{
			OwnerType:  store.BlobOwnerLeaseUpload,
			OwnerID:    leaseID.String(),
			Visibility: store.BlobVisibilityHidden,
			ExpiresAt:  &leaseExp,
		})
		if err != nil {
			t.Fatalf("putLeaseBlob: %v", err)
		}
		return res
	}

	interm1 := putLeaseBlob(lease1, bytes.Repeat([]byte("1"), 80), "application/octet-stream")
	interm2 := putLeaseBlob(lease1, bytes.Repeat([]byte("2"), 80), "application/octet-stream")
	repAtt := putLeaseBlob(lease1, bytes.Repeat([]byte("R"), 40), "text/plain")

	// CheckLeaseArtifactStatus returns active object for lease1 and ErrNotFound for lease2.
	obj, err := svc.CheckLeaseArtifactStatus(ctx, lease1.String(), interm1.SHA256)
	if err != nil || obj.SizeBytes != 80 {
		t.Fatalf("CheckLeaseArtifactStatus lease1: obj=%+v err=%v", obj, err)
	}
	if _, err := svc.CheckLeaseArtifactStatus(ctx, lease2.String(), interm1.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for lease2, got %v", err)
	}

	// 1. PublishWorkUnitArtifactsTx registers interm1 (80B) + repAtt (40B) and canonicalizes NamedOutputs.
	var named map[string]gradereport.ArtifactRefReport
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		var pubErr error
		named, pubErr = svc.PublishWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID: evalID,
			LeaseID:      lease1,
			Exported: []gradereport.ArtifactRefReport{
				{
					Name:       "run.log",
					SHA256:     repAtt.SHA256,
					SizeBytes:  repAtt.SizeBytes,
					Kind:       "blob",
					Purpose:    store.BlobOwnerReportAttachment,
					Visibility: store.BlobVisibilityPublic,
				},
			},
			NamedOutputs: map[string]gradereport.ArtifactRefReport{
				"bin": {
					Name:      "compiled.bin",
					SHA256:    interm1.SHA256,
					SizeBytes: interm1.SizeBytes,
					Kind:      "blob",
					Purpose:   store.BlobOwnerIntermediateArtifact,
				},
			},
			Now: now,
		})
		return pubErr
	})
	if err != nil {
		t.Fatalf("PublishWorkUnitArtifactsTx #1: %v", err)
	}
	if named["bin"].SHA256 != interm1.SHA256 || named["bin"].MediaType != "application/octet-stream" {
		t.Fatalf("unexpected canonical NamedOutputs: %+v", named)
	}

	// 2. Re-publishing already registered interm1 deduplicates and does NOT exceed 150B cumulative cap.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, pubErr := svc.PublishWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID: evalID,
			LeaseID:      lease1,
			Exported: []gradereport.ArtifactRefReport{
				{Name: "compiled-dup.bin", SHA256: interm1.SHA256, SizeBytes: interm1.SizeBytes, Purpose: store.BlobOwnerIntermediateArtifact},
			},
			Now: now,
		})
		return pubErr
	})
	if err != nil {
		t.Fatalf("dedup intermediate PublishWorkUnitArtifactsTx: %v", err)
	}

	// 3. Publishing interm2 (80B) pushes cumulative total to 160B > 150B -> ErrInvalidArtifact.
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, pubErr := svc.PublishWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID: evalID,
			LeaseID:      lease1,
			Exported: []gradereport.ArtifactRefReport{
				{Name: "extra.bin", SHA256: interm2.SHA256, SizeBytes: interm2.SizeBytes, Purpose: store.BlobOwnerIntermediateArtifact},
			},
			Now: now,
		})
		return pubErr
	})
	if !errors.Is(err, blobstore.ErrInvalidArtifact) {
		t.Fatalf("expected ErrInvalidArtifact for cumulative intermediate cap, got %v", err)
	}

	// 4. Aggregate (AllowPriorEvaluationReportAttachments=true) can cite upstream repAtt under lease2,
	// whereas SingleShot (false) rejects it.
	aggReport := &gradereport.GradeReport{
		Artifacts: []gradereport.ArtifactRefReport{
			{Name: "run.log", SHA256: repAtt.SHA256, SizeBytes: repAtt.SizeBytes, Visibility: store.BlobVisibilityPublic},
		},
	}
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		_, pErr := svc.PrepareWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID:                          evalID,
			LeaseID:                               lease2,
			Report:                                aggReport,
			AllowPriorEvaluationReportAttachments: false,
			Now:                                   now,
		})
		return pErr
	})
	if !errors.Is(err, blobstore.ErrInvalidArtifact) {
		t.Fatalf("expected ErrInvalidArtifact when prior evaluation report attachments disallowed, got %v", err)
	}
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		prepared, pErr := svc.PrepareWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID:                          evalID,
			LeaseID:                               lease2,
			Report:                                aggReport,
			AllowPriorEvaluationReportAttachments: true,
			Now:                                   now,
		})
		if pErr != nil {
			return pErr
		}
		return svc.CommitWorkUnitArtifactsTx(ctx, tx, prepared)
	})
	if err != nil {
		t.Fatalf("Aggregate Prepare+Commit citing upstream report_attachment: %v", err)
	}
	if aggReport.Artifacts[0].MediaType != "text/plain" || aggReport.Artifacts[0].Purpose != store.BlobOwnerReportAttachment {
		t.Fatalf("expected canonicalized report artifact, got %+v", aggReport.Artifacts[0])
	}

	// 5. ExpireEvaluationIntermediatesTx stamps 24h TTL ONLY on intermediate_artifact refs (not report_attachment).
	finishedAt := now.Add(5 * time.Minute)
	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		updated, eErr := svc.ExpireEvaluationIntermediatesTx(ctx, tx, evalID, finishedAt)
		if eErr != nil {
			return eErr
		}
		if updated != 1 {
			t.Fatalf("expected 1 intermediate ref expired, got %d", updated)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExpireEvaluationIntermediatesTx: %v", err)
	}
	intermRefs, err := svc.ListReferencesByOwner(ctx, store.BlobOwnerIntermediateArtifact, evalID.String())
	if err != nil || len(intermRefs) != 1 || intermRefs[0].ExpiresAt == nil || !intermRefs[0].ExpiresAt.Equal(finishedAt.Add(blobstore.DefaultIntermediateArtifactTTL)) {
		t.Fatalf("unexpected intermediate refs after expiry: err=%v refs=%+v", err, intermRefs)
	}
	repRefs, err := svc.ListReferencesByOwner(ctx, store.BlobOwnerReportAttachment, evalID.String())
	if err != nil || len(repRefs) != 1 || repRefs[0].ExpiresAt != nil {
		t.Fatalf("expected permanent report_attachment ref untouched, err=%v refs=%+v", err, repRefs)
	}

	// 6. Savepoint protection: if a blob transitions to 'deleting' between Prepare and Commit,
	// CommitWorkUnitArtifactsTx returns ErrInvalidArtifact and leaves the outer tx committable.
	lease3 := uuid.New()
	shortExp := fc.Now().UTC().Add(time.Minute)
	raceBlob, err := svc.PutBlobWithReference(ctx, bytes.NewReader([]byte("race-savepoint")), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerLeaseUpload,
		OwnerID:    lease3.String(),
		Visibility: store.BlobVisibilityHidden,
		ExpiresAt:  &shortExp,
	})
	if err != nil {
		t.Fatalf("PutBlobWithReference raceBlob: %v", err)
	}

	err = store.WithTx(ctx, tdb.Pool, func(ctx context.Context, tx pgx.Tx) error {
		prepared, pErr := svc.PrepareWorkUnitArtifactsTx(ctx, tx, blobstore.WorkUnitArtifactRequest{
			EvaluationID: uuid.New(),
			LeaseID:      lease3,
			Exported: []gradereport.ArtifactRefReport{
				{Name: "race.log", SHA256: raceBlob.SHA256, SizeBytes: raceBlob.SizeBytes, Purpose: store.BlobOwnerReportAttachment, Visibility: store.BlobVisibilityPublic},
			},
			Now: fc.Now().UTC(),
		})
		if pErr != nil {
			return pErr
		}
		// Advance past lease expiry & GC grace period and mark raceBlob 'deleting' on a separate connection.
		fc.Advance(2 * time.Hour)
		marked, mErr := gc.RunMarkPhase(ctx)
		if mErr != nil || len(marked) == 0 {
			t.Fatalf("expected raceBlob marked deleting, marked=%v err=%v", marked, mErr)
		}
		if _, statusErr := svc.CheckLeaseArtifactStatus(ctx, lease3.String(), raceBlob.SHA256); !errors.Is(statusErr, blobstore.ErrBlobDeleting) {
			t.Fatalf("expected CheckLeaseArtifactStatus ErrBlobDeleting, got %v", statusErr)
		}

		commitErr := svc.CommitWorkUnitArtifactsTx(ctx, tx, prepared)
		if !errors.Is(commitErr, blobstore.ErrInvalidArtifact) {
			t.Fatalf("expected ErrInvalidArtifact from CommitWorkUnitArtifactsTx on deleting blob, got %v", commitErr)
		}
		// Prove outer transaction is still healthy (not aborted by nested savepoint rollback).
		var one int
		if qErr := tx.QueryRow(ctx, "SELECT 1").Scan(&one); qErr != nil || one != 1 {
			t.Fatalf("outer transaction was corrupted after savepoint rollback: one=%d err=%v", one, qErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("outer tx commit failed after savepoint rollback: %v", err)
	}
}
