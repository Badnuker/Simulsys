package pluginhost

import (
	"context"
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

	"google.golang.org/grpc/health/grpc_health_v1"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/clock"
	"simulsys/sdk/go/pluginsdk"
)

// LaunchSpec carries the parameters required by a ProcessLauncher adapter to start one
// generation of an external Problem Plugin process.
type LaunchSpec struct {
	GenID           uint64
	Package         PluginPackage
	WorkDir         string
	HostServiceAddr string
	Logger          *slog.Logger
	Clock           clock.Clock
	LogBurst        int
	LogRefillPerSec float64
}

// LaunchedProcess represents one live external Problem Plugin process instance produced by
// a ProcessLauncher adapter (OS subprocess in production, in-memory fake in state-machine tests).
type LaunchedProcess struct {
	PID           int
	PluginClient  simulsysv1.ProblemPluginServiceClient
	HealthClient  grpc_health_v1.HealthClient
	WaitDone      <-chan error
	Exited        func() bool                // non-blocking check returning true once process exit has been observed
	ConfirmExited func(context.Context) bool // optional transport-drop check for OS teardown race (nil on in-memory fakes)
	VerifyConn    func() error               // optional transport security check (e.g. UDS 0600 permissions)
	RequestStop   func()                     // graceful stop signal (SIGTERM / stdin close)
	ForceKill     func()                     // hard kill (SIGKILL / TerminateJobObject)
	Cleanup       func()                     // idempotent cleanup of conn, log pumps, OS handles, and socket path
}

func (p *LaunchedProcess) hasExited() bool {
	if p == nil || p.Exited == nil {
		return false
	}
	return p.Exited()
}

func (p *LaunchedProcess) confirmExited(ctx context.Context) bool {
	if p.hasExited() {
		return true
	}
	if p != nil && p.ConfirmExited != nil {
		return p.ConfirmExited(ctx)
	}
	return false
}

func (p *LaunchedProcess) requestStop() {
	if p != nil && p.RequestStop != nil {
		p.RequestStop()
	}
}

func (p *LaunchedProcess) forceKill() {
	if p != nil && p.ForceKill != nil {
		p.ForceKill()
	}
}

func (p *LaunchedProcess) cleanup() {
	if p != nil && p.Cleanup != nil {
		p.Cleanup()
	}
}

// ProcessLauncher is the seam between ExternalSupervisor's supervision state machine and the
// concrete process/transport runtime. Production uses osProcessLauncher; tests may supply an
// in-memory fake adapter.
type ProcessLauncher interface {
	Launch(ctx context.Context, spec LaunchSpec) (*LaunchedProcess, error)
}

type osProcessLauncher struct {
	sockDir string
}

func newOSProcessLauncher() (*osProcessLauncher, error) {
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
	return &osProcessLauncher{sockDir: sockDir}, nil
}

func (l *osProcessLauncher) Close() error {
	if l != nil && l.sockDir != "" {
		return os.RemoveAll(l.sockDir)
	}
	return nil
}

func (l *osProcessLauncher) Launch(_ context.Context, spec LaunchSpec) (*LaunchedProcess, error) {
	listenAddr, sockPath, err := allocateListenAddr(l.sockDir, spec.GenID)
	if err != nil {
		return nil, err
	}

	cmdDir := spec.Package.Dir
	if spec.Package.Runtime.WorkingDirPolicy == WorkingDirPolicyWorkDir && strings.TrimSpace(spec.WorkDir) != "" {
		cmdDir = filepath.Join(spec.WorkDir, "plugins", spec.Package.Manifest.PluginID, spec.Package.Manifest.Version)
		if err := os.MkdirAll(cmdDir, 0o750); err != nil {
			return nil, fmt.Errorf("create plugin work_dir: %w", err)
		}
	}

	cmd := exec.Command(spec.Package.ResolvedExec, spec.Package.Runtime.Args...)
	cmd.Dir = cmdDir
	cmd.Env = buildPluginEnv(spec.Package.Runtime.EnvAllowlist, listenAddr, spec.HostServiceAddr)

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
		return nil, fmt.Errorf("start external plugin %s@%s: %w", spec.Package.Manifest.PluginID, spec.Package.Manifest.Version, err)
	}
	_ = pHandle.postStart(cmd)

	var pumpWG sync.WaitGroup
	stdoutPump := NewLogPump(spec.Logger, spec.Clock, LogPumpConfig{
		PluginID:      spec.Package.Manifest.PluginID,
		PluginVersion: spec.Package.Manifest.Version,
		Stream:        "stdout",
		MaxLineBytes:  MaxPluginLogLineBytes,
		Burst:         spec.LogBurst,
		RefillPerSec:  spec.LogRefillPerSec,
	})
	stderrPump := NewLogPump(spec.Logger, spec.Clock, LogPumpConfig{
		PluginID:      spec.Package.Manifest.PluginID,
		PluginVersion: spec.Package.Manifest.Version,
		Stream:        "stderr",
		MaxLineBytes:  MaxPluginLogLineBytes,
		Burst:         spec.LogBurst,
		RefillPerSec:  spec.LogRefillPerSec,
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

	var exited atomic.Bool
	exitedCh := make(chan struct{})
	waitDone := make(chan error, 1)
	go func() {
		waitErr := cmd.Wait()
		exited.Store(true)
		close(exitedCh)
		waitDone <- waitErr
	}()

	conn, err := pluginsdk.DialLocalGRPC(listenAddr)
	if err != nil {
		pHandle.forceKill()
		<-waitDone
		pumpWG.Wait()
		pHandle.close()
		if sockPath != "" {
			_ = os.Remove(sockPath)
		}
		return nil, fmt.Errorf("dial plugin %s: %w", listenAddr, err)
	}

	var cleanupOnce sync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			_ = conn.Close()
			// Ensure any lingering grandchildren in the process group / job object are terminated.
			pHandle.forceKill()
			pumpWG.Wait()
			pHandle.close()
			if sockPath != "" {
				_ = os.Remove(sockPath)
			}
		})
	}

	pid := cmd.Process.Pid
	confirmExited := func(ctx context.Context) bool {
		if exited.Load() || !ProcessAlive(pid) {
			return true
		}
		// On Windows (and heavily loaded Unix), the kernel can RST the child's local socket
		// milliseconds before cmd.Wait() finishes reaping the process handle. Wait briefly
		// on exitedCh (waking immediately when cmd.Wait returns) only after a transport drop.
		t := time.NewTimer(100 * time.Millisecond)
		defer t.Stop()
		select {
		case <-exitedCh:
			return true
		case <-ctx.Done():
			return exited.Load()
		case <-t.C:
			return exited.Load() || !ProcessAlive(pid)
		}
	}

	return &LaunchedProcess{
		PID:           pid,
		PluginClient:  simulsysv1.NewProblemPluginServiceClient(conn),
		HealthClient:  grpc_health_v1.NewHealthClient(conn),
		WaitDone:      waitDone,
		Exited:        exited.Load,
		ConfirmExited: confirmExited,
		VerifyConn:    func() error { return verifySocketPermissions(sockPath) },
		RequestStop: func() {
			_ = conn.Close()
			pHandle.requestGracefulStop()
		},
		ForceKill: pHandle.forceKill,
		Cleanup:   cleanup,
	}, nil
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
