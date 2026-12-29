package pluginhost_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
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

type startupManifestClient struct {
	simulsysv1.ProblemPluginServiceClient
	manifestJSON []byte
	fn           func(context.Context) (*simulsysv1.GetManifestResponse, error)
}

func (c *startupManifestClient) GetManifest(ctx context.Context, _ *simulsysv1.GetManifestRequest, _ ...grpc.CallOption) (*simulsysv1.GetManifestResponse, error) {
	if c.fn != nil {
		return c.fn(ctx)
	}
	return &simulsysv1.GetManifestResponse{ManifestJson: c.manifestJSON}, nil
}

type startupScriptLauncher struct {
	fn func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error)
}

func (l *startupScriptLauncher) Launch(ctx context.Context, spec pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
	return l.fn(ctx, spec)
}

type startupCodedExitError struct {
	code int
	msg  string
}

func (e *startupCodedExitError) Error() string { return e.msg }
func (e *startupCodedExitError) ExitCode() int { return e.code }

func startupLogEntries(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse supervisor log line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func startupRequireLog(t *testing.T, entries []map[string]any, msg string) map[string]any {
	t.Helper()
	for _, entry := range entries {
		if entry["msg"] == msg {
			return entry
		}
	}
	t.Fatalf("missing supervisor log msg=%q in %+v", msg, entries)
	return nil
}

func startupAssertFailureFields(t *testing.T, entry map[string]any, pluginID, stage, reason string, wantCode int, wantHasCode bool) {
	t.Helper()
	if entry["plugin_id"] != pluginID {
		t.Fatalf("plugin_id = %v, want %q (entry=%+v)", entry["plugin_id"], pluginID, entry)
	}
	if entry["startup_stage"] != stage {
		t.Fatalf("startup_stage = %v, want %q (entry=%+v)", entry["startup_stage"], stage, entry)
	}
	if entry["exit_reason"] != reason {
		t.Fatalf("exit_reason = %v, want %q (entry=%+v)", entry["exit_reason"], reason, entry)
	}
	elapsed, ok := entry["elapsed_ms"].(float64)
	if !ok || elapsed < 0 {
		t.Fatalf("elapsed_ms = %v, want non-negative number (entry=%+v)", entry["elapsed_ms"], entry)
	}
	code, hasCode := entry["exit_code"]
	if wantHasCode {
		if !hasCode || code != float64(wantCode) {
			t.Fatalf("exit_code = %v (present=%v), want %d (entry=%+v)", code, hasCode, wantCode, entry)
		}
	} else if hasCode {
		t.Fatalf("unexpected exit_code = %v (entry=%+v)", code, entry)
	}
}

func startupAssertNoLeak(t *testing.T, logs string, forbidden ...string) {
	t.Helper()
	for _, secret := range forbidden {
		if strings.Contains(logs, secret) {
			t.Fatalf("untrusted detail %q leaked into supervisor logs:\n%s", secret, logs)
		}
	}
}

func startupNewLogger(buf *syncBuffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func startupProcess(
	waitDone chan error,
	manifestJSON []byte,
	manifestFn func(context.Context) (*simulsysv1.GetManifestResponse, error),
	health grpc_health_v1.HealthClient,
	killed, cleaned *atomic.Bool,
	preExit bool,
) *pluginhost.LaunchedProcess {
	var killOnce sync.Once
	unblock := func() {
		killOnce.Do(func() {
			if killed != nil {
				killed.Store(true)
			}
			waitDone <- errors.New("process killed")
		})
	}
	exited := func() bool { return false }
	if preExit {
		exited = func() bool { return true }
	}
	return &pluginhost.LaunchedProcess{
		PID:          4242,
		PluginClient: &startupManifestClient{manifestJSON: manifestJSON, fn: manifestFn},
		HealthClient: health,
		WaitDone:     waitDone,
		Exited:       exited,
		RequestStop:  func() {},
		ForceKill:    unblock,
		Cleanup: func() {
			if cleaned != nil {
				cleaned.Store(true)
			}
		},
	}
}

func TestSupervisorStartupFailure_LaunchLogSanitized(t *testing.T) {
	var buf syncBuffer
	reg := pluginhost.NewRegistry([]string{"fake.launch"})
	reg.SetLogger(startupNewLogger(&buf))

	const secret = "LAUNCH_SECRET_TOKEN_123"
	launcher := &startupScriptLauncher{fn: func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
		return nil, errors.New(`exec /very/secret/path/plugin failed: TOKEN=` + secret)
	}}

	_, err := reg.StartSupervisedPackage(context.Background(), fakeTestPackage("fake.launch", "1.0.0"), pluginhost.ExternalStartConfig{
		Launcher: launcher,
	})
	if err == nil {
		t.Fatal("expected launch error")
	}

	logs := buf.String()
	entry := startupRequireLog(t, startupLogEntries(t, logs), "external plugin failed startup verification and will not be advertised")
	startupAssertFailureFields(t, entry, "fake.launch", "launch", "launch_failed", 0, false)
	startupAssertNoLeak(t, logs, secret, "/very/secret/path", "TOKEN=")
}

func TestSupervisorStartupFailure_ProcessExitLogSanitized(t *testing.T) {
	var buf syncBuffer
	reg := pluginhost.NewRegistry([]string{"fake.exit"})
	reg.SetLogger(startupNewLogger(&buf))

	const secret = "EXIT_SECRET_TOKEN_456"
	waitDone := make(chan error, 1)
	waitDone <- &startupCodedExitError{code: 42, msg: "plugin output /secret/exit/path TOKEN=" + secret}
	cleaned := atomic.Bool{}
	var killed atomic.Bool
	manifest, _ := json.Marshal(map[string]any{
		"plugin_id":          "fake.exit",
		"version":            "1.0.0",
		"plugin_api_version": "v1",
	})
	launcher := &startupScriptLauncher{fn: func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
		return startupProcess(waitDone, manifest, nil, &fakeHealthClient{}, &killed, &cleaned, true), nil
	}}

	_, err := reg.StartSupervisedPackage(context.Background(), fakeTestPackage("fake.exit", "1.0.0"), pluginhost.ExternalStartConfig{
		Launcher: launcher,
	})
	if err == nil {
		t.Fatal("expected process exit during handshake to fail startup")
	}
	if killed.Load() {
		t.Fatal("already-exited process must not be force-killed")
	}
	if !cleaned.Load() {
		t.Fatal("expected cleanup after process exited during handshake")
	}

	logs := buf.String()
	entry := startupRequireLog(t, startupLogEntries(t, logs), "external plugin failed startup verification and will not be advertised")
	startupAssertFailureFields(t, entry, "fake.exit", "handshake_manifest", "process_exited", 42, true)
	startupAssertNoLeak(t, logs, secret, "/secret/exit/path", "TOKEN=")
}

