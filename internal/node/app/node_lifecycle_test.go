package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/testkit"
)

func TestJudgeNode_TransportGuard_RejectsRemoteInsecureTarget(t *testing.T) {
	badTargets := []string{
		"192.168.1.20:2078",
		"10.0.0.5:2078",
		"203.0.113.10:2078",
		"panel.example.com:2078",
	}
	for _, target := range badTargets {
		cfg := nodeconfig.DefaultNodeConfig()
		cfg.PanelAddr = target
		cfg.LocalInsecureTransport = true
		if _, err := nodeapp.NewJudgeNode(cfg); err == nil {
			t.Fatalf("expected NewJudgeNode to reject insecure remote PanelAddr %q", target)
		}
	}
}

func TestJudgeNode_OpsProbes_HealthzAndReadyz_ChecksDiskAndDirs(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	var fakeFreeBytes atomic.Uint64
	fakeFreeBytes.Store(512 * 1024 * 1024) // 512 MiB

	extraDir := filepath.Join(t.TempDir(), "datasets")
	if err := os.MkdirAll(extraDir, 0o750); err != nil {
		t.Fatalf("mkdir extraDir: %v", err)
	}

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "probe-node"
		cfg.DataDir = extraDir
		cfg.MinFreeDiskBytes = 100 * 1024 * 1024 // 100 MiB
	}, nodeapp.WithFreeDiskFunc(func(string) (uint64, error) {
		return fakeFreeBytes.Load(), nil
	}))

	// 1. /healthz -> 200 OK.
	hz := nh.OpsGET(t, "/healthz")
	hz.Body.Close()
	if hz.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", hz.StatusCode)
	}

	// 2. /readyz -> 200 OK with all checks ok.
	rz := nh.OpsGET(t, "/readyz")
	var readyBody struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	_ = json.NewDecoder(rz.Body).Decode(&readyBody)
	rz.Body.Close()
	if rz.StatusCode != http.StatusOK {
		t.Fatalf("expected /readyz 200, got %d body=%+v", rz.StatusCode, readyBody)
	}
	for _, key := range []string{"control_stream", "local_dirs", "disk_space", "draining"} {
		if readyBody.Checks[key] != "ok" {
			t.Fatalf("expected readyz check %q=ok, got %+v", key, readyBody.Checks)
		}
	}

	// 3. Low disk space flips /readyz to 503 while /healthz stays 200.
	fakeFreeBytes.Store(10 * 1024 * 1024) // 10 MiB < 100 MiB minimum
	rzLow := nh.OpsGET(t, "/readyz")
	var lowBody struct {
		Checks map[string]string `json:"checks"`
	}
	_ = json.NewDecoder(rzLow.Body).Decode(&lowBody)
	rzLow.Body.Close()
	if rzLow.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 on low disk space, got %d (%+v)", rzLow.StatusCode, lowBody)
	}
	hzLow := nh.OpsGET(t, "/healthz")
	hzLow.Body.Close()
	if hzLow.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200 on low disk space, got %d", hzLow.StatusCode)
	}
	fakeFreeBytes.Store(512 * 1024 * 1024)

	// 3b. Explicit Pool.SetDiskRedline(true) withdraws Credit in heartbeat without background watermark polling.
	nh.Node.Pool().SetDiskRedline(true)
	waitCond(t, 2*time.Second, func() bool {
		h.Clock.Advance(5 * time.Second)
		node, ok := h.Panel.NodeControl().GetLiveNode(nh.NodeID())
		if !ok || !node.DiskRedline {
			return false
		}
		credits := node.AvailableCredits
		return credits.GetLightweightSlots() == 0 && credits.GetIsolatedSingleSlots() == 0 &&
			credits.GetIsolatedSingleMemoryMb() == 0 && credits.GetHeavyParallelCpuCores() == 0 && credits.GetHeavyParallelMemoryMb() == 0
	})
	nh.Node.Pool().SetDiskRedline(false)
	waitCond(t, 2*time.Second, func() bool {
		h.Clock.Advance(5 * time.Second)
		node, ok := h.Panel.NodeControl().GetLiveNode(nh.NodeID())
		return ok && !node.DiskRedline && node.AvailableCredits.GetLightweightSlots() > 0
	})

	// 4. Missing local dir flips /readyz to 503.
	if err := os.Remove(extraDir); err != nil {
		t.Fatalf("remove extraDir: %v", err)
	}
	rzDir := nh.OpsGET(t, "/readyz")
	rzDir.Body.Close()
	if rzDir.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 when local dir missing, got %d", rzDir.StatusCode)
	}
}

