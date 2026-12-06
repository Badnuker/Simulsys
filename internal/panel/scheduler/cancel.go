package scheduler

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
)

// CancelEvaluation commits cancellation and projection before notifying active leases. Serializing
// with dispatch prevents CancelWorkUnit from arriving before its DispatchWorkUnit.
func (s *Scheduler) CancelEvaluation(ctx context.Context, evaluationID uuid.UUID, recordAudit func(context.Context, pgx.Tx) error) (store.Evaluation, error) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	meta, err := s.evaluations.GetByID(ctx, evaluationID)
	if err != nil {
		return store.Evaluation{}, err
	}
	now := s.clk.Now().UTC()
	var eval store.Evaluation
	var units []store.WorkUnit
	if err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		sub, locked, err := s.lockEvaluation(ctx, tx, meta.SubmissionID, meta.ID)
		if err != nil {
			return err
		}
		if !executionOpen(locked.Status) && locked.Status != gradereport.StatusAwaitingReview {
			return store.ErrConflict
		}
		if err := s.evaluations.CancelTx(ctx, tx, locked.ID, now); err != nil {
			return err
		}
		if s.blobService != nil {
			expiresAt := now.UTC().Add(blobstore.DefaultIntermediateArtifactTTL)
			if _, err := s.blobService.Store().SetIntermediateArtifactExpiryTx(ctx, tx, locked.ID.String(), expiresAt); err != nil {
				return err
			}
		}
		units, err = s.workUnits.CancelOpenForEvaluationTx(ctx, tx, locked.ID, now)
		if err != nil {
			return err
		}
		eval = locked
		eval.Status, eval.Verdict, eval.Summary = gradereport.StatusCanceled, nil, ""
		eval.AutoNormalizedScore, eval.EffectiveNormalizedScore = nil, nil
		eval.UpdatedAt, eval.FinishedAt = now, &now
		if err := s.projectTx(ctx, tx, sub, eval); err != nil {
			return err
		}
		return recordAudit(ctx, tx)
	}); err != nil {
		return store.Evaluation{}, err
	}
	s.liveProgress.Delete(evaluationID)
	for _, unit := range units {
		delete(s.queue, unit.ID)
		s.mu.Lock()
		delete(s.pendingEnqueues, unit.ID)
		s.mu.Unlock()
		if unit.LeaseID != nil && unit.NodeID != nil {
			id := unit.LeaseID.String()
			s.removeLease(id)
			s.sendCancel(*unit.NodeID, id, "evaluation_canceled")
		}
	}
	s.Wake()
	return eval, nil
}
