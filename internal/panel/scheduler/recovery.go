package scheduler

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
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
		s.queue[candidate.ID] = &queuedWork{DispatchCandidate: candidate}
	}
	deadline := s.clk.Now().Add(controlplane.DefaultLeaseTTL)
	for _, wu := range outstanding {
		if wu.LeaseID != nil && wu.NodeID != nil {
			s.leases[wu.LeaseID.String()] = workLease{
				workUnitID: wu.ID, evaluationID: wu.EvaluationID, nodeID: *wu.NodeID,
				stageID: wu.StageID, unitID: wu.UnitID, kind: wu.Kind,
				deadline: deadline, reconciling: true,
			}
		}
	}
	return nil
}

func (s *Scheduler) UnmatchableCount(ctx context.Context) (int, error) {
	return s.workUnits.CountUnmatchableBefore(ctx, s.clk.Now().Add(-unmatchableAlertAfter))
}

func dispatchPriority(priority string, queuedAt, now time.Time) int {
	var tier int
	switch priority {
	case store.WorkUnitPriorityNormalSubmission:
		tier = 1
	case store.WorkUnitPrioritySingleRejudge:
		tier = 2
	case store.WorkUnitPriorityBatchRejudge:
		tier = 3
	}
	return tier - min(tier, max(0, int(now.Sub(queuedAt)/priorityAgeInterval)))
}

func (s *Scheduler) dispatchFairly(ctx context.Context, candidates []*queuedWork, routing dispatchRouting, now time.Time) {
	slices.SortFunc(candidates, func(a, b *queuedWork) int {
		if cmp := a.UpdatedAt.Compare(b.UpdatedAt); cmp != 0 {
			return cmp
		}
		return bytes.Compare(a.ID[:], b.ID[:])
	})
	var tiers [4]map[uuid.UUID][]int
	for i, candidate := range candidates {
		tier := dispatchPriority(candidate.Priority, candidate.UpdatedAt, now)
		if tiers[tier] == nil {
			tiers[tier] = make(map[uuid.UUID][]int)
		}
		tiers[tier][candidate.UserID] = append(tiers[tier][candidate.UserID], i)
	}
	for tier, byUser := range tiers {
		if len(byUser) == 0 {
			continue
		}
		users := make([]uuid.UUID, 0, len(byUser))
		for user := range byUser {
			users = append(users, user)
		}
		slices.SortFunc(users, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		last := s.lastServed[tier]
		start := 0
		for start < len(users) && bytes.Compare(users[start][:], last[:]) <= 0 {
			start++
		}
		// Each user can earn at most one dispatch per turn, even if some of its candidates cannot run.
		for remaining := len(candidates); remaining != 0; {
			before := remaining
			for i := range users {
				user := users[(start+i)%len(users)]
				for len(byUser[user]) != 0 {
					if ctx.Err() != nil {
						return
					}
					indices := byUser[user]
					byUser[user] = indices[1:]
					remaining--
					candidate := candidates[indices[0]]
					dispatched, err := s.tryDispatchWorkUnit(ctx, candidate, &routing, now)
					if err != nil && ctx.Err() == nil {
						s.logger.Warn("scheduler dispatch work unit failed", "work_unit_id", candidate.ID, "err", err)
					}
					if dispatched {
						s.lastServed[tier] = user
						break
					}
				}
			}
			if before == remaining {
				break
			}
		}
	}
}

func (s *Scheduler) setUnmatchable(ctx context.Context, wu *queuedWork, since *time.Time) error {
	if err := s.workUnits.SetUnmatchableSince(ctx, wu.ID, since); err != nil {
		return err
	}
	wu.UnmatchableSince = since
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
		sub, eval, err := s.lockEvaluation(ctx, tx, wu.SubmissionID, wu.EvaluationID)
		if err != nil {
			return err
		}
		locked, err := s.workUnits.GetForUpdateTx(ctx, tx, wu.ID)
		if err != nil {
			return err
		}
		if !executionOpen(eval.Status) || locked.Status != store.WorkUnitStatusQueued {
			return nil
		}
		effects, err = s.failAttemptTx(ctx, tx, sub, eval, locked, nil, f, false, now)
		return err
	})
	if err == nil || errors.Is(err, store.ErrNotFound) {
		delete(s.queue, wu.ID)
		if effects.evalTerminal {
			s.liveProgress.Delete(wu.EvaluationID)
		}
		if len(effects.canceledUnits) > 0 {
			s.applyCanceledUnitsPostCommit(effects.canceledUnits, "evaluation_failed")
		}
		return nil
	}
	return err
}

func executionOpen(status string) bool {
	return status == gradereport.StatusPending || status == gradereport.StatusRunning
}

func (s *Scheduler) lockEvaluation(ctx context.Context, tx pgx.Tx, submissionID, evaluationID uuid.UUID) (store.Submission, store.Evaluation, error) {
	sub, err := s.submissions.GetForUpdateTx(ctx, tx, submissionID)
	if err != nil {
		return store.Submission{}, store.Evaluation{}, err
	}
	eval, err := s.evaluations.GetForUpdateTx(ctx, tx, evaluationID)
	return sub, eval, err
}

