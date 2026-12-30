package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/semver"
)

const (
	DefaultHealthProbeInterval = 5 * time.Second
	DefaultGracefulStopTimeout = 5 * time.Second
	InitialRestartBackoff      = 1 * time.Second
	MaxRestartBackoff          = 30 * time.Second
)

// ErrManifestMismatch indicates the live process returned a manifest that disagrees with disk manifest.json.
var ErrManifestMismatch = errors.New("external plugin GetManifest mismatch against disk manifest.json")

const (
	startupStageLaunch          = "launch"
	startupStageManifest        = "handshake_manifest"
	startupStageVerifyTransport = "verify_transport"
	startupStageVerifyManifest  = "verify_manifest"
	startupStageHealth          = "handshake_health"

	startupReasonLaunchFailed          = "launch_failed"
	startupReasonStartupTimeout        = "startup_timeout"
	startupReasonProcessExited         = "process_exited"
	startupReasonManifestMismatch      = "manifest_mismatch"
	startupReasonTransportVerifyFailed = "transport_verify_failed"
	startupReasonStartupCanceled       = "startup_canceled"
)

// startupFailure carries only finite, non-sensitive diagnostics for supervisor logs.
type startupFailure struct {
	stage       string
	reason      string
	elapsed     time.Duration
	exitCode    int
	hasExitCode bool
	cause       error
}

func (f *startupFailure) Error() string {
	return fmt.Sprintf("external plugin startup failed (stage=%s reason=%s)", f.stage, f.reason)
}

func (f *startupFailure) Unwrap() error { return f.cause }

func startupFailureLogAttrs(err error) []any {
	var sf *startupFailure
	if !errors.As(err, &sf) {
		return []any{
			slog.String("startup_stage", "unknown"),
			slog.Int64("elapsed_ms", 0),
			slog.String("exit_reason", "startup_failed"),
		}
	}
	elapsedMS := sf.elapsed.Milliseconds()
	if elapsedMS < 0 {
		elapsedMS = 0
	}
	attrs := []any{
		slog.String("startup_stage", sf.stage),
		slog.Int64("elapsed_ms", elapsedMS),
		slog.String("exit_reason", sf.reason),
	}
	if sf.hasExitCode {
		attrs = append(attrs, slog.Int("exit_code", sf.exitCode))
	}
	return attrs
}

type exitCodeError interface {
	ExitCode() int
}

func processExitCode(err error) (int, bool) {
	if err == nil {
		return 0, true
	}
	var coder exitCodeError
	if errors.As(err, &coder) {
		if code := coder.ExitCode(); code >= 0 {
			return code, true
		}
	}
	return 0, false
}

// ExternalStartConfig configures discovery and supervision of out-of-process Problem Plugins.
type ExternalStartConfig struct {
	BundledPluginsDir   string
	PluginsDir          string
	WorkDir             string
	HostServiceAddr     string
	HealthProbeInterval time.Duration
	GracefulStopTimeout time.Duration
	LogBurst            int
	LogRefillPerSec     float64
	Launcher            ProcessLauncher // optional seam; nil uses production osProcessLauncher
}

type liveProcess struct {
	genID      uint64
	startedAt  time.Time
	proc       *LaunchedProcess
	procCtx    context.Context
	procCancel context.CancelFunc
}

// ExternalSupervisor manages a single resident out-of-process Problem Plugin lifecycle:
// GetManifest() verification, 5s Health probing, exponential backoff restarts (1s..30s),
// 3-state circuit-breaker coordination with immediate cooldown arming, and graceful shutdown.
type ExternalSupervisor struct {
	pkg             PluginPackage
	reg             *Registry
	clk             clock.Clock
	logger          *slog.Logger
	launcher        ProcessLauncher
	ownsLauncher    bool
	workDir         string
	hostServiceAddr string
	healthInterval  time.Duration
	graceTimeout    time.Duration
	logBurst        int
	logRefillPerSec float64

	genSeq       atomic.Uint64
	restartCount atomic.Int32

	supCtx          context.Context
	supCancel       context.CancelFunc
	circuitOpenedCh chan struct{}
	loopWG          sync.WaitGroup

	mu          sync.RWMutex
	current     *liveProcess
	quarantined bool
	stopped     bool
	backoff     time.Duration
}

