package pluginhost_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health/grpc_health_v1"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/clock"
)

type fakePluginClient struct {
	simulsysv1.ProblemPluginServiceClient
	manifestJSON []byte
	evalFn       func(ctx context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error)
}

func (c *fakePluginClient) GetManifest(_ context.Context, _ *simulsysv1.GetManifestRequest, _ ...grpc.CallOption) (*simulsysv1.GetManifestResponse, error) {
	return &simulsysv1.GetManifestResponse{ManifestJson: c.manifestJSON}, nil
}

func (c *fakePluginClient) EvaluateSingleShot(ctx context.Context, req *simulsysv1.EvaluateSingleShotRequest, _ ...grpc.CallOption) (*simulsysv1.EvaluateSingleShotResponse, error) {
	if c.evalFn != nil {
		return c.evalFn(ctx, req)
	}
	return &simulsysv1.EvaluateSingleShotResponse{}, nil
}

type fakeHealthClient struct {
	grpc_health_v1.HealthClient
	serving atomic.Bool
}

func (c *fakeHealthClient) Check(_ context.Context, _ *grpc_health_v1.HealthCheckRequest, _ ...grpc.CallOption) (*grpc_health_v1.HealthCheckResponse, error) {
	st := grpc_health_v1.HealthCheckResponse_NOT_SERVING
	if c.serving.Load() {
		st = grpc_health_v1.HealthCheckResponse_SERVING
	}
	return &grpc_health_v1.HealthCheckResponse{Status: st}, nil
}

type fakeProcHandle struct {
	genID      uint64
	pid        int
	health     *fakeHealthClient
	exited     atomic.Bool
	exitOnce   sync.Once
	waitDone   chan error
	crashReady chan struct{} // closed when crashed to unblock in-flight fake RPCs
}

func (p *fakeProcHandle) crash(err error) {
	p.exitOnce.Do(func() {
		p.exited.Store(true)
		close(p.crashReady)
		p.waitDone <- err
	})
}

type fakeProcessLauncher struct {
	mu           sync.Mutex
	launchCount  int
	nextPID      int
	procs        []*fakeProcHandle
	onLaunch     func(spec pluginhost.LaunchSpec) (*fakeProcHandle, []byte, func(context.Context, *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error), error)
}

func (l *fakeProcessLauncher) Launch(_ context.Context, spec pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
	l.mu.Lock()
	l.launchCount++
	l.nextPID++
	pid := 10000 + l.nextPID
	cb := l.onLaunch
	l.mu.Unlock()

	var (
		fp          *fakeProcHandle
		manifestRaw []byte
		evalFn      func(context.Context, *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error)
	)
	if cb != nil {
		var err error
		fp, manifestRaw, evalFn, err = cb(spec)
		if err != nil {
			return nil, err
		}
	}
	if fp == nil {
		hc := &fakeHealthClient{}
		hc.serving.Store(true)
		fp = &fakeProcHandle{
			genID:      spec.GenID,
			pid:        pid,
			health:     hc,
			waitDone:   make(chan error, 1),
			crashReady: make(chan struct{}),
		}
	}
	if len(manifestRaw) == 0 {
		manifestRaw, _ = json.Marshal(map[string]any{
			"plugin_id":          spec.Package.Manifest.PluginID,
			"version":            spec.Package.Manifest.Version,
			"plugin_api_version": spec.Package.Manifest.PluginAPIVersion,
			"execution_mode":     spec.Package.Manifest.ExecutionMode,
		})
	}

	l.mu.Lock()
	l.procs = append(l.procs, fp)
	l.mu.Unlock()

	stopFn := func() {
		fp.crash(nil)
	}
	return &pluginhost.LaunchedProcess{
		PID:          fp.pid,
		PluginClient: &fakePluginClient{manifestJSON: manifestRaw, evalFn: evalFn},
		HealthClient: fp.health,
		WaitDone:     fp.waitDone,
		Exited:       fp.exited.Load,
		RequestStop:  stopFn,
		ForceKill:    stopFn,
		Cleanup:      func() {},
	}, nil
}

func (l *fakeProcessLauncher) latestProc() *fakeProcHandle {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.procs) == 0 {
		return nil
	}
	return l.procs[len(l.procs)-1]
}

func (l *fakeProcessLauncher) launches() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.launchCount
}

func fakeTestPackage(pluginID, version string) pluginhost.PluginPackage {
	return pluginhost.PluginPackage{
		Manifest: pluginhost.PackageManifest{
			PluginID:         pluginID,
			Version:          version,
			PluginAPIVersion: "v1",
			ExecutionMode:    "single_shot",
			BaseCapabilities: []string{"plugin:" + pluginID + "@^1.0"},
		},
		Runtime: pluginhost.PackageRuntime{
			StartupTimeoutMs: 5000,
		},
	}
}

func waitCondition(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not satisfied within 2s")
}

