//go:build !windows

package pluginhost

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

type procHandle struct {
	pid int
}

func configureProcessGroup(cmd *exec.Cmd) (*procHandle, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	return &procHandle{}, nil
}

func (h *procHandle) postStart(cmd *exec.Cmd) error {
	if cmd != nil && cmd.Process != nil {
		h.pid = cmd.Process.Pid
	}
	return nil
}

func (h *procHandle) requestGracefulStop() {
	if h == nil || h.pid <= 0 {
		return
	}
	_ = syscall.Kill(-h.pid, syscall.SIGTERM)
}

func (h *procHandle) forceKill() {
	if h == nil || h.pid <= 0 {
		return
	}
	_ = syscall.Kill(-h.pid, syscall.SIGKILL)
}

func (h *procHandle) close() {}

func allocateListenAddr(sockDir string, genID uint64) (listenAddr string, sockPath string, err error) {
	sockPath = filepath.Join(sockDir, fmt.Sprintf("p-%d.sock", genID))
	_ = os.Remove(sockPath)
	return "unix://" + sockPath, sockPath, nil
}

func verifySocketPermissions(sockPath string) error {
	if sockPath == "" {
		return nil
	}
	info, err := os.Stat(sockPath)
	if err != nil {
		return fmt.Errorf("stat unix socket %q: %w", sockPath, err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("unix socket %q has insecure permissions %#o (must be 0600)", sockPath, perm)
	}
	return nil
}

// ProcessAlive reports whether an OS process with the given PID is still running.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}
