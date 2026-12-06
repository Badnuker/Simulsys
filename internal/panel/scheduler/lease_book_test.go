package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/store"
)

func TestLeaseBook_RestoreReconcileHeartbeatDisconnectAndExpiry(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	ttl := 30 * time.Second
	nodeA := uuid.New()
	nodeB := uuid.New()
	lClaimed := uuid.New()
	lUnclaimed := uuid.New()
	lActive := uuid.New()

	book := newLeaseBook()
	book.Restore([]store.WorkUnit{
		{ID: uuid.New(), EvaluationID: uuid.New(), NodeID: &nodeA, LeaseID: &lClaimed},
		{ID: uuid.New(), EvaluationID: uuid.New(), NodeID: &nodeB, LeaseID: &lUnclaimed},
	}, base.Add(ttl))

	// Register an active lease on nodeA with optimistic credit reservation.
	book.Register(lActive.String(), workLease{
		workUnitID: uuid.New(), evaluationID: uuid.New(), nodeID: nodeA,
		deadline: base.Add(ttl), class: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		reserved: &simulsysv1.ResourceBudget{LightweightSlots: 2},
	})
	if res := book.ReservedCredits()[nodeA]; res.LightweightSlots != 2 {
		t.Fatalf("expected 2 reserved lightweight slots, got %+v", res)
	}

	// NodeA reconnects reporting lClaimed and an unknown lease, omitting lActive:
	// - lClaimed promoted from reconciling -> active
	// - unknown lease returned in cancel
	// - lActive marked LEASE_NOT_RECONCILED immediately
	keep, cancel := book.ReconcileHello(nodeA, []string{lClaimed.String(), "unknown-lease"}, base.Add(5*time.Second), ttl)
	if !slices.Equal(keep, []string{lClaimed.String()}) || !slices.Equal(cancel, []string{"unknown-lease"}) {
		t.Fatalf("ReconcileHello: keep=%v cancel=%v", keep, cancel)
	}
	if lease, live := book.Live(nodeA, lClaimed.String(), base.Add(10*time.Second)); !live || lease.reconciling {
		t.Fatalf("expected lClaimed active after reconcile, got live=%v lease=%+v", live, lease)
	}

	// Expired at +5s contains lActive with LEASE_NOT_RECONCILED (lUnclaimed still in 30s grace window).
	exp1 := book.Expired(base.Add(5 * time.Second))
	if len(exp1) != 1 || exp1[0].id != lActive.String() || exp1[0].cause != "LEASE_NOT_RECONCILED" {
		t.Fatalf("unexpected expired at +5s: %+v", exp1)
	}
	book.Remove(lActive.String())

	// Heartbeat renews lClaimed past initial 30s; at +31s lUnclaimed expires as STARTUP_LEASE_UNCLAIMED.
	book.RenewHeartbeat(nodeA, []string{lClaimed.String()}, base.Add(20*time.Second), ttl)
	exp2 := book.Expired(base.Add(31 * time.Second))
	if len(exp2) != 1 || exp2[0].id != lUnclaimed.String() || exp2[0].cause != "STARTUP_LEASE_UNCLAIMED" {
		t.Fatalf("unexpected expired at +31s: %+v", exp2)
	}
	book.Remove(lUnclaimed.String())

	// Disconnect immediately expires active leases on nodeA with NODE_DISCONNECTED.
	book.ExpireNode(nodeA, base.Add(32*time.Second))
	exp3 := book.Expired(base.Add(32 * time.Second))
	if len(exp3) != 1 || exp3[0].id != lClaimed.String() || exp3[0].cause != "NODE_DISCONNECTED" {
		t.Fatalf("unexpected expired after disconnect: %+v", exp3)
	}
}
