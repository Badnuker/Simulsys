package pluginhost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/redact"
)

var (
	buildExtPluginOnce sync.Once
	extPluginBinPath   string
	extPluginBuildErr  error
)

func buildTestExtPlugin(t *testing.T) string {
	t.Helper()
	buildExtPluginOnce.Do(func() {
		dir, err := os.MkdirTemp("", "simulsys-extplugin-bin-*")
		if err != nil {
			extPluginBuildErr = err
			return
		}
		binName := "extplugin"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		out := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, "../../testkit/extplugin")
		if raw, err := cmd.CombinedOutput(); err != nil {
			extPluginBuildErr = errors.New("build extplugin failed: " + err.Error() + "\n" + string(raw))
			return
		}
		extPluginBinPath = out
	})
	if extPluginBuildErr != nil {
		t.Fatal(extPluginBuildErr)
	}
	return extPluginBinPath
}

func installTestPluginPackage(t *testing.T, pluginsDir, pluginID, version, mode string, extraArgs []string, startupTimeoutMs int64) string {
	t.Helper()
	binSrc := buildTestExtPlugin(t)
	pkgDir := filepath.Join(pluginsDir, pluginID, version)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "plugin"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	rawBin, err := os.ReadFile(binSrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, binName), rawBin, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(map[string]any{
		"plugin_id":          pluginID,
		"version":            version,
		"plugin_api_version": "v1",
		"execution_mode":     mode,
		"base_capabilities":  []string{"plugin:" + pluginID + "@^" + strings.Split(version, ".")[0] + "." + strings.Split(version, ".")[1]},
	})
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	rtObj := map[string]any{
		"command":            "./" + binName,
		"args":               extraArgs,
		"env_allowlist":      []string{"PATH", "TEST_ALLOWLISTED_VAR"},
		"working_dir_policy": "package_dir",
	}
	if startupTimeoutMs > 0 {
		rtObj["startup_timeout_ms"] = startupTimeoutMs
	}
	rtBytes, _ := json.Marshal(rtObj)
	if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), rtBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return pkgDir
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestSupervisor_BundledPluginsMissingDoesNotFallBackToVolume(t *testing.T) {
	user := t.TempDir()
	installTestPluginPackage(t, user, "ext.image", "1.0.0", "single_shot", nil, 10000)
	reg := pluginhost.NewRegistry([]string{"ext.image"})
	defer reg.Shutdown(context.Background())
	err := reg.StartExternalPlugins(t.Context(), pluginhost.ExternalStartConfig{
		BundledPluginsDir: t.TempDir(),
		PluginsDir:        user,
		WorkDir:           t.TempDir(),
	})
	if err == nil || !strings.Contains(err.Error(), "bundled") || len(reg.EnabledPluginInfos()) != 0 {
		t.Fatalf("expected a missing bundle error and no volume executor; err=%v, plugins=%v", err, reg.EnabledPluginInfos())
	}
}

