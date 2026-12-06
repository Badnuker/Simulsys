package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/agent"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/ops"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/node/runner"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/plugins/shortanswer"
	"simulsys/internal/shared/clock"
)

// Option configures JudgeNode construction.
type Option func(*JudgeNode)

// WithClock injects a deterministic Clock.
func WithClock(clk clock.Clock) Option {
	return func(n *JudgeNode) {
		if clk != nil {
			n.clk = clk
		}
	}
}

// WithLogger injects a custom slog.Logger.
func WithLogger(l *slog.Logger) Option {
	return func(n *JudgeNode) {
		if l != nil {
			n.logger = l
		}
	}
}

// WithHandlers attaches downstream WorkUnit / ValidateProblem execution handlers.
func WithHandlers(h agent.Handlers) Option {
	return func(n *JudgeNode) {
		n.handlers = h
	}
}

// WithFreeDiskFunc overrides disk space probing for deterministic readiness/telemetry testing.
func WithFreeDiskFunc(fn func(string) (uint64, error)) Option {
	return func(n *JudgeNode) {
		n.freeDiskFn = fn
	}
}

// WithPluginRegistry attaches a compiled-in plugin Registry whose active plugins are gated by cfg.EnabledPlugins.
func WithPluginRegistry(reg *pluginhost.Registry) Option {
	return func(n *JudgeNode) {
		if reg != nil {
			n.pluginReg = reg
		}
	}
}

// WithArtifactManager attaches a custom artifact Manager (e.g. with custom quotas or HTTP client).
func WithArtifactManager(mgr *artifact.Manager) Option {
	return func(n *JudgeNode) {
		if mgr != nil {
			n.artifactMgr = mgr
		}
	}
}

// WithSidecarClient attaches a custom Tier 1 go-judge SidecarClient (for testing or custom transports).
func WithSidecarClient(c broker.SidecarClient) Option {
	return func(n *JudgeNode) {
		if c != nil {
			n.sidecar = c
			n.ownsSidecar = false
		}
	}
}

// WithLanguageProbe overrides the lang:* capability probe used when Tier 1 is configured
// (default: ProbeLanguageCapabilities over exec.LookPath). Pass a func returning nil to disable.
func WithLanguageProbe(fn func() []string) Option {
	return func(n *JudgeNode) {
		n.langProbe = fn
		n.langProbeSet = true
	}
}

// JudgeNode coordinates the non-privileged Judge Node runtime:
// 3-class Execution Class capacity pool, gRPC NodeControlService agent, and 127.0.0.1:2080 ops probes.
type JudgeNode struct {
	cfg        nodeconfig.NodeConfig
	clk        clock.Clock
	logger     *slog.Logger
	handlers   agent.Handlers
	freeDiskFn func(string) (uint64, error)
	pluginReg  *pluginhost.Registry

	pool        *pool.Pool
	agent       *agent.Agent
	runner      *runner.Runner
	artifactMgr *artifact.Manager
	cpuPool     *broker.CPUSetPool
	sidecar     broker.SidecarClient
	ownsSidecar bool
	sidecarMon  *broker.SidecarMonitor
	hostBroker  *broker.Broker

	langProbe    func() []string
	langProbeSet bool

	mu          sync.Mutex
	started     bool
	opsListener net.Listener
	opsServer   *http.Server
	wg          sync.WaitGroup
}

