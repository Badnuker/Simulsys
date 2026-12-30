package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/node/agent"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	nodeconfig "simulsys/internal/node/config"
	nodemetrics "simulsys/internal/node/metrics"
	"simulsys/internal/node/ops"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/node/runner"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/plugins/subjective"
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

type nodeTelemetry struct {
	pluginReg  *pluginhost.Registry
	sidecarMon *broker.SidecarMonitor
	langCaps   []string
}

func (t *nodeTelemetry) TelemetrySnapshot() agent.TelemetrySnapshot {
	sidecarHealthy := true
	caps := append(t.pluginReg.EnabledCapabilities(), t.langCaps...)
	if t.sidecarMon != nil {
		sidecarHealthy = t.sidecarMon.Healthy()
		// PrecisionSandboxCapability is declared whenever Tier 1 sidecar is configured;
		// agent.mergeCapabilities acts as the single health gate withdrawing it on unhealthy sidecar.
		caps = append(caps, agent.PrecisionSandboxCapability)
	}
	return agent.TelemetrySnapshot{
		Plugins:        t.pluginReg.EnabledPluginInfos(),
		HasPlugins:     true,
		Capabilities:   caps,
		SidecarHealthy: sidecarHealthy,
	}
}

// JudgeNode coordinates the non-privileged Judge Node runtime:
// 3-class Execution Class capacity pool, gRPC NodeControlService agent, and 127.0.0.1:2080 ops probes.
type JudgeNode struct {
	cfg        nodeconfig.NodeConfig
	clk        clock.Clock
	logger     *slog.Logger
	freeDiskFn func(string) (uint64, error)
	pluginReg  *pluginhost.Registry

	pool        *pool.Pool
	agent       *agent.Agent
	runner      *runner.Runner
	artifactMgr *artifact.Manager
	sidecar     broker.SidecarClient
	ownsSidecar bool
	sidecarMon  *broker.SidecarMonitor
	hostBroker  *broker.Broker
	metricsReg  *nodemetrics.Registry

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

	p, err := pool.NewWithIsolatedCPUs(cfg.PoolCapacity, cfg.IsolatedCPUs)
	if err != nil {
		return nil, err
	}
	pipeProxyCPU, err := pool.NormalizeCPUList(cfg.PipeProxyCPU)
	if err != nil {
		return nil, fmt.Errorf("invalid SIMULSYS_PIPE_PROXY_CPU %q: %w", cfg.PipeProxyCPU, err)
	}

	n := &JudgeNode{
		cfg:    cfg,
		clk:    clock.NewReal(),
		logger: slog.Default(),
		pool:   p,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(n)
		}
	}
	if n.pluginReg == nil {
		n.pluginReg = pluginhost.NewRegistry(cfg.EnabledPlugins)
		// Static built-in plugins compiled into simulsys-node are registered as available,
		// but stay strictly DISABLED unless explicitly enabled via cfg.EnabledPlugins.
		n.pluginReg.RegisterAvailable(objective.New())
		n.pluginReg.RegisterAvailable(subjective.New())
	} else {
		n.pluginReg.SetEnabledSelectors(cfg.EnabledPlugins)
	}
	n.pluginReg.SetClock(n.clk)
	n.pluginReg.SetLogger(n.logger)

	freeDiskFn := n.freeDiskFn
	if freeDiskFn == nil {
		freeDiskFn = ops.FreeDiskBytes
	}
	n.metricsReg = nodemetrics.NewRegistry(nodemetrics.Collectors{
		CacheBytesUsed: func() uint64 {
			return dirBytesUsed(cfg.WorkDir)
		},
		CacheBytesFree: func() uint64 {
			free, err := freeDiskFn(cfg.WorkDir)
			if err != nil {
				return 0
			}
			return free
		},
		PluginCircuits: func() []nodemetrics.PluginCircuitSample {
			infos := n.pluginReg.EnabledPluginInfos()
			out := make([]nodemetrics.PluginCircuitSample, 0, len(infos))
			for _, info := range infos {
				out = append(out, nodemetrics.PluginCircuitSample{
					PluginID:      info.GetPluginId(),
					PluginVersion: info.GetVersion(),
					CircuitState:  info.GetCircuitState(),
				})
			}
			return out
		},
	})
	n.pluginReg.SetPluginRestartCallbacks(n.metricsReg.InitPluginRestartCounter, n.metricsReg.IncPluginRestart)

	if n.sidecar == nil && strings.TrimSpace(cfg.GoJudgeAddr) != "" {
		sc, err := broker.NewGRPCSidecarClient(cfg.GoJudgeAddr)
		if err != nil {
			return nil, err
		}
		n.sidecar = sc
		n.ownsSidecar = true
	}

	if n.artifactMgr == nil {
		n.artifactMgr = artifact.NewManager(artifact.Config{
			StagingDir: cfg.StagingDir,
			BlobsDir:   cfg.BlobsDir,
			Clock:      n.clk,
		})
	}
	n.artifactMgr.SetCacheMetricsCallbacks(n.metricsReg.IncCacheHit, n.metricsReg.IncCacheMiss)

	hb, err := broker.New(broker.Config{
		ListenAddr:                  cfg.HostServiceAddr,
		WorkDir:                     cfg.WorkDir,
		Sidecar:                     n.sidecar,
		ArtifactManager:             n.artifactMgr,
		PipeProxyCPU:                pipeProxyCPU,
		MaxProcessGroupClockLimitMs: cfg.MaxProcessGroupClockLimitMs,
		Clock:                       n.clk,
		OnSandboxExec:               n.metricsReg.RecordSandboxExecution,
	})
	if err != nil {
		if n.ownsSidecar && n.sidecar != nil {
			_ = n.sidecar.Close()
		}
		return nil, err
	}
	n.hostBroker = hb

	// lang:* probing runs once, only when a Tier 1 sidecar address is configured, and only
	// adds capabilities (manual SIMULSYS_NODE_CAPABILITIES entries are merged by the agent).
	var langCaps []string
	switch {
	case n.langProbeSet && n.langProbe != nil:
		langCaps = n.langProbe()
	case !n.langProbeSet && strings.TrimSpace(cfg.GoJudgeAddr) != "":
		langCaps = ProbeLanguageCapabilities(nil, nil)
	}

	var ag *agent.Agent
	if n.sidecar != nil {
		n.sidecarMon = broker.NewSidecarMonitor(n.sidecar, cfg.SidecarProbeInterval, n.clk, func(bool) {
			if ag != nil {
				ag.SendUrgentHeartbeat()
			}
		})
	}

	telemetry := &nodeTelemetry{
		pluginReg:  n.pluginReg,
		sidecarMon: n.sidecarMon,
		langCaps:   langCaps,
	}

	ag, err = agent.New(agent.Config{
		Node:      cfg,
		Pool:      n.pool,
		Clock:     n.clk,
		Logger:    n.logger,
		Telemetry: telemetry,
		FreeDisk:  n.freeDiskFn,
	})
	if err != nil {
		if n.ownsSidecar && n.sidecar != nil {
			_ = n.sidecar.Close()
		}
		return nil, err
	}
	n.pluginReg.SetOnStateChange(ag.SendUrgentHeartbeat)

	dataDir := cfg.DataDir
	datasetDirFn := func(digest string) string {
		if dataDir == "" || digest == "" {
			return ""
		}
		return filepath.Join(dataDir, digest)
	}

	n.runner = runner.New(runner.Config{
		Pool:        n.pool,
		Registry:    n.pluginReg,
		Send:        ag.Send,
		UrgentHB:    ag.SendUrgentHeartbeat,
		DatasetDir:  datasetDirFn,
		ArtifactMgr: n.artifactMgr,
		HostBroker:  n.hostBroker,
		NodeID:      func() string { return ag.NodeID().String() },
		WorkDir:     cfg.WorkDir,
		Clock:       n.clk,
	})
	ag.SetExecutor(n.runner)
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

	if n.cfg.BundledPluginsDir != "" || n.cfg.PluginsDir != "" {
		if err := n.pluginReg.StartExternalPlugins(ctx, pluginhost.ExternalStartConfig{
			BundledPluginsDir: n.cfg.BundledPluginsDir,
			PluginsDir:        n.cfg.PluginsDir,
			WorkDir:           n.cfg.WorkDir,
			HostServiceAddr:   n.hostBroker.Addr(),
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
		MetricsHandler:    n.metricsReg.Handler(),
		OpsBearerToken:    n.cfg.OpsBearerToken,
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
	n.artifactMgr.DropIdleDatasets()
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

func (n *JudgeNode) MetricsRegistry() *nodemetrics.Registry {
	return n.metricsReg
}

func dirBytesUsed(root string) uint64 {
	if strings.TrimSpace(root) == "" {
		return 0
	}
	var total uint64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if fi, statErr := d.Info(); statErr == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			total += uint64(fi.Size())
		}
		return nil
	})
	return total
}