func TestJudgeNode_GracefulDrain_ZeroCredits_WaitsForInflight_AndDrainTimeout(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Part A: In-flight Work Unit finishes before drain_timeout.
	nh1 := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "drain-node-1"
		cfg.DrainTimeout = 30 * time.Second
	})

	if _, err := nh1.Node.Pool().Acquire("inflight-lease-1", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("acquire inflight lease: %v", err)
	}

	drainDone := make(chan error, 1)
	go func() {
		drainDone <- nh1.Node.Shutdown(context.Background())
	}()

	// Verify Judge Node immediately sends Credit=0 to Panel AND /readyz returns 503 while waiting for in-flight work.
	waitCond(t, 3*time.Second, func() bool {
		r := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/nodes", nil)
		defer r.Body.Close()
		var body struct {
			Nodes []struct {
				ID               string `json:"id"`
				AvailableCredits struct {
					LightweightSlots      int32 `json:"lightweight_slots"`
					IsolatedSingleSlots   int32 `json:"isolated_single_slots"`
					HeavyParallelCPUCores int32 `json:"heavy_parallel_cpu_cores"`
				} `json:"available_credits"`
			} `json:"nodes"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, n := range body.Nodes {
			if n.ID == nh1.NodeID().String() {
				return n.AvailableCredits.LightweightSlots == 0 &&
					n.AvailableCredits.IsolatedSingleSlots == 0 &&
					n.AvailableCredits.HeavyParallelCPUCores == 0
			}
		}
		return false
	})

	rz := nh1.OpsGET(t, "/readyz")
	rz.Body.Close()
	if rz.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 while draining, got %d", rz.StatusCode)
	}

	select {
	case err := <-drainDone:
		t.Fatalf("expected Shutdown to wait for in-flight Work Unit before exiting, exited early with: %v", err)
	case <-time.After(80 * time.Millisecond):
	}

	// Complete in-flight Work Unit -> Shutdown finishes cleanly!
	nh1.Node.Pool().Release("inflight-lease-1")
	select {
	case err := <-drainDone:
		if err != nil {
			t.Fatalf("expected clean graceful drain exit, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Shutdown to complete after in-flight Work Unit finished")
	}

	// Part B: Hung Work Unit exceeds drain_timeout (driven deterministically by FakeClock) -> exits cleanly.
	nh2 := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "drain-node-2"
		cfg.DrainTimeout = 10 * time.Second
	})
	if _, err := nh2.Node.Pool().Acquire("hung-lease-1", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("acquire hung lease: %v", err)
	}

	drainDone2 := make(chan error, 1)
	go func() {
		drainDone2 <- nh2.Node.Shutdown(context.Background())
	}()

	waitCond(t, 2*time.Second, func() bool {
		return nh2.Node.Pool().IsDraining()
	})
	// Advance FakeClock past 10s drain_timeout -> Shutdown must finish promptly.
	h.Clock.Advance(10*time.Second + time.Millisecond)
	select {
	case err := <-drainDone2:
		if err != nil {
			t.Fatalf("expected clean exit after drain_timeout, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown hung past drain_timeout")
	}
}

func TestJudgeNode_PersistsCredentialAcrossRestartWithoutReEnrolling(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "persist-node"
	})
	origID := nh.NodeID()
	workDir := nh.WorkDir

	if err := nh.Node.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown first node instance: %v", err)
	}

	// Start a second JudgeNode instance pointing at the same WorkDir WITHOUT EnrollmentToken.
	cfg2 := nodeconfig.DefaultNodeConfig()
	cfg2.PanelAddr = h.ControlAddr()
	cfg2.OpsAddr = "127.0.0.1:0"
	cfg2.WorkDir = workDir
	cfg2.NodeName = "persist-node"
	cfg2.LocalInsecureTransport = true
	cfg2.MinFreeDiskBytes = 1024

	node2, err := nodeapp.NewJudgeNode(cfg2, nodeapp.WithClock(h.Clock))
	if err != nil {
		t.Fatalf("NewJudgeNode restart: %v", err)
	}
	if err := node2.Start(context.Background()); err != nil {
		t.Fatalf("Start restarted JudgeNode: %v", err)
	}
	defer node2.Shutdown(context.Background())

	waitCond(t, 3*time.Second, func() bool {
		return node2.Agent().IsConnected()
	})
	if node2.NodeID() != origID {
		t.Fatalf("expected restarted node to preserve node_id %s, got %s", origID, node2.NodeID())
	}
}

func waitCond(t *testing.T, timeout time.Duration, fn func() bool) {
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