func TestSupervisorStartupFailure_ManifestMismatchLogSanitizedAndCleansUp(t *testing.T) {
	var buf syncBuffer
	reg := pluginhost.NewRegistry([]string{"fake.mismatch"})
	reg.SetLogger(startupNewLogger(&buf))

	const secret = "MANIFEST_SECRET_TOKEN_789"
	manifest, _ := json.Marshal(map[string]any{
		"plugin_id":          "evil-id-/secret/manifest/path TOKEN=" + secret,
		"version":            "9.9.9",
		"plugin_api_version": "v1",
	})
	waitDone := make(chan error, 1)
	var killed, cleaned atomic.Bool
	launcher := &startupScriptLauncher{fn: func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
		return startupProcess(waitDone, manifest, nil, &fakeHealthClient{}, &killed, &cleaned, false), nil
	}}

	_, err := reg.StartSupervisedPackage(context.Background(), fakeTestPackage("fake.mismatch", "1.0.0"), pluginhost.ExternalStartConfig{
		Launcher: launcher,
	})
	if !errors.Is(err, pluginhost.ErrManifestMismatch) {
		t.Fatalf("expected ErrManifestMismatch, got %v", err)
	}
	if !killed.Load() || !cleaned.Load() {
		t.Fatalf("expected mismatched process to be force-killed and cleaned up (killed=%v cleaned=%v)", killed.Load(), cleaned.Load())
	}

	logs := buf.String()
	entry := startupRequireLog(t, startupLogEntries(t, logs), "external plugin failed startup verification and will not be advertised")
	startupAssertFailureFields(t, entry, "fake.mismatch", "verify_manifest", "manifest_mismatch", 0, false)
	startupAssertNoLeak(t, logs, secret, "/secret/manifest/path", "evil-id-", "9.9.9", "TOKEN=")
}

