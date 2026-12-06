package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health/grpc_health_v1"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/semver"
	"simulsys/sdk/go/pluginsdk"
)

const (
	DefaultHealthProbeInterval = 5 * time.Second
	DefaultGracefulStopTimeout = 5 * time.Second
	InitialRestartBackoff      = 1 * time.Second
	MaxRestartBackoff          = 30 * time.Second
)

// ErrManifestMismatch indicates the live process returned a manifest that disagrees with disk manifest.json.
var ErrManifestMismatch = errors.New("external plugin GetManifest mismatch against disk manifest.json")

// ExternalStartConfig configures discovery and supervision of out-of-process Problem Plugins.
type ExternalStartConfig struct {
	PluginsDir          string
	WorkDir             string
	HostServiceAddr     string
	HealthProbeInterval time.Duration
	GracefulStopTimeout time.Duration
	LogBurst            int
	LogRefillPerSec     float64
}

type liveProcess struct {
	genID        uint64
	pid          int
	startedAt    time.Time
	cmd          *exec.Cmd
	handle       *procHandle
	sockPath     string
	conn         *grpc.ClientConn
	pluginClient simulsysv1.ProblemPluginServiceClient
	healthClient grpc_health_v1.HealthClient
	procCtx      context.Context
	procCancel   context.CancelFunc
	waitDone     chan error
	pumpWG       *sync.WaitGroup
}

// ExternalSupervisor manages a single resident out-of-process Problem Plugin lifecycle:
// process-group isolation, GetManifest() verification, 5s Health probing, exponential backoff
// restarts (1s..30s), 3-state circuit-breaker coordination, governed log pumping, and graceful shutdown.
type ExternalSupervisor struct {
	pkg             PluginPackage
	reg             *Registry
	clk             clock.Clock
	logger          *slog.Logger
	workDir         string
	sockDir         string
	hostServiceAddr string
	healthInterval  time.Duration
	graceTimeout    time.Duration
	logBurst        int
	logRefillPerSec float64

	genSeq       atomic.Uint64
	restartCount atomic.Int32

	supCtx    context.Context
	supCancel context.CancelFunc
	loopWG    sync.WaitGroup

	mu          sync.RWMutex
	current     *liveProcess
	quarantined bool
	stopped     bool
	backoff     time.Duration
}