func TestSupervisorState_RPCOpenedCircuitImmediatelyArmsCooldown_AndHalfOpenReopenReArms(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	reg := pluginhost.NewRegistry([]string{"fake.rpc"})
	reg.SetClock(clk)
	reg.SetCircuitConfig(3, 30*time.Second)

	launcher := &fakeProcessLauncher{}
	ctx := context.Background()
	_, err := reg.StartSupervisedPackage(ctx, fakeTestPackage("fake.rpc", "1.0.0"), pluginhost.ExternalStartConfig{
		// Deliberately huge health probe interval (1h) so ONLY cooldownTimer can drive open -> half_open!
		HealthProbeInterval: time.Hour,
		Launcher:            launcher,
	})
	if err != nil {
		t.Fatalf("StartSupervisedPackage: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	// 1. Trigger 3 consecutive RPC-level infra failures while the process remains alive.
	for i := 1; i <= 3; i++ {
		h, ok := reg.AcquireExecution("fake.rpc", "1.0.0")
		if !ok {
			t.Fatalf("AcquireExecution #%d failed unexpectedly", i)
		}
		h.RecordInfraFailure("PLUGIN_TIMEOUT")
		h.Release()
	}
	if st, errs := reg.CircuitStats("fake.rpc", "1.0.0"); st != pluginhost.CircuitStateOpen || errs != 3 {
		t.Fatalf("expected open(3) after 3 RPC failures, got %s(%d)", st, errs)
	}

	// Advance FakeClock by exact 30s cooldown (nowhere near 1h healthTicker):
	// circuit MUST transition immediately to half_open because RPC open armed cooldownTimer!
	clk.Advance(30 * time.Second)
	waitCondition(t, func() bool {
		st, _ := reg.CircuitStats("fake.rpc", "1.0.0")
		return st == pluginhost.CircuitStateHalfOpen
	})

	// 2. Half-open probe fails -> re-opens circuit AND must re-arm cooldownTimer immediately!
	probe1, ok := reg.AcquireExecution("fake.rpc", "1.0.0")
	if !ok {
		t.Fatal("expected single half_open probe admission")
	}
	if _, ok2 := reg.AcquireExecution("fake.rpc", "1.0.0"); ok2 {
		t.Fatal("expected second concurrent half_open call to be rejected")
	}
	probe1.RecordInfraFailure("TRANSIENT_INFRA_ERROR")
	probe1.Release()

	if st, _ := reg.CircuitStats("fake.rpc", "1.0.0"); st != pluginhost.CircuitStateOpen {
		t.Fatalf("expected immediate re-open on failed half_open probe, got %s", st)
	}

	clk.Advance(30 * time.Second)
	waitCondition(t, func() bool {
		st, _ := reg.CircuitStats("fake.rpc", "1.0.0")
		return st == pluginhost.CircuitStateHalfOpen
	})

	// 3. Second half-open probe succeeds -> closes circuit.
	probe2, ok := reg.AcquireExecution("fake.rpc", "1.0.0")
	if !ok {
		t.Fatal("expected second half_open probe admission")
	}
	probe2.RecordSuccess()
	probe2.Release()
	if st, errs := reg.CircuitStats("fake.rpc", "1.0.0"); st != pluginhost.CircuitStateClosed || errs != 0 {
		t.Fatalf("expected closed(0) after probe success, got %s(%d)", st, errs)
	}
}

func TestSupervisorState_GenerationCrashDeduplication_ConcurrentRPCsAndExit(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	reg := pluginhost.NewRegistry([]string{"fake.crash"})
	reg.SetClock(clk)
	reg.SetCircuitConfig(3, 30*time.Second)

	const concurrentCalls = 5
	var inFlight atomic.Int32
	allInFlight := make(chan struct{})

	launcher := &fakeProcessLauncher{
		onLaunch: func(spec pluginhost.LaunchSpec) (*fakeProcHandle, []byte, func(context.Context, *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error), error) {
			hc := &fakeHealthClient{}
			hc.serving.Store(true)
			fp := &fakeProcHandle{
				genID:      spec.GenID,
				pid:        20000 + int(spec.GenID),
				health:     hc,
				waitDone:   make(chan error, 1),
				crashReady: make(chan struct{}),
			}
			evalFn := func(ctx context.Context, _ *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
				if inFlight.Add(1) == concurrentCalls {
					close(allInFlight)
				}
				select {
				case <-fp.crashReady:
					return nil, errors.New("transport EOF: process died")
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return fp, nil, evalFn, nil
		},
	}

	sup, err := reg.StartSupervisedPackage(context.Background(), fakeTestPackage("fake.crash", "1.0.0"), pluginhost.ExternalStartConfig{
		HealthProbeInterval: time.Hour,
		Launcher:            launcher,
	})
	if err != nil {
		t.Fatalf("StartSupervisedPackage: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	var wg sync.WaitGroup
	cats := make([]string, concurrentCalls)
	errs := make([]error, concurrentCalls)
	for i := range concurrentCalls {
		h, ok := reg.AcquireExecution("fake.crash", "1.0.0")
		if !ok {
			t.Fatalf("AcquireExecution #%d failed", i)
		}
		wg.Add(1)
		go func(idx int, handle *pluginhost.ExecutionHandle) {
			defer wg.Done()
			defer handle.Release()
			_, callErr := handle.Plugin().EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{})
			errs[idx] = callErr
			cats[idx] = handle.RecordRPCError(callErr)
		}(i, h)
	}

	<-allInFlight
	launcher.latestProc().crash(errors.New("signal: killed"))
	wg.Wait()

	waitCondition(t, func() bool { return sup.CurrentPID() == 0 })

	for i := range concurrentCalls {
		if !errors.Is(errs[i], pluginhost.ErrPluginProcessCrashed) {
			t.Fatalf("call %d: expected ErrPluginProcessCrashed, got %v", i, errs[i])
		}
		if cats[i] != "PLUGIN_CRASH" {
			t.Fatalf("call %d: expected category PLUGIN_CRASH, got %q", i, cats[i])
		}
	}

	// All 5 concurrent RPC errors + superviseLoop exit for genID=1 MUST count as exactly 1 failure!
	if st, fails := reg.CircuitStats("fake.crash", "1.0.0"); st != pluginhost.CircuitStateClosed || fails != 1 {
		t.Fatalf("expected closed(1) via generation deduplication, got %s(%d)", st, fails)
	}
}

func TestSupervisorState_BackoffExponentialCapReset_AndRestartManifestQuarantine(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	reg := pluginhost.NewRegistry([]string{"fake.backoff"})
	reg.SetClock(clk)
	reg.SetCircuitConfig(20, 30*time.Second)

	var mode atomic.Int32 // 0=ok, 1=fail-launch, 2=tamper-manifest
	launcher := &fakeProcessLauncher{
		onLaunch: func(spec pluginhost.LaunchSpec) (*fakeProcHandle, []byte, func(context.Context, *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error), error) {
			switch mode.Load() {
			case 1:
				return nil, nil, nil, fmt.Errorf("simulated launch failure gen=%d", spec.GenID)
			case 2:
				tampered, _ := json.Marshal(map[string]any{
					"plugin_id":          spec.Package.Manifest.PluginID,
					"version":            "9.9.9",
					"plugin_api_version": "v1",
				})
				return nil, tampered, nil, nil
			default:
				return nil, nil, nil, nil
			}
		},
	}

	sup, err := reg.StartSupervisedPackage(context.Background(), fakeTestPackage("fake.backoff", "1.0.0"), pluginhost.ExternalStartConfig{
		HealthProbeInterval: time.Hour,
		Launcher:            launcher,
	})
	if err != nil {
		t.Fatalf("StartSupervisedPackage: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	// 1. Crash gen 1 and fail subsequent launches so backoff steps 1s -> 2s -> 4s -> 8s -> 16s -> 30s -> 30s.
	mode.Store(1)
	launcher.latestProc().crash(errors.New("crash gen 1"))
	waitCondition(t, func() bool { return sup.CurrentPID() == 0 })

	wantDelays := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
	}
	wantNextBackoff := []time.Duration{
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for i, delay := range wantDelays {
		before := launcher.launches()
		clk.Advance(delay)
		waitCondition(t, func() bool { return launcher.launches() > before })
		waitCondition(t, func() bool { return sup.Backoff() == wantNextBackoff[i] })
	}

	// 2. Allow next restart to succeed -> healthy RPC resets backoff back to 1s!
	mode.Store(0)
	clk.Advance(30 * time.Second)
	waitCondition(t, func() bool { return sup.CurrentPID() > 0 })

	h, ok := reg.AcquireExecution("fake.backoff", "1.0.0")
	if !ok {
		t.Fatal("AcquireExecution after recovery failed")
	}
	if _, err := h.Plugin().EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{}); err != nil {
		t.Fatalf("healthy EvaluateSingleShot failed: %v", err)
	}
	h.RecordSuccess()
	h.Release()
	if got := sup.Backoff(); got != pluginhost.InitialRestartBackoff {
		t.Fatalf("expected backoff reset to %v after healthy RPC, got %v", pluginhost.InitialRestartBackoff, got)
	}

	// 3. Crash and return tampered manifest on restart -> immediate quarantine & removal from Registry.
	mode.Store(2)
	launcher.latestProc().crash(errors.New("crash before tamper"))
	waitCondition(t, func() bool { return sup.CurrentPID() == 0 })

	clk.Advance(1 * time.Second)
	waitCondition(t, func() bool { return sup.Quarantined() })
	if _, _, ok := reg.LookupEnabled("fake.backoff", "1.0.0"); ok {
		t.Fatal("expected quarantined plugin to be removed from Registry")
	}
}