func TestSupervisorStartupFailure_TimeoutLogSanitizedAndCleansUp(t *testing.T) {
	const secret = "TIMEOUT_SECRET_TOKEN_000"
	validManifest, _ := json.Marshal(map[string]any{
		"plugin_id":          "fake.timeout",
		"version":            "1.0.0",
		"plugin_api_version": "v1",
	})

	cases := []struct {
		name       string
		manifestFn func(context.Context) (*simulsysv1.GetManifestResponse, error)
		health     grpc_health_v1.HealthClient
		wantStage  string
	}{
		{
			name: "manifest_rpc_hang",
			manifestFn: func(ctx context.Context) (*simulsysv1.GetManifestResponse, error) {
				<-ctx.Done()
				return nil, errors.New("rpc /secret/timeout/path TOKEN=" + secret + ": " + ctx.Err().Error())
			},
			health:    &fakeHealthClient{},
			wantStage: "handshake_manifest",
		},
		{
			name:       "health_not_serving",
			manifestFn: nil,
			health:     &fakeHealthClient{}, // zero value reports NOT_SERVING
			wantStage:  "handshake_health",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf syncBuffer
			reg := pluginhost.NewRegistry([]string{"fake.timeout"})
			reg.SetLogger(startupNewLogger(&buf))

			waitDone := make(chan error, 1)
			var killed, cleaned atomic.Bool
			launcher := &startupScriptLauncher{fn: func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
				return startupProcess(waitDone, validManifest, tc.manifestFn, tc.health, &killed, &cleaned, false), nil
			}}
			pkg := fakeTestPackage("fake.timeout", "1.0.0")
			pkg.Runtime.StartupTimeoutMs = 60

			started := time.Now()
			_, err := reg.StartSupervisedPackage(context.Background(), pkg, pluginhost.ExternalStartConfig{
				Launcher: launcher,
			})
			elapsed := time.Since(started)
			if err == nil {
				t.Fatal("expected startup timeout")
			}
			if elapsed < 50*time.Millisecond {
				t.Fatalf("startup timeout fired too early: %v", elapsed)
			}
			if !killed.Load() || !cleaned.Load() {
				t.Fatalf("expected timed-out process to be force-killed and cleaned up (killed=%v cleaned=%v)", killed.Load(), cleaned.Load())
			}

			logs := buf.String()
			entry := startupRequireLog(t, startupLogEntries(t, logs), "external plugin failed startup verification and will not be advertised")
			startupAssertFailureFields(t, entry, "fake.timeout", tc.wantStage, "startup_timeout", 0, false)
			if got := entry["elapsed_ms"].(float64); got < 50 {
				t.Fatalf("logged elapsed_ms = %v, want >= 50", got)
			}
			startupAssertNoLeak(t, logs, secret, "/secret/timeout/path", "TOKEN=")
		})
	}
}

func TestSupervisorRestartFailure_LogsSanitizedStageAndKeepsSupervisorActive(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	var buf syncBuffer
	reg := pluginhost.NewRegistry([]string{"fake.restart"})
	reg.SetClock(clk)
	reg.SetLogger(startupNewLogger(&buf))
	reg.SetCircuitConfig(5, 30*time.Second)

	const secret = "RESTART_SECRET_TOKEN_321"
	var mu sync.Mutex
	var waitCh chan error
	launches := 0
	launcher := &startupScriptLauncher{fn: func(context.Context, pluginhost.LaunchSpec) (*pluginhost.LaunchedProcess, error) {
		mu.Lock()
		defer mu.Unlock()
		launches++
		if launches > 1 {
			return nil, errors.New("restart /secret/restart/path TOKEN=" + secret)
		}
		waitCh = make(chan error, 1)
		health := &fakeHealthClient{}
		health.serving.Store(true)
		manifest, _ := json.Marshal(map[string]any{
			"plugin_id":          "fake.restart",
			"version":            "1.0.0",
			"plugin_api_version": "v1",
		})
		return startupProcess(waitCh, manifest, nil, health, nil, nil, false), nil
	}}

	pkg := fakeTestPackage("fake.restart", "1.0.0")
	sup, err := reg.StartSupervisedPackage(context.Background(), pkg, pluginhost.ExternalStartConfig{
		HealthProbeInterval: time.Hour,
		Launcher:            launcher,
	})
	if err != nil {
		t.Fatalf("StartSupervisedPackage: %v", err)
	}
	t.Cleanup(func() { _ = reg.Shutdown(context.Background()) })

	mu.Lock()
	ch := waitCh
	mu.Unlock()
	ch <- errors.New("runtime exit /secret/runtime/path OUTPUT=" + secret)

	waitCondition(t, func() bool {
		return sup.CurrentPID() == 0 && strings.Contains(buf.String(), "external plugin process exited unexpectedly")
	})
	clk.Advance(time.Second)
	waitCondition(t, func() bool {
		return strings.Contains(buf.String(), "external plugin restart attempt failed")
	})
	if sup.RestartCount() != 0 {
		t.Fatalf("failed restart must not increment RestartCount, got %d", sup.RestartCount())
	}

	logs := buf.String()
	entries := startupLogEntries(t, logs)
	exitEntry := startupRequireLog(t, entries, "external plugin process exited unexpectedly")
	if exitEntry["exit_reason"] != "process_exited" {
		t.Fatalf("runtime exit log exit_reason = %v, want process_exited", exitEntry["exit_reason"])
	}
	restartEntry := startupRequireLog(t, entries, "external plugin restart attempt failed")
	startupAssertFailureFields(t, restartEntry, "fake.restart", "launch", "launch_failed", 0, false)
	startupAssertNoLeak(t, logs, secret, "/secret/restart/path", "/secret/runtime/path", "TOKEN=", "OUTPUT=")
}