func NewJudgeNode(cfg nodeconfig.NodeConfig, opts ...Option) (*JudgeNode, error) {
	if cfg.OpsAddr == "" {
		cfg.OpsAddr = nodeconfig.DefaultOpsAddr
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = nodeconfig.DefaultDrainTimeout
	}
	// Validate transport security eagerly before Start.
	if _, err := nodeconfig.BuildDialCredentials(cfg); err != nil {
		return nil, err
	}

	n := &JudgeNode{
		cfg:    cfg,
		clk:    clock.NewReal(),
		logger: slog.Default(),
		pool:   pool.New(cfg.PoolCapacity),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(n)
		}
	}
	if n.pluginReg == nil {
		n.pluginReg = pluginhost.NewRegistry(cfg.EnabledPlugins)
		// Static built-in plugins compiled into simulsys-node are registered as available,
		// but stay strictly DISABLED unless explicitly enabled via cfg.EnabledPlugins (ADR-0005).
		n.pluginReg.RegisterAvailable(objective.New())
		n.pluginReg.RegisterAvailable(shortanswer.New())
	} else {
		n.pluginReg.SetEnabledSelectors(cfg.EnabledPlugins)
	}
	n.pluginReg.SetClock(n.clk)
	n.pluginReg.SetLogger(n.logger)

	cpuPool, err := broker.NewCPUSetPool(cfg.IsolatedCPUs, cfg.PipeProxyCPU)
	if err != nil {
		return nil, err
	}
	if cpuPool.Enabled() && len(cpuPool.CPUs()) < int(cfg.PoolCapacity.IsolatedSingleSlots) {
		return nil, fmt.Errorf("SIMULSYS_ISOLATED_CPUS has %d core(s), fewer than isolated_single_slots (%d)",
			len(cpuPool.CPUs()), cfg.PoolCapacity.IsolatedSingleSlots)
	}
	n.cpuPool = cpuPool

	if n.sidecar == nil && strings.TrimSpace(cfg.GoJudgeAddr) != "" {
		sc, err := broker.NewGRPCSidecarClient(cfg.GoJudgeAddr)
		if err != nil {
			return nil, err
		}
		n.sidecar = sc
		n.ownsSidecar = true
	}

	ag, err := agent.New(cfg, n.pool, n.clk, n.logger, n.handlers)
	if err != nil {
		if n.ownsSidecar && n.sidecar != nil {
			_ = n.sidecar.Close()
		}
		return nil, err
	}
	n.pluginReg.SetOnStateChange(ag.SendUrgentHeartbeat)
	if n.freeDiskFn != nil {
		ag.SetFreeDiskFunc(n.freeDiskFn)
	}

	dataDir := cfg.DataDir
	datasetDirFn := func(digest string) string {
		if dataDir == "" || digest == "" {
			return ""
		}
		return filepath.Join(dataDir, digest)
	}
	if n.artifactMgr == nil {
		n.artifactMgr = artifact.NewManager(artifact.Config{
			StagingDir: cfg.StagingDir,
			BlobsDir:   cfg.BlobsDir,
			Clock:      n.clk,
		})
	}

	hb, err := broker.New(broker.Config{
		ListenAddr:                  cfg.HostServiceAddr,
		WorkDir:                     cfg.WorkDir,
		Sidecar:                     n.sidecar,
		ArtifactManager:             n.artifactMgr,
		PipeProxyCPU:                n.cpuPool.PipeProxyCPU(),
		MaxProcessGroupClockLimitMs: cfg.MaxProcessGroupClockLimitMs,
		Clock:                       n.clk,
	})
	if err != nil {
		if n.ownsSidecar && n.sidecar != nil {
			_ = n.sidecar.Close()
		}
		return nil, err
	}
	n.hostBroker = hb

	if n.sidecar != nil {
		n.sidecarMon = broker.NewSidecarMonitor(n.sidecar, cfg.SidecarProbeInterval, n.clk, func(bool) {
			ag.SendUrgentHeartbeat()
		})
	}

	n.runner = runner.New(n.pool, n.pluginReg, ag.Send, ag.SendUrgentHeartbeat, datasetDirFn, n.clk)
	n.runner.SetWorkDir(cfg.WorkDir)
	n.runner.SetArtifactManager(n.artifactMgr, func() string { return ag.NodeID().String() })
	n.runner.SetHostBroker(n.hostBroker, n.cpuPool)

	// Wire default pluginhost providers, ValidateProblem, and WorkUnit Runner handlers when caller did not override them.
	h := n.handlers
	if h.PluginsProvider == nil {
		h.PluginsProvider = n.pluginReg.EnabledPluginInfos
	}
	if h.SidecarHealthy == nil && n.sidecarMon != nil {
		h.SidecarHealthy = n.sidecarMon.Healthy
	}
	if h.CapabilitiesProvider == nil {
		// lang:* probing runs once, only when a Tier 1 sidecar address is configured, and only
		// adds capabilities (manual SIMULSYS_NODE_CAPABILITIES entries are merged by the agent).
		var langCaps []string
		switch {
		case n.langProbeSet && n.langProbe != nil:
			langCaps = n.langProbe()
		case !n.langProbeSet && strings.TrimSpace(cfg.GoJudgeAddr) != "":
			langCaps = ProbeLanguageCapabilities(nil, nil)
		}
		h.CapabilitiesProvider = func() []string {
			caps := append(n.pluginReg.EnabledCapabilities(), langCaps...)
			if n.sidecarMon != nil && n.sidecarMon.Healthy() {
				caps = append(caps, agent.PrecisionSandboxCapability)
			}
			return caps
		}
	}
	if h.OnValidateProblem == nil {
		h.OnValidateProblem = func(ctx context.Context, req *simulsysv1.DispatchValidateProblem) {
			n.pluginReg.HandleValidateProblem(ctx, req, n.pool, ag.Send, ag.SendUrgentHeartbeat, datasetDirFn, n.clk)
		}
	}
	if h.OnWelcome == nil {
		h.OnWelcome = n.runner.Reconcile
	}
	if h.PendingCompletions == nil {
		h.PendingCompletions = n.runner.PendingCompletions
	}
	if h.OnDispatchWork == nil {
		h.OnDispatchWork = n.runner.StartDispatchWork
	}
	if h.OnCancelWork == nil {
		h.OnCancelWork = n.runner.HandleCancelWork
	}
	if h.OnWorkUnitAck == nil {
		h.OnWorkUnitAck = n.runner.HandleWorkUnitAck
	}
	ag.SetHandlers(h)
	n.agent = ag
	return n, nil
}

