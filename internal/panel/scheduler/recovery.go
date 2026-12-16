package scheduler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/store"
)

const (
	unmatchableAlertAfter = time.Minute
	priorityAgeInterval   = time.Minute
)

// Restore rebuilds staged_dag DAG readiness, the resident queue, and in-flight lease registry
// (with a 30s startup reconciliation grace window) before accepting connections.
func (s *Scheduler) Restore(ctx context.Context, blobs *blobstore.Service, unmatchableTimeout time.Duration) error {
	s.blobService = blobs
	if unmatchableTimeout > 0 {
		s.unmatchableTimeout = unmatchableTimeout
	}
	if err := s.restoreStagedDAGs(ctx); err != nil {
		return err
	}
	outstanding, err := s.workUnits.ListInFlight(ctx)
	if err != nil {
		return err
	}
	queued, err := s.workUnits.ListDispatchCandidates(ctx)
	if err != nil {
		return err
	}
	for _, candidate := range queued {
		s.setQueuedWork(candidate)
	}
	s.leases.Restore(outstanding, s.clk.Now().Add(controlplane.DefaultLeaseTTL))
	return nil
}

func (s *Scheduler) UnmatchableCount(ctx context.Context) (int, error) {
	return s.workUnits.CountUnmatchableBefore(ctx, s.clk.Now().Add(-unmatchableAlertAfter))
}

func (s *Scheduler) dispatchFairly(ctx context.Context, candidates []*queuedWork, routing dispatchRouting, now time.Time) {
	VisitFairly(&s.fairness, candidates, func(w *queuedWork) FairCandidateMeta {
		return FairCandidateMeta{
			ID:        w.ID,
			UserID:    w.UserID,
			Priority:  w.Priority,
			UpdatedAt: w.UpdatedAt,
		}
	}, now, func(candidate *queuedWork) (bool, bool) {
		if ctx.Err() != nil {
			return false, true
		}
		dispatched, err := s.tryDispatchWorkUnit(ctx, candidate, &routing, now)
		if err != nil && ctx.Err() == nil {
			s.logger.Warn("scheduler dispatch work unit failed", "work_unit_id", candidate.ID, "err", err)
		}
		return dispatched, false
	})
}

func (s *Scheduler) setUnmatchable(ctx context.Context, wu *queuedWork, since *time.Time) error {
	if err := s.workUnits.SetUnmatchableSince(ctx, wu.ID, since); err != nil {
		return err
	}
	wu.UnmatchableSince = since
	s.updateQueuedUnmatchable(wu.ID, since)
	return nil
}

func (s *Scheduler) handleUnmatchable(ctx context.Context, wu *queuedWork, now time.Time) error {
	if wu.UnmatchableSince == nil {
		return s.setUnmatchable(ctx, wu, &now)
	}
	if now.Sub(*wu.UnmatchableSince) <= s.unmatchableTimeout {
		return nil
	}
	return s.failQueuedWorkUnit(ctx, wu, now, failure{
		category: "NO_COMPATIBLE_NODE", message: "No compatible Judge Node became available.",
	})
}

func (s *Scheduler) failQueuedWorkUnit(ctx context.Context, wu *queuedWork, now time.Time, f failure) error {
	var effects commitEffects
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		sub, eval, err := s.lifecycle.LockTx(ctx, tx, wu.SubmissionID, wu.EvaluationID)
		if err != nil {
			return err
		}
		locked, err := s.workUnits.GetForUpdateTx(ctx, tx, wu.ID)
		if err != nil {
			return err
		}
		if !evaluation.ExecutionOpen(eval.Status) || locked.Status != store.WorkUnitStatusQueued {
			return nil
		}
		effects, err = s.failAttemptTx(ctx, tx, sub, eval, locked, nil, f, false, now)
		return err
	})
	if err == nil || errors.Is(err, store.ErrNotFound) {
		s.deleteQueuedWork(wu.ID)
		if effects.evalTerminal {
			s.liveProgress.Delete(wu.EvaluationID)
			if obs := s.metricsObserver(); obs != nil {
				obs.RecordEvaluation(s.resolvePluginIDForSubmission(ctx, effects.revisionID), effects.verdict, effects.evalDuration)
			}
			s.publishEvaluationEvent(wu.EvaluationID, "terminal")
		}
		if effects.parentEvalID != nil {
			s.publishEvaluationEvent(*effects.parentEvalID, "state")
		}
		if len(effects.canceledUnits) > 0 {
			s.applyCanceledUnitsPostCommit(effects.canceledUnits, "evaluation_failed")
		}
		return nil
	}
	return err
}