// StartExternalPlugins starts enabled image packages first. Never fall back to
// a volume executor if a bundled package is missing, invalid or fails its handshake.
func (r *Registry) StartExternalPlugins(ctx context.Context, cfg ExternalStartConfig) error {
	r.mu.RLock()
	selectors := append([]string(nil), r.enabledSelectors...)
	logger := r.logger
	var reserved map[majorKey]bool
	if cfg.BundledPluginsDir != "" {
		reserved = make(map[majorKey]bool, len(r.entries))
		for _, e := range r.entries {
			if !e.isExternal && e.hasSemVer {
				reserved[majorKey{e.plugin.PluginID(), e.semVer.Major}] = true
			}
		}
	}
	r.mu.RUnlock()

	if cfg.BundledPluginsDir != "" {
		bundled, err := DiscoverPackages(cfg.BundledPluginsDir, selectors)
		if err != nil {
			return err
		}
		if len(bundled.Rejected) != 0 {
			rej := bundled.Rejected[0]
			return fmt.Errorf("invalid bundled plugin %s: %s", rej.Dir, rej.Reason)
		}
		if !bundled.available {
			return fmt.Errorf("no bundled plugin packages found in %q; check the image and volume mounts", cfg.BundledPluginsDir)
		}
		for _, pkg := range bundled.Selected {
			reserved[majorKey{pkg.Manifest.PluginID, pkg.SemVer.Major}] = true
			if _, err := r.StartSupervisedPackage(ctx, pkg, cfg); err != nil {
				return fmt.Errorf("start bundled plugin %s@%s: %w", pkg.Manifest.PluginID, pkg.Manifest.Version, err)
			}
			logger.Info("started bundled plugin", "plugin_id", pkg.Manifest.PluginID, "version", pkg.Manifest.Version)
		}
	}
	disc, err := DiscoverPackages(cfg.PluginsDir, selectors)
	if err != nil {
		return err
	}
	for _, rej := range disc.Rejected {
		logger.Warn("rejected invalid external plugin package", "dir", rej.Dir, "reason", rej.Reason)
	}

	for _, pkg := range disc.Selected {
		if reserved[majorKey{pkg.Manifest.PluginID, pkg.SemVer.Major}] {
			logger.Warn("ignoring user package for a bundled plugin major; use a different major or plugin ID", "plugin_id", pkg.Manifest.PluginID, "version", pkg.Manifest.Version)
			continue
		}
		// Each failed startup is logged independently; keep advertising healthy plugins.
		_, _ = r.StartSupervisedPackage(ctx, pkg, cfg)
	}
	return nil
}

