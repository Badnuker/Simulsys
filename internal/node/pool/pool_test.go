package pool_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pool"
)

func TestParseAndNormalizeCPUList(t *testing.T) {
	cpus, err := pool.ParseCPUList("")
	if err != nil || len(cpus) != 0 {
		t.Fatalf("empty ParseCPUList: got (%v, %v)", cpus, err)
	}
	cpus, err = pool.ParseCPUList("0, 2, 4-5")
	if err != nil || !slices.Equal(cpus, []string{"0", "2", "4", "5"}) {
		t.Fatalf("ParseCPUList(0, 2, 4-5): got (%v, %v)", cpus, err)
	}
	norm, err := pool.NormalizeCPUList(" 1, 3-4 ")
	if err != nil || norm != "1,3,4" {
		t.Fatalf("NormalizeCPUList: got (%q, %v)", norm, err)
	}

	for _, bad := range []string{"-1", "abc", "5-2", "1,1", "2-", "0,,1"} {
		if _, err := pool.ParseCPUList(bad); err == nil {
			t.Fatalf("expected invalid CPU spec %q to be rejected", bad)
		}
	}
}

func TestPool_IsolatedSingle_AtomicExclusiveCPUAllocation(t *testing.T) {
	// Reject fewer isolated CPUs than isolated_single_slots at construction time.
	if _, err := pool.NewWithIsolatedCPUs(pool.Capacity{IsolatedSingleSlots: 3, IsolatedSingleMemoryMB: 1024}, "0,2"); err == nil {
		t.Fatal("expected error when isolated CPU count < IsolatedSingleSlots")
	}

	// Empty isolatedSpec -> no cpuSetLimit assigned.
	unpinned, err := pool.NewWithIsolatedCPUs(pool.Capacity{IsolatedSingleSlots: 1, IsolatedSingleMemoryMB: 1024}, "")
	if err != nil {
		t.Fatalf("NewWithIsolatedCPUs empty: %v", err)
	}
	grant, err := unpinned.Acquire("lease-u1", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, &simulsysv1.ResourceBudget{MemoryMb: 256})
	if err != nil || grant.CPUSet != "" {
		t.Fatalf("expected empty CPUSet when unconfigured, got (%+v, %v)", grant, err)
	}
	unpinned.Release("lease-u1")

	// Deterministic exclusive core assignment coupled atomically to isolated_single slots.
	p, err := pool.NewWithIsolatedCPUs(pool.Capacity{
		IsolatedSingleSlots:    4,
		IsolatedSingleMemoryMB: 4096,
	}, "0, 2, 4-5")
	if err != nil {
		t.Fatalf("NewWithIsolatedCPUs: %v", err)
	}
	if got := p.IsolatedCPUs(); !slices.Equal(got, []string{"0", "2", "4", "5"}) {
		t.Fatalf("IsolatedCPUs()=%v, want [0 2 4 5]", got)
	}

	budget := &simulsysv1.ResourceBudget{MemoryMb: 512}
	g1, err := p.Acquire("lease-a", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget)
	if err != nil || g1.CPUSet != "0" {
		t.Fatalf("lease-a: got (%+v, %v), want cpu 0", g1, err)
	}
	g2, err := p.Acquire("lease-b", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget)
	if err != nil || g2.CPUSet != "2" {
		t.Fatalf("lease-b: got (%+v, %v), want cpu 2", g2, err)
	}
	g3, err := p.Acquire("lease-c", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget)
	if err != nil || g3.CPUSet != "4" {
		t.Fatalf("lease-c: got (%+v, %v), want cpu 4", g3, err)
	}
	g4, err := p.Acquire("lease-d", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget)
	if err != nil || g4.CPUSet != "5" {
		t.Fatalf("lease-d: got (%+v, %v), want cpu 5", g4, err)
	}
	if _, err := p.Acquire("lease-e", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget); !errors.Is(err, pool.ErrInsufficientCapacity) {
		t.Fatalf("expected ErrInsufficientCapacity when all isolated slots occupied, got %v", err)
	}

	// Releasing lease-b atomically frees both the isolated_single slot and physical core "2".
	p.Release("lease-b")
	g5, err := p.Acquire("lease-e", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, budget)
	if err != nil || g5.CPUSet != "2" {
		t.Fatalf("lease-e after releasing lease-b: got (%+v, %v), want cpu 2", g5, err)
	}
}