func (s *Scheduler) reconcileHello(_ context.Context, nodeID uuid.UUID, hello *simulsysv1.NodeHello) (keep, cancel []string) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	return s.leases.ReconcileHello(nodeID, hello.GetInflightLeaseIds(), s.clk.Now(), controlplane.DefaultLeaseTTL)
}

func (s *Scheduler) renewNodeLeases(nodeID uuid.UUID, hb *simulsysv1.CreditAndHeartbeat) {
	s.leases.RenewHeartbeat(nodeID, hb.GetActiveLeaseIds(), s.clk.Now(), controlplane.DefaultLeaseTTL)
	s.Wake()
}

func (s *Scheduler) liveLease(nodeID uuid.UUID, id string) (workLease, bool) {
	return s.leases.Live(nodeID, id, s.clk.Now())
}

func (s *Scheduler) fenceProgress(nodeID uuid.UUID, p *simulsysv1.WorkUnitProgress) {
	lease, live := s.liveLease(nodeID, p.GetLeaseId())
	if !live || lease.reconciling {
		s.rejectStale(nodeID, p.GetLeaseId(), p.GetSeqNo())
		return
	}
	s.liveProgress.Record(
		lease.evaluationID,
		lease.stageID,
		lease.unitID,
		p.GetLeaseId(),
		p.GetSeqNo(),
		p.GetCompletedCases(),
		p.GetTotalCases(),
		p.GetLogChunk(),
		s.clk.Now().UTC(),
	)
	s.publishEvaluationEvent(lease.evaluationID, "progress")
	if lease.parentEvalID != nil {
		s.publishEvaluationEvent(*lease.parentEvalID, "progress")
	}
}

func (s *Scheduler) rejectStale(nodeID uuid.UUID, leaseID string, seqNo int64) {
	s.sendAck(nodeID, leaseID, seqNo, simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	s.sendCancel(nodeID, leaseID, "stale_lease")
}

func (s *Scheduler) removeLease(id string) {
	s.leases.Remove(id)
}

func (s *Scheduler) expireLease(id, reason string) {
	s.leases.Expire(id, reason, s.clk.Now())
	s.Wake()
}

func (s *Scheduler) expireNodeLeases(nodeID uuid.UUID) {
	s.leases.ExpireNode(nodeID, s.clk.Now())
	s.Wake()
}

func (s *Scheduler) recoverExpired(ctx context.Context, now time.Time) {
	for _, exp := range s.leases.Expired(now) {
		lease := exp.lease
		meta, err := s.evaluations.GetByID(ctx, lease.evaluationID)
		retried := false
		var effects commitEffects
		if err == nil {
			err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
				sub, eval, err := s.lifecycle.LockTx(ctx, tx, meta.SubmissionID, meta.ID)
				if err != nil || !evaluation.ExecutionOpen(eval.Status) {
					return err
				}
				wu, err := s.workUnits.GetForUpdateTx(ctx, tx, lease.workUnitID)
				if err != nil {
					return err
				}
				if wu.Status != store.WorkUnitStatusDispatched || wu.LeaseID == nil || wu.LeaseID.String() != exp.id {
					return nil
				}
				retried = wu.AttemptNo < wu.MaxAttempts
				effects, err = s.failAttemptTx(ctx, tx, sub, eval, wu, nil, failure{
					category: exp.cause, message: "The dispatch lease was lost before a result was committed.",
				}, true, now)
				return err
			})
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			if ctx.Err() == nil {
				s.logger.Error("recover work unit failed", "lease_id", exp.id, "err", err)
			}
			continue
		}
		s.removeLease(exp.id)
		if effects.evalTerminal {
			s.liveProgress.Delete(lease.evaluationID)
			if obs := s.metricsObserver(); obs != nil {
				obs.RecordEvaluation(s.resolvePluginIDForSubmission(ctx, effects.revisionID), effects.verdict, effects.evalDuration)
			}
			s.publishEvaluationEvent(lease.evaluationID, "terminal")
		}
		if effects.parentEvalID != nil {
			s.publishEvaluationEvent(*effects.parentEvalID, "state")
		}
		if len(effects.canceledUnits) > 0 {
			s.applyCanceledUnitsPostCommit(effects.canceledUnits, "evaluation_failed")
		}
		if err == nil && retried {
			s.Enqueue(lease.workUnitID)
		}
		if exp.cause == "LEASE_EXPIRED" {
			s.sendCancel(lease.nodeID, exp.id, exp.cause)
		}
	}
}