// StartExternalPlugins discovers enabled Plugin Packages in cfg.PluginsDir, starts a resident
// ExternalSupervisor per selected (plugin_id, major) package, and registers verified plugins.
// Packages that fail GetManifest() verification are terminated and quarantined without blocking valid packages.
func (r *Registry) StartExternalPlugins(ctx context.Context, cfg ExternalStartConfig) error {
	r.mu.RLock()
	selectors := append([]string(nil), r.enabledSelectors...)
	clk := r.clk
	logger := r.logger
	r.mu.RUnlock()

	if strings.TrimSpace(cfg.PluginsDir) == "" {
		return nil
	}
	disc, err := DiscoverPackages(cfg.PluginsDir, selectors)
	if err != nil {
		return err
	}
	for _, rej := range disc.Rejected {
		logger.Warn("rejected invalid external plugin package", "dir", rej.Dir, "reason", rej.Reason)
	}

	for _, pkg := range disc.Selected {
		sup, err := newExternalSupervisor(pkg, r, clk, logger, cfg)
		if err != nil {
			logger.Error("failed to prepare external plugin supervisor",
				"plugin_id", pkg.Manifest.PluginID,
				"version", pkg.Manifest.Version,
				"err", err,
			)
			continue
		}
		if err := sup.Start(ctx); err != nil {
			logger.Error("external plugin failed startup verification and will not be advertised",
				"plugin_id", pkg.Manifest.PluginID,
				"version", pkg.Manifest.Version,
				"err", err,
			)
			continue
		}
		r.mu.Lock()
		r.supervisors = append(r.supervisors, sup)
		r.mu.Unlock()
	}
	return nil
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

	var sockDir string
	if runtime.GOOS != "windows" {
		dir, err := os.MkdirTemp("", "ssplg-")
		if err != nil {
			return nil, fmt.Errorf("create unix socket dir: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return nil, fmt.Errorf("chmod 0700 socket dir: %w", err)
		}
		sockDir = dir
	}

	supCtx, supCancel := context.WithCancel(context.Background())
	return &ExternalSupervisor{
		pkg:             pkg,
		reg:             reg,
		clk:             clk,
		logger:          logger,
		workDir:         cfg.WorkDir,
		sockDir:         sockDir,
		hostServiceAddr: strings.TrimSpace(cfg.HostServiceAddr),
		healthInterval:  healthInt,
		graceTimeout:    grace,
		logBurst:        cfg.LogBurst,
		logRefillPerSec: cfg.LogRefillPerSec,
		supCtx:          supCtx,
		supCancel:       supCancel,
		backoff:         InitialRestartBackoff,
	}, nil
}

// Start launches the initial child process, runs GetManifest() + Health verification within
// startup_timeout_ms, registers the plugin in Registry, and starts the background supervision loop.
func (s *ExternalSupervisor) Start(ctx context.Context) error {
	lp, err := s.spawnAndVerify(ctx)
	if err != nil {
		s.cleanupSockDir()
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

	s.reg.registerExternalEntry(&externalPluginProxy{sup: s}, true)

	s.loopWG.Add(1)
	go s.superviseLoop(lp)
	return nil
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
			cur.handle.forceKill()
		}
		<-done
	}

	s.reg.removeExternalEntry(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
	s.cleanupSockDir()
	return nil
}

// CurrentPID returns the live child PID, or 0 if no process is currently running.
func (s *ExternalSupervisor) CurrentPID() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current == nil {
		return 0
	}
	return s.current.pid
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

func (s *ExternalSupervisor) cleanupSockDir() {
	if s.sockDir != "" {
		_ = os.RemoveAll(s.sockDir)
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

	armCooldownIfOpen := func() {
		st, _ := s.reg.CircuitStats(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
		if st == CircuitStateOpen && cooldownTimer == nil {
			cooldownTimer = s.clk.NewTimer(s.reg.CircuitCooldown())
			cooldownCh = cooldownTimer.C()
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

	probeHealth := func() {
		if cur == nil {
			return
		}
		probeCtx, cancelProbe := context.WithTimeout(cur.procCtx, 2*time.Second)
		resp, err := cur.healthClient.Check(probeCtx, &grpc_health_v1.HealthCheckRequest{Service: ""})
		cancelProbe()

		if err == nil && resp.GetStatus() == grpc_health_v1.HealthCheckResponse_SERVING {
			if s.clk.Since(cur.startedAt) >= s.healthInterval {
				s.mu.Lock()
				s.backoff = InitialRestartBackoff
				s.mu.Unlock()
			}
			if s.reg.TryEnterHalfOpen(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true) {
				stopTimer(&cooldownTimer, &cooldownCh)
			}
			return
		}

		// If process already exited, waitDone will record the single crash failure; avoid double-counting.
		if cur.procCtx.Err() != nil {
			return
		}
		s.logger.Warn("external plugin health probe failed",
			"plugin_id", s.pkg.Manifest.PluginID,
			"version", s.pkg.Manifest.Version,
			"err", err,
		)
		s.reg.RecordInfraFailure(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, "HEALTH_CHECK_FAILED")
		armCooldownIfOpen()
	}

	for {
		var procWaitCh <-chan error
		if cur != nil {
			procWaitCh = cur.waitDone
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
			// 1. Mark process down & record crash before aborting in-flight RPCs so urgent heartbeat
			//    withdraws capability before retried Work Units arrive.
			// 2. Arm cooldown & restart timers on clk BEFORE clearing s.current = nil so callers/tests
			//    observing CurrentPID()==0 and advancing FakeClock always hit the armed timers.
			s.reg.setExternalProcessAlive(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, false)
			s.reg.RecordInfraFailure(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, "PLUGIN_CRASH")
			armCooldownIfOpen()
			scheduleRestart()
			cur.procCancel()
			s.cleanupExitedProcess(cur)
			s.mu.Lock()
			if s.current == cur {
				s.current = nil
			}
			s.mu.Unlock()
			cur = nil

			s.logger.Warn("external plugin process exited unexpectedly",
				"plugin_id", s.pkg.Manifest.PluginID,
				"version", s.pkg.Manifest.Version,
				"err", exitErr,
			)

		case <-restartCh:
			stopTimer(&restartTimer, &restartCh)
			if s.supCtx.Err() != nil {
				return
			}
			lp, err := s.spawnAndVerify(s.supCtx)
			if err != nil {
				if errors.Is(err, ErrManifestMismatch) {
					s.logger.Error("quarantining external plugin after manifest mismatch on restart",
						"plugin_id", s.pkg.Manifest.PluginID,
						"version", s.pkg.Manifest.Version,
						"err", err,
					)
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
					"plugin_id", s.pkg.Manifest.PluginID,
					"version", s.pkg.Manifest.Version,
					"err", err,
				)
				s.reg.RecordInfraFailure(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, "PLUGIN_START_FAILED")
				armCooldownIfOpen()
				scheduleRestart()
				continue
			}

			s.restartCount.Add(1)
			s.mu.Lock()
			s.current = lp
			s.mu.Unlock()
			cur = lp
			s.reg.setExternalProcessAlive(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true)

			// Spawn already verified Health == SERVING; if open cooldown already elapsed, enter half_open immediately.
			if s.reg.TryEnterHalfOpen(s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, true) {
				stopTimer(&cooldownTimer, &cooldownCh)
			}

		case <-cooldownCh:
			stopTimer(&cooldownTimer, &cooldownCh)
			probeHealth()

		case <-healthTicker.C():
			probeHealth()
		}
	}
}

func (s *ExternalSupervisor) spawnAndVerify(ctx context.Context) (*liveProcess, error) {
	genID := s.genSeq.Add(1)
	listenAddr, sockPath, err := allocateListenAddr(s.sockDir, genID)
	if err != nil {
		return nil, err
	}

	cmdDir := s.pkg.Dir
	if s.pkg.Runtime.WorkingDirPolicy == WorkingDirPolicyWorkDir && strings.TrimSpace(s.workDir) != "" {
		cmdDir = filepath.Join(s.workDir, "plugins", s.pkg.Manifest.PluginID, s.pkg.Manifest.Version)
		if err := os.MkdirAll(cmdDir, 0o750); err != nil {
			return nil, fmt.Errorf("create plugin work_dir: %w", err)
		}
	}

	cmd := exec.Command(s.pkg.ResolvedExec, s.pkg.Runtime.Args...)
	cmd.Dir = cmdDir
	cmd.Env = buildPluginEnv(s.pkg.Runtime.EnvAllowlist, listenAddr, s.hostServiceAddr)

	pHandle, err := configureProcessGroup(cmd)
	if err != nil {
		return nil, err
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		pHandle.close()
		return nil, fmt.Errorf("create plugin stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		pHandle.close()
		return nil, fmt.Errorf("create plugin stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		pHandle.close()
		return nil, fmt.Errorf("start external plugin %s@%s: %w", s.pkg.Manifest.PluginID, s.pkg.Manifest.Version, err)
	}
	_ = pHandle.postStart(cmd)

	var pumpWG sync.WaitGroup
	stdoutPump := NewLogPump(s.logger, s.clk, LogPumpConfig{
		PluginID:      s.pkg.Manifest.PluginID,
		PluginVersion: s.pkg.Manifest.Version,
		Stream:        "stdout",
		MaxLineBytes:  MaxPluginLogLineBytes,
		Burst:         s.logBurst,
		RefillPerSec:  s.logRefillPerSec,
	})
	stderrPump := NewLogPump(s.logger, s.clk, LogPumpConfig{
		PluginID:      s.pkg.Manifest.PluginID,
		PluginVersion: s.pkg.Manifest.Version,
		Stream:        "stderr",
		MaxLineBytes:  MaxPluginLogLineBytes,
		Burst:         s.logBurst,
		RefillPerSec:  s.logRefillPerSec,
	})
	pumpWG.Add(2)
	go func() {
		defer pumpWG.Done()
		stdoutPump.Pump(stdoutPipe)
	}()
	go func() {
		defer pumpWG.Done()
		stderrPump.Pump(stderrPipe)
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	abortBoot := func(cause error) (*liveProcess, error) {
		pHandle.forceKill()
		<-waitDone
		pumpWG.Wait()
		pHandle.close()
		if sockPath != "" {
			_ = os.Remove(sockPath)
		}
		return nil, cause
	}

	conn, err := pluginsdk.DialLocalGRPC(listenAddr)
	if err != nil {
		return abortBoot(fmt.Errorf("dial plugin %s: %w", listenAddr, err))
	}
	pluginClient := simulsysv1.NewProblemPluginServiceClient(conn)
	healthClient := grpc_health_v1.NewHealthClient(conn)

	// Handshake uses real wall clock bounded by startup_timeout_ms so frozen FakeClock never stalls boot.
	startupTimeout := s.pkg.Runtime.EffectiveStartupTimeout()
	deadline := time.Now().Add(startupTimeout)

	var lastErr error
	for {
		if ctx.Err() != nil {
			_ = conn.Close()
			return abortBoot(ctx.Err())
		}
		select {
		case exitErr := <-waitDone:
			_ = conn.Close()
			pumpWG.Wait()
			pHandle.forceKill()
			pHandle.close()
			if sockPath != "" {
				_ = os.Remove(sockPath)
			}
			return nil, fmt.Errorf("plugin exited during startup handshake: %v", exitErr)
		default:
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = conn.Close()
			return abortBoot(fmt.Errorf("startup handshake timed out after %v: %v", startupTimeout, lastErr))
		}

		callTimeout := min(remaining, 1*time.Second)
		callCtx, cancelCall := context.WithTimeout(ctx, callTimeout)
		mResp, mErr := pluginClient.GetManifest(callCtx, &simulsysv1.GetManifestRequest{})
		cancelCall()

		if mErr != nil {
			lastErr = mErr
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return abortBoot(ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}

		// Verify UDS 0600 permissions on Unix.
		if permErr := verifySocketPermissions(sockPath); permErr != nil {
			_ = conn.Close()
			return abortBoot(permErr)
		}

		// Strictly verify GetManifest() against disk manifest.json!
		if verifyErr := verifyLiveManifest(s.pkg.Manifest, mResp.GetManifestJson()); verifyErr != nil {
			_ = conn.Close()
			return abortBoot(verifyErr)
		}

		// Verify Health reports SERVING.
		hCtx, cancelH := context.WithTimeout(ctx, min(time.Until(deadline), 1*time.Second))
		hResp, hErr := healthClient.Check(hCtx, &grpc_health_v1.HealthCheckRequest{Service: ""})
		cancelH()
		if hErr != nil || hResp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
			lastErr = fmt.Errorf("health not serving yet: err=%v status=%v", hErr, hResp.GetStatus())
			select {
			case <-ctx.Done():
				_ = conn.Close()
				return abortBoot(ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
			continue
		}

		procCtx, procCancel := context.WithCancel(s.supCtx)
		return &liveProcess{
			genID:        genID,
			pid:          cmd.Process.Pid,
			startedAt:    s.clk.Now(),
			cmd:          cmd,
			handle:       pHandle,
			sockPath:     sockPath,
			conn:         conn,
			pluginClient: pluginClient,
			healthClient: healthClient,
			procCtx:      procCtx,
			procCancel:   procCancel,
			waitDone:     waitDone,
			pumpWG:       &pumpWG,
		}, nil
	}
}

func (s *ExternalSupervisor) gracefulStopProcess(lp *liveProcess) {
	if lp == nil {
		return
	}
	lp.procCancel()
	if lp.conn != nil {
		_ = lp.conn.Close()
	}
	lp.handle.requestGracefulStop()

	timer := time.NewTimer(s.graceTimeout)
	defer timer.Stop()
	select {
	case <-lp.waitDone:
	case <-timer.C:
		lp.handle.forceKill()
		<-lp.waitDone
	}
	// Ensure any lingering grandchildren in the process group / job object are terminated too.
	lp.handle.forceKill()
	lp.pumpWG.Wait()
	lp.handle.close()
	if lp.sockPath != "" {
		_ = os.Remove(lp.sockPath)
	}
}

func (s *ExternalSupervisor) cleanupExitedProcess(lp *liveProcess) {
	if lp == nil {
		return
	}
	if lp.conn != nil {
		_ = lp.conn.Close()
	}
	// Clean up any grandchildren left behind by the crashed process.
	lp.handle.forceKill()
	lp.pumpWG.Wait()
	lp.handle.close()
	if lp.sockPath != "" {
		_ = os.Remove(lp.sockPath)
	}
}

func buildPluginEnv(allowlist []string, listenAddr, hostServiceAddr string) []string {
	seen := make(map[string]struct{}, len(allowlist)+4)
	env := make([]string, 0, len(allowlist)+4)
	addEnv := func(k, v string) {
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		env = append(env, k+"="+v)
	}

	for _, rawKey := range allowlist {
		k := strings.TrimSpace(rawKey)
		if k == "" || k == pluginsdk.EnvListenAddr || k == pluginsdk.EnvHostServiceAddr || k == pluginsdk.EnvStdinShutdown {
			continue
		}
		if val, ok := os.LookupEnv(k); ok {
			addEnv(k, val)
		}
	}
	if runtime.GOOS == "windows" {
		if sysRoot, ok := os.LookupEnv("SYSTEMROOT"); ok {
			addEnv("SYSTEMROOT", sysRoot)
		}
		addEnv(pluginsdk.EnvStdinShutdown, "1")
	}
	addEnv(pluginsdk.EnvListenAddr, listenAddr)
	if hostServiceAddr != "" {
		addEnv(pluginsdk.EnvHostServiceAddr, hostServiceAddr)
	}
	return env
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
	if lp == nil || lp.procCtx.Err() != nil {
		return nil, ErrPluginProcessCrashed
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

	resp, err := call(callCtx, lp.pluginClient, req)
	if err != nil {
		// If the process generation exited (rather than caller canceling), surface ErrPluginProcessCrashed
		// so Runner/ValidateProblem immediately return TRANSIENT_INFRA_ERROR without double-counting.
		if lp.procCtx.Err() != nil && ctx.Err() == nil {
			return zero, ErrPluginProcessCrashed
		}
		// Give a tiny moment if the transport failed because the child just exited and cmd.Wait is racing.
		select {
		case <-lp.procCtx.Done():
			if ctx.Err() == nil {
				return zero, ErrPluginProcessCrashed
			}
		case <-time.After(15 * time.Millisecond):
		}
		return zero, err
	}

	// Healthy RPC resets exponential restart backoff.
	p.sup.mu.Lock()
	p.sup.backoff = InitialRestartBackoff
	p.sup.mu.Unlock()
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
