package broker_test

import (
	"slices"
	"testing"

	"simulsys/internal/node/broker"
)

func TestCPUSetPool_ParseAndExclusiveAllocation(t *testing.T) {
	// Empty config -> no cpuSetLimit assigned (compatible with local dev / default containers).
	emptyPool, err := broker.NewCPUSetPool("", "")
	if err != nil {
		t.Fatalf("NewCPUSetPool empty: %v", err)
	}
	if emptyPool.Enabled() {
		t.Fatal("expected empty CPUSetPool to be disabled")
	}
	if cpu, err := emptyPool.Acquire("lease-1"); err != nil || cpu != "" {
		t.Fatalf("expected empty cpu allocation, got (%q, %v)", cpu, err)
	}

	// Non-empty config with ranges & pipe proxy CPU.
	pool, err := broker.NewCPUSetPool("0, 2, 4-5", "1")
	if err != nil {
		t.Fatalf("NewCPUSetPool: %v", err)
	}
	if !pool.Enabled() {
		t.Fatal("expected CPUSetPool enabled")
	}
	if got := pool.CPUs(); !slices.Equal(got, []string{"0", "2", "4", "5"}) {
		t.Fatalf("CPUs()=%v, want [0 2 4 5]", got)
	}
	if pool.PipeProxyCPU() != "1" {
		t.Fatalf("PipeProxyCPU()=%q, want 1", pool.PipeProxyCPU())
	}

	// Deterministic exclusive allocation per isolated_single lease.
	c1, err := pool.Acquire("lease-a")
	if err != nil || c1 != "0" {
		t.Fatalf("Acquire lease-a: got (%q, %v), want (0, nil)", c1, err)
	}
	c2, err := pool.Acquire("lease-b")
	if err != nil || c2 != "2" {
		t.Fatalf("Acquire lease-b: got (%q, %v), want (2, nil)", c2, err)
	}
	c3, err := pool.Acquire("lease-c")
	if err != nil || c3 != "4" {
		t.Fatalf("Acquire lease-c: got (%q, %v), want (4, nil)", c3, err)
	}
	c4, err := pool.Acquire("lease-d")
	if err != nil || c4 != "5" {
		t.Fatalf("Acquire lease-d: got (%q, %v), want (5, nil)", c4, err)
	}
	if _, err := pool.Acquire("lease-e"); err == nil {
		t.Fatal("expected error when all isolated CPUs are occupied")
	}

	// Releasing lease-b returns core "2" exclusively for next acquire.
	pool.Release("lease-b")
	c5, err := pool.Acquire("lease-e")
	if err != nil || c5 != "2" {
		t.Fatalf("Acquire after release: got (%q, %v), want (2, nil)", c5, err)
	}

	// Reject malformed CPU specs.
	for _, bad := range []string{"-1", "abc", "5-2", "1,1", "2-"} {
		if _, err := broker.NewCPUSetPool(bad, ""); err == nil {
			t.Fatalf("expected invalid isolated CPUs %q to be rejected", bad)
		}
	}
	if _, err := broker.NewCPUSetPool("0,2", "bad"); err == nil {
		t.Fatal("expected invalid pipe proxy CPU to be rejected")
	}
}