func TestPool_ValidationSlots_IsolatedFromActiveLeaseIDs_AndTrackedByDrainWaitIdle(t *testing.T) {
	p := pool.New(pool.Capacity{LightweightSlots: 2})

	if _, err := p.Acquire("same-id", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("Acquire lease: %v", err)
	}
	// Validation namespace is separate from Work Unit leases so identical IDs cannot collide.
	if err := p.AcquireValidation("same-id"); err != nil {
		t.Fatalf("AcquireValidation: %v", err)
	}

	// Both deduct lightweight credits, but ONLY the Work Unit lease appears in ActiveLeaseIDs / CreditSnapshot.
	credits, leases, draining, redline := p.CreditSnapshot()
	if draining || redline {
		t.Fatalf("unexpected flags draining=%v redline=%v", draining, redline)
	}
	if credits.GetLightweightSlots() != 0 {
		t.Fatalf("expected 0 available lightweight slots, got %d", credits.GetLightweightSlots())
	}
	if !slices.Equal(leases, []string{"same-id"}) {
		t.Fatalf("expected only Work Unit lease in CreditSnapshot, got %v", leases)
	}
	if p.InflightCount() != 2 {
		t.Fatalf("expected InflightCount=2 (1 lease + 1 validation), got %d", p.InflightCount())
	}

	// Exhausted lightweight pool rejects another validation slot.
	if err := p.AcquireValidation("val-2"); !errors.Is(err, pool.ErrInsufficientCapacity) {
		t.Fatalf("expected ErrInsufficientCapacity for val-2, got %v", err)
	}

	// Releasing the Work Unit lease leaves only the validation slot: ActiveLeaseIDs must be empty,
	// yet WaitIdle MUST keep waiting until the validation slot also releases.
	p.Release("same-id")
	if got := p.ActiveLeaseIDs(); len(got) != 0 {
		t.Fatalf("expected 0 ActiveLeaseIDs while only validation is active, got %v", got)
	}
	if p.AvailableCredits().GetLightweightSlots() != 1 {
		t.Fatalf("expected 1 lightweight credit remaining, got %d", p.AvailableCredits().GetLightweightSlots())
	}

	idleDone := make(chan error, 1)
	go func() {
		idleDone <- p.WaitIdle(context.Background())
	}()

	select {
	case err := <-idleDone:
		t.Fatalf("WaitIdle returned early while validation slot was still active: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	p.ReleaseValidation("same-id")
	select {
	case err := <-idleDone:
		if err != nil {
			t.Fatalf("WaitIdle returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitIdle did not unblock after validation release")
	}

	// Draining and disk redline immediately withdraw all credits and reject new validations.
	p.SetDraining(true)
	if p.AvailableCredits().GetLightweightSlots() != 0 {
		t.Fatal("expected 0 credits while draining")
	}
	if err := p.AcquireValidation("val-drain"); !errors.Is(err, pool.ErrNodeDraining) {
		t.Fatalf("expected ErrNodeDraining, got %v", err)
	}
	p.SetDraining(false)
	p.SetDiskRedline(true)
	if p.AvailableCredits().GetLightweightSlots() != 0 {
		t.Fatal("expected 0 credits on disk redline")
	}
	if err := p.AcquireValidation("val-redline"); !errors.Is(err, pool.ErrDiskRedline) {
		t.Fatalf("expected ErrDiskRedline, got %v", err)
	}
}