func (s *Scheduler) reconcileHello(_ context.Context, nodeID uuid.UUID, hello *simulsysv1.NodeHello) (keep, cancel []string) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clk.Now()
	seen := make(map[string]struct{}, len(hello.GetInflightLeaseIds()))
	for _, id := range hello.GetInflightLeaseIds() {
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		lease, exists := s.leases[id]
		if !exists || lease.nodeID != nodeID || !now.Before(lease.deadline) {
			cancel = append(cancel, id)
			continue
		}
		lease.deadline = now.Add(controlplane.DefaultLeaseTTL)
		lease.reconciling = false
		lease.reserved = nil // Already reflected in the Hello credits.
		s.leases[id] = lease
		keep = append(keep, id)
	}
	for id, lease := range s.leases {
		if lease.nodeID != nodeID || lease.reconciling || !now.Before(lease.deadline) {
			continue
		}
		if _, reported := seen[id]; !reported {
			lease.deadline, lease.expiryCause = now, "LEASE_NOT_RECONCILED"
			s.leases[id] = lease
		}
	}
	return keep, cancel
}

func (s *Scheduler) renewNodeLeases(nodeID uuid.UUID, hb *simulsysv1.CreditAndHeartbeat) {
	now := s.clk.Now()
	s.mu.Lock()
	for _, id := range hb.GetActiveLeaseIds() {
		lease, ok := s.leases[id]
		if !ok || lease.nodeID != nodeID || lease.reconciling || !now.Before(lease.deadline) {
			continue
		}
		lease.deadline = now.Add(controlplane.DefaultLeaseTTL)
		lease.reserved = nil
		s.leases[id] = lease
	}
	s.mu.Unlock()
	s.Wake()
}

func (s *Scheduler) liveLease(nodeID uuid.UUID, id string) (workLease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lease, exists := s.leases[id]
	return lease, exists && lease.nodeID == nodeID && s.clk.Now().Before(lease.deadline)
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
}

func (s *Scheduler) rejectStale(nodeID uuid.UUID, leaseID string, seqNo int64) {
	s.sendAck(nodeID, leaseID, seqNo, simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	s.sendCancel(nodeID, leaseID, "stale_lease")
}

func (s *Scheduler) removeLease(id string) {
	s.mu.Lock()
	delete(s.leases, id)
	s.mu.Unlock()
}

func (s *Scheduler) expireLease(id, reason string) {
	s.mu.Lock()
	if lease, ok := s.leases[id]; ok {
		lease.deadline = s.clk.Now()
		lease.expiryCause = reason
		s.leases[id] = lease
	}
	s.mu.Unlock()
	s.Wake()
}

func (s *Scheduler) expireNodeLeases(nodeID uuid.UUID) {
	s.mu.Lock()
	now := s.clk.Now()
	for id, lease := range s.leases {
		if lease.nodeID == nodeID && !lease.reconciling && now.Before(lease.deadline) {
			lease.deadline = now
			lease.expiryCause = "NODE_DISCONNECTED"
			s.leases[id] = lease
		}
	}
	s.mu.Unlock()
	s.Wake()
}

func (s *Scheduler) recoverExpired(ctx context.Context, now time.Time) {
	s.mu.Lock()
	var expired []string
	for id, lease := range s.leases {
		if !now.Before(lease.deadline) {
			expired = append(expired, id)
		}
	}
	s.mu.Unlock()
	for _, id := range expired {
		s.mu.Lock()
		lease := s.leases[id]
		s.mu.Unlock()
		cause := lease.expiryCause
		if cause == "" {
			cause = "LEASE_EXPIRED"
			if lease.reconciling {
				cause = "STARTUP_LEASE_UNCLAIMED"
			}
		}
		meta, err := s.evaluations.GetByID(ctx, lease.evaluationID)
		retried := false
		var effects commitEffects
		if err == nil {
			err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
				sub, eval, err := s.lockEvaluation(ctx, tx, meta.SubmissionID, meta.ID)
				if err != nil || !executionOpen(eval.Status) {
					return err
				}
				wu, err := s.workUnits.GetForUpdateTx(ctx, tx, lease.workUnitID)
				if err != nil {
					return err
				}
				if wu.Status != store.WorkUnitStatusDispatched || wu.LeaseID == nil || wu.LeaseID.String() != id {
					return nil
				}
				retried = wu.AttemptNo < wu.MaxAttempts
				effects, err = s.failAttemptTx(ctx, tx, sub, eval, wu, nil, failure{
					category: cause, message: "The dispatch lease was lost before a result was committed.",
				}, true, now)
				return err
			})
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			if ctx.Err() == nil {
				s.logger.Error("recover work unit failed", "lease_id", id, "err", err)
			}
			continue
		}
		s.removeLease(id)
		if effects.evalTerminal {
			s.liveProgress.Delete(lease.evaluationID)
		}
		if len(effects.canceledUnits) > 0 {
			s.applyCanceledUnitsPostCommit(effects.canceledUnits, "evaluation_failed")
		}
		if err == nil && retried {
			s.Enqueue(lease.workUnitID)
		}
		if cause == "LEASE_EXPIRED" {
			s.sendCancel(lease.nodeID, id, cause)
		}
	}
}
