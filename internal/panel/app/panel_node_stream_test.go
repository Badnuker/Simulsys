package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pool"
	"simulsys/internal/testkit"
)

func TestPanel_ConnectHandshake_ThreePools_And5sZeroDBWriteHeartbeats(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Start a real Judge Node with explicit 3-class Execution Class capacities.
	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-alpha"
		cfg.Capabilities = []string{"plugin:builtin.objective@^1.0", "arch:amd64"}
		cfg.PoolCapacity = pool.Capacity{
			LightweightSlots:       12,
			IsolatedSingleSlots:    2,
			IsolatedSingleMemoryMB: 2048,
			HeavyParallelCPUCores:  8,
			HeavyParallelMemoryMB:  16384,
		}
	})

	// Wait until node appears online via Admin GET /api/v1/admin/nodes.
	type nodeListItem struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		Status           string `json:"status"`
		Online           bool   `json:"online"`
		HeartbeatCount   int64  `json:"heartbeat_count"`
		Capabilities     []string `json:"capabilities"`
		TotalCapacity    struct {
			LightweightSlots       int32 `json:"lightweight_slots"`
			IsolatedSingleSlots    int32 `json:"isolated_single_slots"`
			IsolatedSingleMemoryMB int64 `json:"isolated_single_memory_mb"`
			HeavyParallelCPUCores  int32 `json:"heavy_parallel_cpu_cores"`
			HeavyParallelMemoryMB  int64 `json:"heavy_parallel_memory_mb"`
		} `json:"total_capacity"`
		AvailableCredits struct {
			LightweightSlots       int32 `json:"lightweight_slots"`
			IsolatedSingleSlots    int32 `json:"isolated_single_slots"`
			IsolatedSingleMemoryMB int64 `json:"isolated_single_memory_mb"`
			HeavyParallelCPUCores  int32 `json:"heavy_parallel_cpu_cores"`
			HeavyParallelMemoryMB  int64 `json:"heavy_parallel_memory_mb"`
		} `json:"available_credits"`
		Telemetry struct {
			FreeDiskBytes int64 `json:"free_disk_bytes"`
			DiskRedline   bool  `json:"disk_redline"`
		} `json:"telemetry"`
	}
	fetchNodes := func() []nodeListItem {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/nodes", nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/admin/nodes failed: %d", resp.StatusCode)
		}
		var body struct {
			Nodes []nodeListItem `json:"nodes"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode nodes list: %v", err)
		}
		return body.Nodes
	}

	var initial nodeListItem
	waitEventually(t, 5*time.Second, func() bool {
		nodes := fetchNodes()
		if len(nodes) == 1 && nodes[0].Online {
			initial = nodes[0]
			return true
		}
		return false
	})

	if initial.ID != nh.NodeID().String() || initial.Name != "node-alpha" || initial.Status != "active" {
		t.Fatalf("unexpected node metadata: %+v", initial)
	}
	if initial.TotalCapacity.LightweightSlots != 12 ||
		initial.TotalCapacity.IsolatedSingleSlots != 2 ||
		initial.TotalCapacity.IsolatedSingleMemoryMB != 2048 ||
		initial.TotalCapacity.HeavyParallelCPUCores != 8 ||
		initial.TotalCapacity.HeavyParallelMemoryMB != 16384 {
		t.Fatalf("unexpected 3-pool total capacity: %+v", initial.TotalCapacity)
	}

	// Capture updated_at and PostgreSQL write counters on judge_nodes BEFORE steady-state heartbeats.
	ctx := context.Background()
	var updatedBefore time.Time
	var tupUpdBefore int64
	if err := h.DB.Pool.QueryRow(ctx, `SELECT updated_at FROM judge_nodes WHERE id = $1`, nh.NodeID()).Scan(&updatedBefore); err != nil {
		t.Fatalf("query judge_nodes.updated_at: %v", err)
	}
	if err := h.DB.Pool.QueryRow(ctx, `SELECT COALESCE(n_tup_upd, 0) FROM pg_stat_user_tables WHERE relname = 'judge_nodes'`).Scan(&tupUpdBefore); err != nil {
		t.Fatalf("query pg_stat_user_tables: %v", err)
	}

	// Occupy 3 lightweight slots + 1 isolated_single slot in the Judge Node pool so heartbeat reports updated credits.
	if _, err := nh.Node.Pool().Acquire("lease-lw-1", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 3}); err != nil {
		t.Fatalf("acquire lightweight: %v", err)
	}
	if _, err := nh.Node.Pool().Acquire("lease-iso-1", simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE, &simulsysv1.ResourceBudget{MemoryMb: 512}); err != nil {
		t.Fatalf("acquire isolated_single: %v", err)
	}

	// Advance FakeClock through 3 consecutive 5-second heartbeat cycles.
	for i := 1; i <= 3; i++ {
		h.Clock.Advance(5 * time.Second)
		wantCount := int64(i)
		waitEventually(t, 3*time.Second, func() bool {
			nodes := fetchNodes()
			return len(nodes) == 1 && nodes[0].HeartbeatCount >= wantCount
		})
	}

	// Verify in-memory live credits updated on Panel without any DB write!
	nodes := fetchNodes()
	if nodes[0].AvailableCredits.LightweightSlots != 9 || nodes[0].AvailableCredits.IsolatedSingleSlots != 1 {
		t.Fatalf("expected live available credits lw=9 iso=1, got %+v", nodes[0].AvailableCredits)
	}
	if nodes[0].Telemetry.FreeDiskBytes <= 0 {
		t.Fatalf("expected positive free_disk_bytes telemetry, got %+v", nodes[0].Telemetry)
	}

	// Assert ZERO PostgreSQL writes on judge_nodes across all 3 heartbeats!
	var updatedAfter time.Time
	var tupUpdAfter int64
	if err := h.DB.Pool.QueryRow(ctx, `SELECT updated_at FROM judge_nodes WHERE id = $1`, nh.NodeID()).Scan(&updatedAfter); err != nil {
		t.Fatalf("query judge_nodes.updated_at after heartbeats: %v", err)
	}
	if !updatedAfter.Equal(updatedBefore) {
		t.Fatalf("steady-state 5s heartbeats MUST NOT write to judge_nodes (updated_at changed %s -> %s)", updatedBefore, updatedAfter)
	}
	if err := h.DB.Pool.QueryRow(ctx, `SELECT COALESCE(n_tup_upd, 0) FROM pg_stat_user_tables WHERE relname = 'judge_nodes'`).Scan(&tupUpdAfter); err != nil {
		t.Fatalf("query pg_stat_user_tables after heartbeats: %v", err)
	}
	if tupUpdAfter != tupUpdBefore {
		t.Fatalf("steady-state 5s heartbeats triggered PostgreSQL updates on judge_nodes: before=%d after=%d", tupUpdBefore, tupUpdAfter)
	}

	// Release leases cleanly.
	nh.Node.Pool().Release("lease-lw-1")
	nh.Node.Pool().Release("lease-iso-1")
}

func waitEventually(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}