// StartSupervisedPackage starts and registers an ExternalSupervisor for a single PluginPackage.
// Useful both for discovered packages and for deterministic state-machine tests using a custom ProcessLauncher.
func (r *Registry) StartSupervisedPackage(ctx context.Context, pkg PluginPackage, cfg ExternalStartConfig) (*ExternalSupervisor, error) {
	r.mu.RLock()
	clk := r.clk
	logger := r.logger
	r.mu.RUnlock()

	start := time.Now()
	sup, err := newExternalSupervisor(pkg, r, clk, logger, cfg)
	if err != nil {
		failure := newStartupFailure(startupStageLaunch, startupReasonLaunchFailed, start, err, 0, false)
		if logger == nil {
			logger = slog.Default()
		}
		logger.With("plugin_id", pkg.Manifest.PluginID, "version", pkg.Manifest.Version).
			Error("external plugin launcher initialization failed", startupFailureLogAttrs(failure)...)
		return nil, failure
	}
	if err := sup.Start(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.supervisors = append(r.supervisors, sup)
	r.mu.Unlock()
	return sup, nil
}

// Shutdown gracefully terminates all supervised external plugin processes (SIGTERM + 5s grace -> SIGKILL/TerminateJobObject).
func (r *Registry) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	sups := r.supervisors
	r.supervisors = nil
	r.mu.Unlock()

	var errs []error
	for _, sup := range sups {
		if err := sup.Stop(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func newExternalSupervisor(
	pkg PluginPackage,
	reg *Registry,
	clk clock.Clock,
	logger *slog.Logger,
	cfg ExternalStartConfig,
) (*ExternalSupervisor, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	healthInt := cfg.HealthProbeInterval
	if healthInt <= 0 {
		healthInt = DefaultHealthProbeInterval
	}
	grace := cfg.GracefulStopTimeout
	if grace <= 0 {
		grace = DefaultGracefulStopTimeout
	}

	launcher := cfg.Launcher
	ownsLauncher := false
	if launcher == nil {
		osLauncher, err := newOSProcessLauncher()
		if err != nil {
			return nil, err
		}
		launcher = osLauncher
		ownsLauncher = true
	}

	supCtx, supCancel := context.WithCancel(context.Background())
	return &ExternalSupervisor{
		pkg:             pkg,
		reg:             reg,
		clk:             clk,
		logger:          logger,
		launcher:        launcher,
		ownsLauncher:    ownsLauncher,
		workDir:         cfg.WorkDir,
		hostServiceAddr: strings.TrimSpace(cfg.HostServiceAddr),
		healthInterval:  healthInt,
		graceTimeout:    grace,
		logBurst:        cfg.LogBurst,
		logRefillPerSec: cfg.LogRefillPerSec,
		supCtx:          supCtx,
		supCancel:       supCancel,
		circuitOpenedCh: make(chan struct{}, 1),
		backoff:         InitialRestartBackoff,
	}, nil
}

// Start launches the initial child process, runs GetManifest() + Health verification within
// startup_timeout_ms, registers the plugin in Registry, and starts the background supervision loop.
func (s *ExternalSupervisor) Start(ctx context.Context) error {
	lp, err := s.spawnAndVerify(ctx)
	if err != nil {
		s.logger.Error("external plugin failed startup verification and will not be advertised",
			s.startupLogAttrs(err)...)
		s.closeLauncher()
		if errors.Is(err, ErrManifestMismatch) {
			s.mu.Lock()
			s.quarantined = true
			s.mu.Unlock()
		}
		return err
	}

	s.mu.Lock()
	s.current = lp
	s.mu.Unlock()

	s.reg.registerExternalEntry(&externalPluginProxy{sup: s}, true, s.notifyCircuitOpen)

	s.loopWG.Add(1)
	go s.superviseLoop(lp)
	return nil
}

func (s *ExternalSupervisor) startupLogAttrs(err error) []any {
	attrs := []any{
		slog.String("plugin_id", s.pkg.Manifest.PluginID),
		slog.String("version", s.pkg.Manifest.Version),
	}
	return append(attrs, startupFailureLogAttrs(err)...)
}

func (s *ExternalSupervisor) notifyCircuitOpen() {
	select {
	case s.circuitOpenedCh <- struct{}{}:
	default:
	}
}

// Stop gracefully shuts down the supervised plugin process group and waits for cleanup.
func (s *ExternalSupervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	s.mu.Unlock()

	s.supCancel()

	done := make(chan struct{})
	go func() {
		s.loopWG.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		// Force-kill immediately if caller context expired.
		s.mu.RLock()
		cur := s.current
		s.mu.RUnlock()
		if cur != nil {
			cur.proc.forceKill()
		}
		<-done
	}

	s.reg.removeExternalEntry(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
	s.closeLauncher()
	return nil
}

// CurrentPID returns the live child PID, or 0 if no process is currently running.
func (s *ExternalSupervisor) CurrentPID() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current == nil || s.current.proc == nil {
		return 0
	}
	return s.current.proc.PID
}

// RestartCount returns how many times the supervisor has restarted the external process after initial boot.
func (s *ExternalSupervisor) RestartCount() int {
	return int(s.restartCount.Load())
}

// Backoff returns the current exponential restart backoff duration.
func (s *ExternalSupervisor) Backoff() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backoff
}

// Quarantined reports whether the supervisor permanently quarantined this package after a manifest mismatch.
func (s *ExternalSupervisor) Quarantined() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.quarantined
}

func (s *ExternalSupervisor) resetBackoff() {
	s.mu.Lock()
	s.backoff = InitialRestartBackoff
	s.mu.Unlock()
}

func (s *ExternalSupervisor) closeLauncher() {
	if s.ownsLauncher {
		if closer, ok := s.launcher.(io.Closer); ok {
			_ = closer.Close()
		}
	}
}

func (s *ExternalSupervisor) superviseLoop(initial *liveProcess) {
	defer s.loopWG.Done()

	healthTicker := s.clk.NewTicker(s.healthInterval)
	defer healthTicker.Stop()

	var (
		cur           = initial
		restartTimer  clock.Timer
		restartCh     <-chan time.Time
		cooldownTimer clock.Timer
		cooldownCh    <-chan time.Time
		armedOpenedAt time.Time
	)

	stopTimer := func(t *clock.Timer, ch *<-chan time.Time) {
		if *t != nil {
			(*t).Stop()
			*t = nil
			*ch = nil
		}
	}
	defer func() {
		stopTimer(&restartTimer, &restartCh)
		stopTimer(&cooldownTimer, &cooldownCh)
	}()

	// syncCooldownTimer arms (or re-arms) cooldownTimer whenever Registry reports CircuitStateOpen
	// for a new openedAt timestamp — covering crashes, health failures, AND RPC-triggered openings.
	var probeHealth func()
	syncCooldownTimer := func() {
		openedAt, cooldown, isOpen := s.reg.circuitOpenWindow(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
		if !isOpen {
			stopTimer(&cooldownTimer, &cooldownCh)
			armedOpenedAt = time.Time{}
			return
		}
		if cooldownTimer != nil && armedOpenedAt.Equal(openedAt) {
			return
		}
		deadline := openedAt.Add(cooldown)
		stopTimer(&cooldownTimer, &cooldownCh)
		remaining := deadline.Sub(s.clk.Now())
		if remaining <= 0 {
			armedOpenedAt = time.Time{}
			probeHealth()
			return
		}
		cooldownTimer = s.clk.NewTimer(remaining)
		cooldownCh = cooldownTimer.C()
		armedOpenedAt = openedAt
		// Recheck after arming so a concurrent clock advance between Now() and NewTimer() can never strand the timer.
		if !s.clk.Now().Before(deadline) {
			stopTimer(&cooldownTimer, &cooldownCh)
			armedOpenedAt = time.Time{}
			probeHealth()
		}
	}

	scheduleRestart := func() {
		s.mu.Lock()
		delay := s.backoff
		next := delay * 2
		if next > MaxRestartBackoff {
			next = MaxRestartBackoff
		}
		s.backoff = next
		s.mu.Unlock()

		stopTimer(&restartTimer, &restartCh)
		restartTimer = s.clk.NewTimer(delay)
		restartCh = restartTimer.C()
	}

	probeHealth = func() {
		if cur == nil {
			return
		}
		probeCtx, cancelProbe := context.WithTimeout(cur.procCtx, 2*time.Second)
		resp, err := cur.proc.HealthClient.Check(probeCtx, &grpc_health_v1.HealthCheckRequest{Service: ""})
		cancelProbe()

		if err == nil && resp.GetStatus() == grpc_health_v1.HealthCheckResponse_SERVING {
			if s.clk.Since(cur.startedAt) >= s.healthInterval {
				s.resetBackoff()
			}
			if s.reg.TryEnterHalfOpen(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true) {
				stopTimer(&cooldownTimer, &cooldownCh)
				armedOpenedAt = time.Time{}
			}
			return
		}

		// If process already exited, waitDone will record the generation crash once.
		if cur.procCtx.Err() != nil || cur.proc.hasExited() {
			return
		}
		probeReason := "health_rpc_error"
		if err == nil {
			probeReason = "health_not_serving"
		} else if status.Code(err) == codes.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			probeReason = "health_rpc_timeout"
		}
		s.logger.Warn("external plugin health probe failed",
			"plugin_id", s.pkg.Manifest.PluginID,
			"version", s.pkg.Manifest.Version,
			"reason", probeReason,
		)
		s.reg.RecordInfraFailure(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, "HEALTH_CHECK_FAILED")
		syncCooldownTimer()
	}

	for {
		var procWaitCh <-chan error
		if cur != nil {
			procWaitCh = cur.proc.WaitDone
		}

		select {
		case <-s.supCtx.Done():
			if cur != nil {
				s.gracefulStopProcess(cur)
				s.mu.Lock()
				if s.current == cur {
					s.current = nil
				}
				s.mu.Unlock()
			}
			return

		case exitErr := <-procWaitCh:
			// Unexpected subprocess exit:
			// 1. Mark process down & record generation-deduplicated crash before aborting in-flight RPCs.
			// 2. Arm cooldown & restart timers on clk BEFORE clearing s.current = nil so callers/tests
			//    observing CurrentPID()==0 and advancing FakeClock always hit the armed timers.
			s.reg.setExternalProcessAlive(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, false)
			s.reg.recordProcessCrash(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, cur.genID, "PLUGIN_CRASH", false)
			syncCooldownTimer()
			scheduleRestart()
			cur.procCancel()
			cur.proc.cleanup()
			s.mu.Lock()
			if s.current == cur {
				s.current = nil
			}
			s.mu.Unlock()
			cur = nil

			exitAttrs := []any{
				slog.String("plugin_id", s.pkg.Manifest.PluginID),
				slog.String("version", s.pkg.Manifest.Version),
				slog.String("exit_reason", startupReasonProcessExited),
			}
			if code, ok := processExitCode(exitErr); ok {
				exitAttrs = append(exitAttrs, slog.Int("exit_code", code))
			}
			s.logger.Warn("external plugin process exited unexpectedly", exitAttrs...)

		case <-s.circuitOpenedCh:
			syncCooldownTimer()

		case <-restartCh:
			stopTimer(&restartTimer, &restartCh)
			if s.supCtx.Err() != nil {
				return
			}
			lp, err := s.spawnAndVerify(s.supCtx)
			if err != nil {
				if errors.Is(err, ErrManifestMismatch) {
					s.logger.Error("quarantining external plugin after manifest mismatch on restart",
						s.startupLogAttrs(err)...)
					s.mu.Lock()
					s.quarantined = true
					s.mu.Unlock()
					s.reg.removeExternalEntry(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
					return
				}
				if s.supCtx.Err() != nil {
					return
				}
				s.logger.Warn("external plugin restart attempt failed",
					s.startupLogAttrs(err)...)
				s.reg.RecordInfraFailure(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, "PLUGIN_START_FAILED")
				syncCooldownTimer()
				scheduleRestart()
				continue
			}

			s.restartCount.Add(1)
			s.reg.notifyPluginRestart(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
			s.mu.Lock()
			s.current = lp
			s.mu.Unlock()
			cur = lp
			s.reg.setExternalProcessAlive(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true)

			// Spawn already verified Health == SERVING; if open cooldown already elapsed, enter half_open immediately.
			if s.reg.TryEnterHalfOpen(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true) {
				stopTimer(&cooldownTimer, &cooldownCh)
				armedOpenedAt = time.Time{}
			}

		case <-cooldownCh:
			stopTimer(&cooldownTimer, &cooldownCh)
			armedOpenedAt = time.Time{}
			probeHealth()

		case <-healthTicker.C():
			probeHealth()
		}
	}
}

func (s *ExternalSupervisor) spawnAndVerify(ctx context.Context) (*liveProcess, error) {
	startedAt := time.Now()
	genID := s.genSeq.Add(1)
	launched, err := s.launcher.Launch(ctx, LaunchSpec{
		GenID:           genID,
		Package:         s.pkg,
		WorkDir:         s.workDir,
		HostServiceAddr: s.hostServiceAddr,
		Logger:          s.logger,
		Clock:           s.clk,
		LogBurst:        s.logBurst,
		LogRefillPerSec: s.logRefillPerSec,
	})
	if err != nil {
		reason := startupReasonLaunchFailed
		if ctx.Err() != nil {
			reason = startupReasonStartupCanceled
		}
		return nil, newStartupFailure(startupStageLaunch, reason, startedAt, err, 0, false)
	}

	abortBoot := func(stage, reason string, cause error, exitCode int, hasExitCode bool, exited bool) (*liveProcess, error) {
		if !exited {
			launched.forceKill()
			if launched.WaitDone != nil {
				<-launched.WaitDone
			}
		}
		launched.cleanup()
		return nil, newStartupFailure(stage, reason, startedAt, cause, exitCode, hasExitCode)
	}
	abortProcessExit := func(stage string, exitErr error) (*liveProcess, error) {
		code, hasCode := processExitCode(exitErr)
		cause := fmt.Errorf("plugin exited during startup handshake: %v", exitErr)
		return abortBoot(stage, startupReasonProcessExited, cause, code, hasCode, true)
	}
	abortCanceled := func(stage string) (*liveProcess, error) {
		return abortBoot(stage, startupReasonStartupCanceled, ctx.Err(), 0, false, false)
	}

	// Handshake uses real wall clock bounded by startup_timeout_ms so frozen FakeClock never stalls boot.
	startupTimeout := s.pkg.Runtime.EffectiveStartupTimeout()
	deadline := time.Now().Add(startupTimeout)

	var lastErr error
	stage := startupStageManifest
	for {
		if ctx.Err() != nil {
			return abortCanceled(stage)
		}
		select {
		case exitErr := <-launched.WaitDone:
			return abortProcessExit(stage, exitErr)
		default:
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			cause := fmt.Errorf("startup handshake timed out after %v: %v", startupTimeout, lastErr)
			return abortBoot(stage, startupReasonStartupTimeout, cause, 0, false, false)
		}

		stage = startupStageManifest
		callTimeout := min(remaining, 1*time.Second)
		callCtx, cancelCall := context.WithTimeout(ctx, callTimeout)
		mResp, mErr := launched.PluginClient.GetManifest(callCtx, &simulsysv1.GetManifestRequest{})
		cancelCall()

		if mErr != nil {
			lastErr = mErr
			select {
			case <-ctx.Done():
				return abortCanceled(stage)
			case exitErr := <-launched.WaitDone:
				return abortProcessExit(stage, exitErr)
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}

		if launched.VerifyConn != nil {
			stage = startupStageVerifyTransport
			if permErr := launched.VerifyConn(); permErr != nil {
				return abortBoot(stage, startupReasonTransportVerifyFailed, permErr, 0, false, false)
			}
		}

		// Strictly verify GetManifest() against disk manifest.json!
		stage = startupStageVerifyManifest
		if verifyErr := verifyLiveManifest(s.pkg.Manifest, mResp.GetManifestJson()); verifyErr != nil {
			return abortBoot(stage, startupReasonManifestMismatch, verifyErr, 0, false, false)
		}

		// Verify Health reports SERVING.
		stage = startupStageHealth
		hCtx, cancelH := context.WithTimeout(ctx, min(time.Until(deadline), 1*time.Second))
		hResp, hErr := launched.HealthClient.Check(hCtx, &grpc_health_v1.HealthCheckRequest{Service: ""})
		cancelH()
		if hErr != nil || hResp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			lastErr = fmt.Errorf("health not serving yet: err=%v status=%v", hErr, hResp.GetStatus())
			select {
			case <-ctx.Done():
				return abortCanceled(stage)
			case exitErr := <-launched.WaitDone:
				return abortProcessExit(stage, exitErr)
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}

		procCtx, procCancel := context.WithCancel(s.supCtx)
		return &liveProcess{
			genID:      genID,
			startedAt:  s.clk.Now(),
			proc:       launched,
			procCtx:    procCtx,
			procCancel: procCancel,
		}, nil
	}
}

func newStartupFailure(stage, reason string, startedAt time.Time, cause error, exitCode int, hasExitCode bool) *startupFailure {
	elapsed := time.Since(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	return &startupFailure{
		stage:       stage,
		reason:      reason,
		elapsed:     elapsed,
		exitCode:    exitCode,
		hasExitCode: hasExitCode,
		cause:       cause,
	}
}

func (s *ExternalSupervisor) gracefulStopProcess(lp *liveProcess) {
	if lp == nil || lp.proc == nil {
		return
	}
	lp.procCancel()
	lp.proc.requestStop()

	if lp.proc.WaitDone != nil {
		timer := time.NewTimer(s.graceTimeout)
		defer timer.Stop()
		select {
		case <-lp.proc.WaitDone:
		case <-timer.C:
			lp.proc.forceKill()
			<-lp.proc.WaitDone
		}
	}
	lp.proc.cleanup()
}

func verifyLiveManifest(disk PackageManifest, liveRaw []byte) error {
	var live struct {
		PluginID         string `json:"plugin_id"`
		Version          string `json:"version"`
		PluginAPIVersion string `json:"plugin_api_version"`
	}
	if err := json.Unmarshal(liveRaw, &live); err != nil {
		return fmt.Errorf("%w: invalid live manifest JSON: %v", ErrManifestMismatch, err)
	}
	if strings.TrimSpace(live.PluginID) != disk.PluginID {
		return fmt.Errorf("%w: plugin_id live=%q disk=%q", ErrManifestMismatch, live.PluginID, disk.PluginID)
	}
	if strings.TrimSpace(live.Version) != disk.Version {
		return fmt.Errorf("%w: version live=%q disk=%q", ErrManifestMismatch, live.Version, disk.Version)
	}
	if strings.TrimSpace(live.PluginAPIVersion) != disk.PluginAPIVersion {
		return fmt.Errorf("%w: plugin_api_version live=%q disk=%q", ErrManifestMismatch, live.PluginAPIVersion, disk.PluginAPIVersion)
	}
	return nil
}

// externalPluginProxy adapts an ExternalSupervisor to the BuiltinPlugin interface so
// Judge Node's ValidateProblem and Runner (single_shot + staged_dag) route uniformly.
type externalPluginProxy struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	sup *ExternalSupervisor
}

func (p *externalPluginProxy) PluginID() string         { return p.sup.pkg.Manifest.PluginID }
func (p *externalPluginProxy) Version() string          { return p.sup.pkg.Manifest.Version }
func (p *externalPluginProxy) PluginAPIVersion() string { return p.sup.pkg.Manifest.PluginAPIVersion }
func (p *externalPluginProxy) ExecutionMode() string    { return p.sup.pkg.Manifest.ExecutionMode }
func (p *externalPluginProxy) BaseCapabilities() []string {
	if len(p.sup.pkg.Manifest.BaseCapabilities) > 0 {
		return append([]string(nil), p.sup.pkg.Manifest.BaseCapabilities...)
	}
	return []string{semver.PluginCapability(p.sup.pkg.Manifest.PluginID, p.sup.pkg.Manifest.Version)}
}

func (p *externalPluginProxy) currentProcess() (*liveProcess, error) {
	p.sup.mu.RLock()
	lp := p.sup.current
	p.sup.mu.RUnlock()
	if lp == nil || lp.proc == nil || lp.procCtx.Err() != nil || lp.proc.hasExited() {
		genID := p.sup.genSeq.Load()
		if lp != nil {
			genID = lp.genID
		}
		return nil, processCrashedError{genID: genID}
	}
	return lp, nil
}

func invokeExternalRPC[Req any, Resp any](
	ctx context.Context,
	p *externalPluginProxy,
	call func(callCtx context.Context, client simulsysv1.ProblemPluginServiceClient, req Req) (Resp, error),
	req Req,
) (Resp, error) {
	var zero Resp
	lp, err := p.currentProcess()
	if err != nil {
		return zero, err
	}

	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopWatch := context.AfterFunc(lp.procCtx, cancel)
	defer stopWatch()

	resp, err := call(callCtx, lp.proc.PluginClient, req)
	if err != nil {
		// If this generation exited (rather than caller canceling), surface processCrashedError
		// with its genID so Registry deduplicates crash accounting without double-counting.
		if ctx.Err() == nil && (lp.procCtx.Err() != nil || lp.proc.hasExited() ||
			(status.Code(err) == codes.Unavailable && lp.proc.confirmExited(ctx))) {
			return zero, processCrashedError{genID: lp.genID}
		}
		return zero, err
	}

	// Healthy RPC resets exponential restart backoff.
	p.sup.resetBackoff()
	return resp, nil
}

func (p *externalPluginProxy) GetManifest(ctx context.Context, req *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
		return cl.GetManifest(c, r)
	}, req)
}

func (p *externalPluginProxy) ValidateProblem(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
		return cl.ValidateProblem(c, r)
	}, req)
}

func (p *externalPluginProxy) EvaluateSingleShot(ctx context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
		return cl.EvaluateSingleShot(c, r)
	}, req)
}

func (p *externalPluginProxy) Plan(ctx context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
		return cl.Plan(c, r)
	}, req)
}

func (p *externalPluginProxy) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
		return cl.ExecuteUnit(c, r)
	}, req)
}

func (p *externalPluginProxy) Aggregate(ctx context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	return invokeExternalRPC(ctx, p, func(c context.Context, cl simulsysv1.ProblemPluginServiceClient, r *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
		return cl.Aggregate(c, r)
	}, req)
}