// Start enrolls/connects to Panel and starts the local ops HTTP listener (/healthz, /readyz).
func (n *JudgeNode) Start(ctx context.Context) error {
	n.mu.Lock()
	if n.started {
		n.mu.Unlock()
		return errors.New("judge node already started")
	}
	n.mu.Unlock()

	if n.sidecarMon != nil {
		n.sidecarMon.Start(ctx)
	}
	if err := n.hostBroker.Start(); err != nil {
		if n.sidecarMon != nil {
			n.sidecarMon.Stop()
		}
		return fmt.Errorf("start host sandbox broker: %w", err)
	}

	if n.cfg.PluginsDir != "" {
		if err := n.pluginReg.StartExternalPlugins(ctx, pluginhost.ExternalStartConfig{
			PluginsDir:      n.cfg.PluginsDir,
			WorkDir:         n.cfg.WorkDir,
			HostServiceAddr: n.hostBroker.Addr(),
		}); err != nil {
			_ = n.pluginReg.Shutdown(context.Background())
			_ = n.hostBroker.Close()
			if n.sidecarMon != nil {
				n.sidecarMon.Stop()
			}
			return fmt.Errorf("start external plugins: %w", err)
		}
	}

	if err := n.agent.Start(ctx); err != nil {
		_ = n.pluginReg.Shutdown(context.Background())
		_ = n.hostBroker.Close()
		if n.sidecarMon != nil {
			n.sidecarMon.Stop()
		}
		return err
	}

	opsLn, err := net.Listen("tcp", n.cfg.OpsAddr)
	if err != nil {
		_ = n.agent.Drain(context.Background())
		_ = n.pluginReg.Shutdown(context.Background())
		_ = n.hostBroker.Close()
		if n.sidecarMon != nil {
			n.sidecarMon.Stop()
		}
		return fmt.Errorf("listen node ops (%s): %w", n.cfg.OpsAddr, err)
	}
	n.opsListener = opsLn

	var extraDirs []string
	if n.cfg.DataDir != "" {
		extraDirs = append(extraDirs, n.cfg.DataDir)
	}
	if n.cfg.BlobsDir != "" {
		extraDirs = append(extraDirs, n.cfg.BlobsDir)
	}
	if n.cfg.StagingDir != "" {
		extraDirs = append(extraDirs, n.cfg.StagingDir)
	}
	var sidecarReadyFn func() bool
	if n.sidecarMon != nil {
		sidecarReadyFn = n.sidecarMon.Healthy
	}
	opsHandler := ops.NewHandler(ops.ReadinessDeps{
		IsStreamConnected: n.agent.IsConnected,
		IsDraining:        n.pool.IsDraining,
		SidecarHealthy:    sidecarReadyFn,
		WorkDir:           n.cfg.WorkDir,
		ExtraReadDirs:     extraDirs,
		MinFreeDiskBytes:  n.cfg.MinFreeDiskBytes,
		FreeDiskFn:        n.freeDiskFn,
	})
	n.opsServer = &http.Server{
		Handler:           opsHandler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	n.mu.Lock()
	n.started = true
	n.mu.Unlock()

	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		if err := n.opsServer.Serve(n.opsListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			n.logger.Error("judge node ops server error", "err", err)
		}
	}()
	return nil
}

