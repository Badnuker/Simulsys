package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/shared/logging"
)

func main() {
	envCfg := nodeconfig.LoadNodeConfigFromEnv()
	logger := logging.NewLogger(os.Stdout, envCfg.LogLevel, envCfg.LogFormat)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		logger.Error("simulsys-node exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	return runWithHooks(ctx, args, nil)
}

func runWithHooks(ctx context.Context, args []string, onStarted func(opsAddr string)) error {
	cfg := nodeconfig.LoadNodeConfigFromEnv()

	var enabledPluginsCSV string
	var capabilitiesCSV string
	var drainTimeoutSec int
	var lwSlots, isoSlots, heavyCores int
	var isoMemMB, heavyMemMB int64

	fs := flag.NewFlagSet("simulsys-node", flag.ContinueOnError)
	fs.StringVar(&cfg.PanelAddr, "panel-addr", cfg.PanelAddr, "Panel control plane gRPC address (host:port or unix:///path)")
	fs.StringVar(&cfg.OpsAddr, "ops-addr", cfg.OpsAddr, "Local ops probes listen address (default 127.0.0.1:2080)")
	fs.StringVar(&cfg.WorkDir, "work-dir", cfg.WorkDir, "Local Judge Node working directory")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Optional read-only dataset directory")
	fs.StringVar(&cfg.StagingDir, "staging-dir", cfg.StagingDir, "Optional staging directory for artifact commit")
	fs.StringVar(&cfg.PluginsDir, "plugins-dir", cfg.PluginsDir, "Optional root directory containing external Plugin Packages")
	fs.StringVar(&cfg.NodeName, "node-name", cfg.NodeName, "Logical Judge Node display name")
	fs.StringVar(&cfg.EnrollmentToken, "enrollment-token", cfg.EnrollmentToken, "One-time Enrollment Token for initial registration")
	fs.StringVar(&cfg.CredentialFile, "credential-file", cfg.CredentialFile, "Path to persist Node Credential JSON (0600)")
	fs.StringVar(&enabledPluginsCSV, "enabled-plugins", strings.Join(cfg.EnabledPlugins, ","), "Comma-separated explicitly enabled Problem Plugins")
	fs.StringVar(&capabilitiesCSV, "capabilities", strings.Join(cfg.Capabilities, ","), "Comma-separated Node Capabilities")
	fs.BoolVar(&cfg.LocalInsecureTransport, "local-insecure-transport", cfg.LocalInsecureTransport, "Allow plaintext control-plane gRPC ONLY to loopback/UDS/private network")
	fs.StringVar(&cfg.TLSCAFile, "tls-ca", cfg.TLSCAFile, "Panel control-plane TLS CA PEM file")
	fs.StringVar(&cfg.TLSCertFile, "tls-cert", cfg.TLSCertFile, "Optional mTLS client certificate PEM file")
	fs.StringVar(&cfg.TLSKeyFile, "tls-key", cfg.TLSKeyFile, "Optional mTLS client private key PEM file")
	fs.StringVar(&cfg.TLSServerName, "tls-server-name", cfg.TLSServerName, "Optional TLS server name override")
	fs.IntVar(&drainTimeoutSec, "drain-timeout-seconds", int(cfg.DrainTimeout.Seconds()), "Graceful SIGTERM drain timeout in seconds")
	fs.Uint64Var(&cfg.MinFreeDiskBytes, "min-free-disk-bytes", cfg.MinFreeDiskBytes, "Minimum free disk bytes required for /readyz")
	fs.IntVar(&lwSlots, "lightweight-slots", int(cfg.PoolCapacity.LightweightSlots), "Lightweight Execution Class concurrency slots")
	fs.IntVar(&isoSlots, "isolated-slots", int(cfg.PoolCapacity.IsolatedSingleSlots), "Isolated-single Execution Class slots")
	fs.Int64Var(&isoMemMB, "isolated-memory-mb", cfg.PoolCapacity.IsolatedSingleMemoryMB, "Isolated-single Execution Class memory limit (MB)")
	fs.IntVar(&heavyCores, "heavy-cpu-cores", int(cfg.PoolCapacity.HeavyParallelCPUCores), "Heavy-parallel Execution Class CPU cores")
	fs.Int64Var(&heavyMemMB, "heavy-memory-mb", cfg.PoolCapacity.HeavyParallelMemoryMB, "Heavy-parallel Execution Class memory limit (MB)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg.EnabledPlugins = splitCSV(enabledPluginsCSV)
	cfg.Capabilities = splitCSV(capabilitiesCSV)
	if drainTimeoutSec > 0 {
		cfg.DrainTimeout = time.Duration(drainTimeoutSec) * time.Second
	}
	cfg.PoolCapacity.LightweightSlots = int32(lwSlots)
	cfg.PoolCapacity.IsolatedSingleSlots = int32(isoSlots)
	cfg.PoolCapacity.IsolatedSingleMemoryMB = isoMemMB
	cfg.PoolCapacity.HeavyParallelCPUCores = int32(heavyCores)
	cfg.PoolCapacity.HeavyParallelMemoryMB = heavyMemMB

	node, err := nodeapp.NewJudgeNode(cfg)
	if err != nil {
		return err
	}
	if err := node.Start(ctx); err != nil {
		return err
	}

	slog.Info("simulsys-node started",
		"node_id", node.NodeID().String(),
		"panel_addr", cfg.PanelAddr,
		"ops_addr", node.OpsAddr(),
	)
	if onStarted != nil {
		onStarted(node.OpsAddr())
	}

	<-ctx.Done()
	slog.Info("simulsys-node received shutdown signal, draining with Credit=0", "drain_timeout", cfg.DrainTimeout.String())

	shutCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout+10*time.Second)
	defer cancel()
	return node.Shutdown(shutCtx)
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