func TestSupervisor_BundledMajorStaysReservedWithExactSelectors(t *testing.T) {
	bundled, user := t.TempDir(), t.TempDir()
	installTestPluginPackage(t, bundled, "ext.image", "1.0.0", "single_shot", nil, 10000)
	installTestPluginPackage(t, user, "ext.image", "1.1.0", "single_shot", nil, 10000)
	installTestPluginPackage(t, user, "ext.image", "2.0.0", "single_shot", nil, 10000)
	reg := pluginhost.NewRegistry([]string{"ext.image@1.1.0", "ext.image@2.0.0"})
	defer reg.Shutdown(context.Background())
	if err := reg.StartExternalPlugins(t.Context(), pluginhost.ExternalStartConfig{
		BundledPluginsDir: bundled,
		PluginsDir:        user,
		WorkDir:           t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	if infos := reg.EnabledPluginInfos(); len(infos) != 1 || infos[0].GetVersion() != "2.0.0" {
		t.Fatalf("expected only the independent major from the volume, got %v", infos)
	}
}

func TestSupervisor_BundledPluginsTakePrecedenceWithoutReplacingUserPackages(t *testing.T) {
	bundled, user := t.TempDir(), t.TempDir()
	installTestPluginPackage(t, bundled, "ext.image", "1.0.0", "single_shot", nil, 10000)
	stale := installTestPluginPackage(t, user, "ext.image", "1.0.0", "single_shot", []string{"--tamper-version=9.9.9"}, 10000)
	installTestPluginPackage(t, user, "ext.image", "1.1.0", "single_shot", nil, 10000)
	installTestPluginPackage(t, user, "ext.custom", "1.2.0", "single_shot", nil, 10000)

	reg := pluginhost.NewRegistry([]string{"ext.image", "ext.custom"})
	defer reg.Shutdown(context.Background())
	if err := reg.StartExternalPlugins(t.Context(), pluginhost.ExternalStartConfig{
		BundledPluginsDir: bundled,
		PluginsDir:        user,
		WorkDir:           t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	infos := reg.EnabledPluginInfos()
	if len(infos) != 2 || infos[0].GetPluginId() != "ext.custom" || infos[0].GetVersion() != "1.2.0" ||
		infos[1].GetPluginId() != "ext.image" || infos[1].GetVersion() != "1.0.0" {
		t.Fatalf("expected image executor and independent user plugin, got %v", infos)
	}
	if rt, err := os.ReadFile(filepath.Join(stale, "runtime.json")); err != nil || !bytes.Contains(rt, []byte("--tamper-version=9.9.9")) {
		t.Fatalf("old package was modified: %q, %v", rt, err)
	}
}

func TestSupervisor_Handshake_TamperRejection_CrashBackoff_CircuitBreaker_Logs_AndZeroOrphans(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	t.Setenv("TEST_ALLOWLISTED_VAR", "allowed-value-ok")
	t.Setenv("SIMULSYS_NODE_CREDENTIAL", "sim_node_must_not_leak")
	var logBuf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	pluginsDir := t.TempDir()
	workDir := t.TempDir()
	grandchildFile := filepath.Join(t.TempDir(), "grandchild.pid")

	// 1. Valid plugin (spawns a sleeping grandchild to prove zero orphans on Shutdown!).
	installTestPluginPackage(t, pluginsDir, "ext.good", "1.0.0", "single_shot",
		[]string{"--grandchild-pid-file=" + grandchildFile}, 10000)

	// 2. Tampered plugin (GetManifest returns wrong version -> MUST be killed & rejected!).
	installTestPluginPackage(t, pluginsDir, "ext.tampered", "1.0.0", "single_shot",
		[]string{"--tamper-version=9.9.9"}, 10000)

	// 3. Unenabled plugin (NOT in EnabledPlugins -> MUST never start!).
	unenabledMarker := filepath.Join(t.TempDir(), "unenabled.pid")
	installTestPluginPackage(t, pluginsDir, "ext.disabled", "1.0.0", "single_shot",
		[]string{"--grandchild-pid-file=" + unenabledMarker}, 10000)

	var stateChanges atomic.Int32
	reg := pluginhost.NewRegistry([]string{"ext.good", "ext.tampered"})
	reg.SetClock(clk)
	reg.SetLogger(logger)
	reg.SetOnStateChange(func() { stateChanges.Add(1) })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := reg.StartExternalPlugins(ctx, pluginhost.ExternalStartConfig{
		PluginsDir: pluginsDir,
		WorkDir:    workDir,
	}); err != nil {
		t.Fatalf("StartExternalPlugins failed: %v", err)
	}
	defer func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancelShut()
		_ = reg.Shutdown(shutCtx)
	}()

	// Verify ONLY ext.good is active; ext.tampered was rejected & killed; ext.disabled never started.
	infos := reg.EnabledPluginInfos()
	if len(infos) != 1 || infos[0].GetPluginId() != "ext.good" || infos[0].GetVersion() != "1.0.0" {
		t.Fatalf("expected only ext.good@1.0.0 active, got %+v; supervisor logs:\n%s", infos, logBuf.String())
	}
	if _, err := os.Stat(unenabledMarker); !os.IsNotExist(err) {
		t.Fatal("unenabled plugin MUST never have been started")
	}
	if _, _, ok := reg.LookupEnabled("ext.tampered", "1.0.0"); ok {
		t.Fatal("tampered plugin MUST never be callable")
	}

	// Verify env_allowlist isolation via ValidateProblem summary.
	envH, ok := reg.AcquireExecution("ext.good", "1.0.0")
	if !ok {
		t.Fatal("expected ext.good execution handle for env check")
	}
	vResp, err := envH.Plugin().ValidateProblem(context.Background(), &simulsysv1.ValidateProblemRequest{})
	if err != nil {
		t.Fatalf("ValidateProblem failed: %v", err)
	}
	envH.RecordSuccess()
	envH.Release()
	var envSummary map[string]any
	if err := json.Unmarshal(vResp.GetDerivedSummaryJson(), &envSummary); err != nil {
		t.Fatalf("unmarshal derived summary: %v", err)
	}
	if envSummary["env_allowed"] != "allowed-value-ok" {
		t.Fatalf("expected allowlisted env var passed to plugin, got %q", envSummary["env_allowed"])
	}
	if envSummary["env_secret"] != "" {
		t.Fatalf("non-allowlisted host secret env var leaked to plugin: %q", envSummary["env_secret"])
	}

	// Verify RPC works + stdout/stderr truncation & redaction!
	execH, ok := reg.AcquireExecution("ext.good", "1.0.0")
	if !ok {
		t.Fatal("expected ext.good execution handle")
	}
	evalResp, err := execH.Plugin().EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{
		ProblemConfigJson: []byte(`{"log_secrets":true}`),
		AttemptNo:         1,
	})
	if err != nil {
		t.Fatalf("EvaluateSingleShot failed: %v", err)
	}
	if evalResp.GetCompletionMode() != simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED {
		t.Fatalf("unexpected eval resp: %+v", evalResp)
	}
	execH.RecordSuccess()
	execH.Release()

	// Wait briefly for log pump to flush stdout/stderr lines.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(logBuf.String(), redact.RedactedPlaceholder) && strings.Contains(logBuf.String(), `"truncated":true`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logs := logBuf.String()
	for _, secret := range []string{"sim_node_supersecret123", "sim_data_tok999", "secret-jwt-xyz", "hunter2"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into slog output:\n%s", secret, logs)
		}
	}
	if !strings.Contains(logs, `"truncated":true`) {
		t.Fatalf("expected truncated=true in slog output:\n%s", logs)
	}

	// Capture grandchild PID written by ext.good.
	var grandchildPID int
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(grandchildFile); err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(b))); parseErr == nil && pid > 0 {
				grandchildPID = pid
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if grandchildPID <= 0 {
		t.Fatal("expected grandchild PID file to be written by ext.good")
	}

	// Kill live plugin process mid-flight -> in-flight RPC MUST fail immediately with ErrPluginProcessCrashed!
	sup := reg.ExternalSupervisorFor("ext.good", "1.0.0")
	if sup == nil {
		t.Fatal("expected ExternalSupervisor for ext.good@1.0.0")
	}
	startedFile := filepath.Join(t.TempDir(), "started.pid")
	waitFile := filepath.Join(t.TempDir(), "never.txt")
	rpcErrCh := make(chan error, 1)
	go func() {
		h, ok := reg.AcquireExecution("ext.good", "1.0.0")
		if !ok {
			rpcErrCh <- errors.New("acquire failed")
			return
		}
		defer h.Release()
		cfgJSON, _ := json.Marshal(map[string]any{"started_file": startedFile, "wait_file": waitFile})
		_, callErr := h.Plugin().EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{
			ProblemConfigJson: cfgJSON,
		})
		rpcErrCh <- callErr
	}()

	// Wait until plugin enters EvaluateSingleShot, then kill it!
	var killedPID int
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(startedFile); err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(b))); parseErr == nil && pid > 0 {
				killedPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if killedPID <= 0 {
		t.Fatal("plugin never entered EvaluateSingleShot")
	}
	if proc, err := os.FindProcess(killedPID); err == nil {
		_ = proc.Kill()
	}

	select {
	case callErr := <-rpcErrCh:
		if !errors.Is(callErr, pluginhost.ErrPluginProcessCrashed) {
			t.Fatalf("expected ErrPluginProcessCrashed immediately on child exit, got %v", callErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for in-flight RPC to fail on child crash")
	}

	// Wait for supervisor to observe crash #1 (backoff = 1s, consecutive = 1).
	waitForCondition(t, 2*time.Second, func() bool {
		_, errs := reg.CircuitStats("ext.good", "1.0.0")
		return errs == 1 && sup.CurrentPID() == 0
	}, "crash #1 recorded and process cleared")

	// Advance 1s -> restarts process #2!
	clk.Advance(1 * time.Second)
	waitForCondition(t, 5*time.Second, func() bool {
		pid := sup.CurrentPID()
		return pid > 0 && pid != killedPID
	}, "process #2 restarted after 1s backoff")

	// Crash #2 -> backoff 2s!
	pid2 := sup.CurrentPID()
	if proc, err := os.FindProcess(pid2); err == nil {
		_ = proc.Kill()
	}
	waitForCondition(t, 2*time.Second, func() bool {
		_, errs := reg.CircuitStats("ext.good", "1.0.0")
		return errs == 2 && sup.CurrentPID() == 0
	}, "crash #2 recorded")

	// Advancing only 1s MUST NOT restart yet (backoff is 2s!).
	clk.Advance(1 * time.Second)
	time.Sleep(50 * time.Millisecond)
	if sup.CurrentPID() != 0 {
		t.Fatalf("expected backoff 2s before restart #2, but process %d already started", sup.CurrentPID())
	}
	clk.Advance(1 * time.Second)
	waitForCondition(t, 5*time.Second, func() bool {
		return sup.CurrentPID() > 0
	}, "process #3 restarted after 2s backoff")

	// Crash #3 -> opens circuit breaker (threshold=3), backoff 4s!
	pid3 := sup.CurrentPID()
	if proc, err := os.FindProcess(pid3); err == nil {
		_ = proc.Kill()
	}
	waitForCondition(t, 2*time.Second, func() bool {
		st, errs := reg.CircuitStats("ext.good", "1.0.0")
		return st == pluginhost.CircuitStateOpen && errs == 3
	}, "circuit opened after 3 crashes")

	// Advance 30s cooldown -> restarts (after 4s) AND probes health SERVING -> transitions to half_open!
	clk.Advance(30 * time.Second)
	waitForCondition(t, 5*time.Second, func() bool {
		st, _ := reg.CircuitStats("ext.good", "1.0.0")
		return st == pluginhost.CircuitStateHalfOpen && sup.CurrentPID() > 0
	}, "circuit transitioned open -> half_open after 30s cooldown + SERVING")

	// Single probe call succeeds -> returns to closed!
	probeH, ok := reg.AcquireExecution("ext.good", "1.0.0")
	if !ok {
		t.Fatal("expected half_open probe admitted")
	}
	if _, err := probeH.Plugin().ValidateProblem(context.Background(), &simulsysv1.ValidateProblemRequest{}); err != nil {
		t.Fatalf("half_open probe ValidateProblem failed: %v", err)
	}
	probeH.RecordSuccess()
	probeH.Release()
	if st, errs := reg.CircuitStats("ext.good", "1.0.0"); st != pluginhost.CircuitStateClosed || errs != 0 {
		t.Fatalf("expected closed/0 after half_open probe success, got %s/%d", st, errs)
	}

	// Capture final plugin PID and shut down Registry -> BOTH plugin PID and grandchild PID MUST be dead!
	finalPID := sup.CurrentPID()
	shutCtx, cancelShut := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelShut()
	if err := reg.Shutdown(shutCtx); err != nil {
		t.Fatalf("Registry.Shutdown failed: %v", err)
	}

	waitForCondition(t, 3*time.Second, func() bool {
		return !pluginhost.ProcessAlive(finalPID) && !pluginhost.ProcessAlive(grandchildPID)
	}, "zero leftover plugin or grandchild processes after Shutdown")
}

func TestSupervisor_HealthProbeFailure_CooldownRecovery_AndStartupTimeout(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	pluginsDir := t.TempDir()
	workDir := t.TempDir()
	unhealthyMarker := filepath.Join(t.TempDir(), "unhealthy.flag")

	// 1. Healthy plugin with controllable NOT_SERVING marker file.
	installTestPluginPackage(t, pluginsDir, "ext.health", "1.0.0", "single_shot",
		[]string{"--unhealthy-marker-file=" + unhealthyMarker}, 10000)
	// 2. Hanging plugin with 250ms startup timeout -> must be rejected and killed.
	installTestPluginPackage(t, pluginsDir, "ext.hang", "1.0.0", "single_shot",
		[]string{"--hang-startup"}, 250)

	reg := pluginhost.NewRegistry([]string{"ext.health", "ext.hang"})
	reg.SetClock(clk)
	reg.SetLogger(slog.New(slog.NewJSONHandler(&syncBuffer{}, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := reg.StartExternalPlugins(ctx, pluginhost.ExternalStartConfig{
		PluginsDir: pluginsDir,
		WorkDir:    workDir,
	}); err != nil {
		t.Fatalf("StartExternalPlugins failed: %v", err)
	}
	defer func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShut()
		_ = reg.Shutdown(shutCtx)
	}()

	if _, _, ok := reg.LookupEnabled("ext.hang", "1.0.0"); ok {
		t.Fatal("hanging plugin that timed out startup MUST NOT be advertised")
	}

	// Mark plugin NOT_SERVING and trigger 3 x 5s health probe ticks -> circuit MUST open!
	if err := os.WriteFile(unhealthyMarker, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond) // allow plugin watcher to flip Health status to NOT_SERVING

	for i := 1; i <= 3; i++ {
		clk.Advance(5 * time.Second)
		wantErrs := i
		waitForCondition(t, 2*time.Second, func() bool {
			_, errs := reg.CircuitStats("ext.health", "1.0.0")
			return errs >= wantErrs
		}, "health probe failure recorded")
	}
	if st, _ := reg.CircuitStats("ext.health", "1.0.0"); st != pluginhost.CircuitStateOpen {
		t.Fatalf("expected circuit open after 3 failed health probes, got %s", st)
	}

	// Advance 30s while STILL NOT_SERVING -> MUST remain open!
	clk.Advance(30 * time.Second)
	time.Sleep(100 * time.Millisecond)
	if st, _ := reg.CircuitStats("ext.health", "1.0.0"); st != pluginhost.CircuitStateOpen {
		t.Fatalf("expected circuit to stay open when health is still NOT_SERVING, got %s", st)
	}

	// Restore health SERVING -> next 5s health probe transitions open -> half_open!
	if err := os.Remove(unhealthyMarker); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	clk.Advance(5 * time.Second)
	waitForCondition(t, 2*time.Second, func() bool {
		st, _ := reg.CircuitStats("ext.health", "1.0.0")
		return st == pluginhost.CircuitStateHalfOpen
	}, "circuit transitioned to half_open once health recovered SERVING")
}

func TestSupervisor_ExponentialBackoffCap(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	pluginsDir := t.TempDir()
	workDir := t.TempDir()

	installTestPluginPackage(t, pluginsDir, "ext.backoff", "1.0.0", "single_shot", nil, 10000)

	reg := pluginhost.NewRegistry([]string{"ext.backoff"})
	reg.SetClock(clk)
	reg.SetLogger(slog.New(slog.NewJSONHandler(&syncBuffer{}, nil)))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := reg.StartExternalPlugins(ctx, pluginhost.ExternalStartConfig{
		PluginsDir: pluginsDir,
		WorkDir:    workDir,
	}); err != nil {
		t.Fatalf("StartExternalPlugins failed: %v", err)
	}
	defer func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShut()
		_ = reg.Shutdown(shutCtx)
	}()

	sup := reg.ExternalSupervisorFor("ext.backoff", "1.0.0")
	// Verify backoff progression: 1s -> 2s -> 4s -> 8s -> 16s -> 30s (capped!).
	wantDelays := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for i, delay := range wantDelays {
		pid := sup.CurrentPID()
		if pid <= 0 {
			t.Fatalf("step %d: expected running process", i)
		}
		if proc, err := os.FindProcess(pid); err == nil {
			_ = proc.Kill()
		}
		waitForCondition(t, 2*time.Second, func() bool { return sup.CurrentPID() == 0 }, "process exited")

		// Advance just short of delay -> must not have restarted yet.
		if delay > time.Second {
			clk.Advance(delay - 500*time.Millisecond)
			time.Sleep(40 * time.Millisecond)
			if sup.CurrentPID() != 0 {
				t.Fatalf("step %d: expected backoff %v, but process restarted early", i, delay)
			}
			clk.Advance(500 * time.Millisecond)
		} else {
			clk.Advance(delay)
		}
		waitForCondition(t, 5*time.Second, func() bool { return sup.CurrentPID() > 0 }, "process restarted after backoff")
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}