// Shutdown performs SIGTERM graceful drain (Credit=0, waits for in-flight Work Units up to drain_timeout)
// and stops the local ops server.
func (n *JudgeNode) Shutdown(ctx context.Context) error {
	n.mu.Lock()
	if !n.started {
		n.mu.Unlock()
		return nil
	}
	n.started = false
	n.mu.Unlock()

	var errs []error
	if err := n.agent.Drain(ctx); err != nil {
		errs = append(errs, fmt.Errorf("drain node agent: %w", err))
	}
	if err := n.pluginReg.Shutdown(ctx); err != nil {
		errs = append(errs, fmt.Errorf("shutdown external plugins: %w", err))
	}
	if n.sidecarMon != nil {
		n.sidecarMon.Stop()
	}
	if n.hostBroker != nil {
		if err := n.hostBroker.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close host sandbox broker: %w", err))
		}
	}
	if n.ownsSidecar && n.sidecar != nil {
		if err := n.sidecar.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close sidecar client: %w", err))
		}
	}
	if n.opsServer != nil {
		if err := n.opsServer.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("shutdown node ops server: %w", err))
		}
	}
	n.wg.Wait()
	return errors.Join(errs...)
}

func (n *JudgeNode) OpsAddr() string {
	if n.opsListener == nil {
		return ""
	}
	return n.opsListener.Addr().String()
}

func (n *JudgeNode) Pool() *pool.Pool {
	return n.pool
}

func (n *JudgeNode) Agent() *agent.Agent {
	return n.agent
}

func (n *JudgeNode) NodeID() uuid.UUID {
	return n.agent.NodeID()
}

func (n *JudgeNode) NodeCredential() string {
	return n.agent.NodeCredential()
}

func (n *JudgeNode) PluginRegistry() *pluginhost.Registry {
	return n.pluginReg
}

func (n *JudgeNode) Runner() *runner.Runner {
	return n.runner
}

func (n *JudgeNode) ArtifactManager() *artifact.Manager {
	return n.artifactMgr
}

func (n *JudgeNode) HostServiceAddr() string {
	if n.hostBroker == nil {
		return ""
	}
	return n.hostBroker.Addr()
}

func (n *JudgeNode) Broker() *broker.Broker {
	return n.hostBroker
}

func (n *JudgeNode) CPUSetPool() *broker.CPUSetPool {
	return n.cpuPool
}
