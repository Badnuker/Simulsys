package scheduler

import (
	"sync"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/store"
)

type expiredLease struct {
	id    string
	lease workLease
	cause string
}

// leaseBook is the pure in-memory Work Unit lease state machine for Panel Scheduler:
// tracks active leases, 30s startup reconciliation grace windows, 5s heartbeat renewals,
// disconnect expiration, and optimistic per-node reserved credits between heartbeats.
type leaseBook struct {
	mu     sync.Mutex
	leases map[string]workLease
}

func newLeaseBook() *leaseBook {
	return &leaseBook{
		leases: make(map[string]workLease),
	}
}

// Restore loads in-flight DB Work Units into reconciling state with the startup grace deadline.
func (b *leaseBook) Restore(outstanding []store.WorkUnit, deadline time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, wu := range outstanding {
		if wu.LeaseID != nil && wu.NodeID != nil {
			b.leases[wu.LeaseID.String()] = workLease{
				workUnitID:   wu.ID,
				evaluationID: wu.EvaluationID,
				nodeID:       *wu.NodeID,
				stageID:      wu.StageID,
				unitID:       wu.UnitID,
				kind:         wu.Kind,
				deadline:     deadline,
				reconciling:  true,
			}
		}
	}
}

func (b *leaseBook) Register(leaseID string, lease workLease) {
	b.mu.Lock()
	b.leases[leaseID] = lease
	b.mu.Unlock()
}

func (b *leaseBook) Remove(leaseID string) {
	b.mu.Lock()
	delete(b.leases, leaseID)
	b.mu.Unlock()
}

func (b *leaseBook) Live(nodeID uuid.UUID, leaseID string, now time.Time) (workLease, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	lease, exists := b.leases[leaseID]
	return lease, exists && lease.nodeID == nodeID && now.Before(lease.deadline)
}

// ReconcileHello validates a reconnecting Judge Node's reported inflight_lease_ids,
// promoting matching reconciling leases to active, rejecting unknown/expired leases,
// and expiring previously active leases for this node that it no longer reports.
func (b *leaseBook) ReconcileHello(nodeID uuid.UUID, inflightLeaseIDs []string, now time.Time, ttl time.Duration) (keep, cancel []string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	seen := make(map[string]struct{}, len(inflightLeaseIDs))
	for _, id := range inflightLeaseIDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		lease, exists := b.leases[id]
		if !exists || lease.nodeID != nodeID || !now.Before(lease.deadline) {
			cancel = append(cancel, id)
			continue
		}
		lease.deadline = now.Add(ttl)
		lease.reconciling = false
		lease.reserved = nil // Already reflected in the Hello credits.
		b.leases[id] = lease
		keep = append(keep, id)
	}
	for id, lease := range b.leases {
		if lease.nodeID != nodeID || lease.reconciling || !now.Before(lease.deadline) {
			continue
		}
		if _, reported := seen[id]; !reported {
			lease.deadline, lease.expiryCause = now, "LEASE_NOT_RECONCILED"
			b.leases[id] = lease
		}
	}
	return keep, cancel
}

// RenewHeartbeat extends deadlines and clears optimistic credit reservations for reported active leases.
func (b *leaseBook) RenewHeartbeat(nodeID uuid.UUID, activeLeaseIDs []string, now time.Time, ttl time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range activeLeaseIDs {
		lease, ok := b.leases[id]
		if !ok || lease.nodeID != nodeID || lease.reconciling || !now.Before(lease.deadline) {
			continue
		}
		lease.deadline = now.Add(ttl)
		lease.reserved = nil
		b.leases[id] = lease
	}
}

func (b *leaseBook) Expire(leaseID, cause string, now time.Time) {
	b.mu.Lock()
	if lease, ok := b.leases[leaseID]; ok {
		lease.deadline = now
		lease.expiryCause = cause
		b.leases[leaseID] = lease
	}
	b.mu.Unlock()
}

func (b *leaseBook) ExpireNode(nodeID uuid.UUID, now time.Time) {
	b.mu.Lock()
	for id, lease := range b.leases {
		if lease.nodeID == nodeID && !lease.reconciling && now.Before(lease.deadline) {
			lease.deadline = now
			lease.expiryCause = "NODE_DISCONNECTED"
			b.leases[id] = lease
		}
	}
	b.mu.Unlock()
}

// Expired snapshots all leases whose deadline has elapsed at now, computing each lease's canonical expiry cause.
func (b *leaseBook) Expired(now time.Time) []expiredLease {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []expiredLease
	for id, lease := range b.leases {
		if !now.Before(lease.deadline) {
			cause := lease.expiryCause
			if cause == "" {
				cause = "LEASE_EXPIRED"
				if lease.reconciling {
					cause = "STARTUP_LEASE_UNCLAIMED"
				}
			}
			out = append(out, expiredLease{id: id, lease: lease, cause: cause})
		}
	}
	return out
}

// ReservedCredits aggregates optimistic in-flight credit reservations across all active leases.
func (b *leaseBook) ReservedCredits() map[uuid.UUID]ReservedCredits {
	b.mu.Lock()
	defer b.mu.Unlock()
	var reserved map[uuid.UUID]ReservedCredits
	for _, lease := range b.leases {
		if lease.reserved == nil {
			continue
		}
		if reserved == nil {
			reserved = make(map[uuid.UUID]ReservedCredits)
		}
		cur := reserved[lease.nodeID]
		budget := lease.reserved
		switch lease.class {
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
			cur.LightweightSlots += budget.GetLightweightSlots()
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
			cur.IsolatedSingleSlots++
			cur.IsolatedSingleMemoryMB += budget.GetMemoryMb()
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
			cur.HeavyParallelCPUCores += budget.GetCpuCores()
			cur.HeavyParallelMemoryMB += budget.GetMemoryMb()
		}
		reserved[lease.nodeID] = cur
	}
	return reserved
}
