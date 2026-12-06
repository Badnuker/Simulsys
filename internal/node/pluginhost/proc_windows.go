//go:build windows

package pluginhost

import (
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const statusStillActive = 259

type procHandle struct {
	mu      sync.Mutex
	pid     int
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	job     windows.Handle
	closed  bool
}

func configureProcessGroup(cmd *exec.Cmd) (*procHandle, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("create plugin stdin pipe: %w", err)
	}
	return &procHandle{
		cmd:   cmd,
		stdin: stdin,
	}, nil
}

func (h *procHandle) postStart(cmd *exec.Cmd) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	h.pid = cmd.Process.Pid

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil
	}

	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(h.pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return nil
	}
	h.job = job
	return nil
}

func (h *procHandle) requestGracefulStop() {
	h.mu.Lock()
	stdin := h.stdin
	h.stdin = nil
	h.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
}

func (h *procHandle) forceKill() {
	h.mu.Lock()
	job := h.job
	cmd := h.cmd
	stdin := h.stdin
	h.stdin = nil
	h.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if job != 0 {
		_ = windows.TerminateJobObject(job, 1)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (h *procHandle) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	job := h.job
	h.job = 0
	stdin := h.stdin
	h.stdin = nil
	h.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if job != 0 {
		// Because JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE is set, closing the job guarantees
		// any lingering grandchild processes are also terminated atomically by the kernel.
		_ = windows.CloseHandle(job)
	}
}

func allocateListenAddr(_ string, _ uint64) (listenAddr string, sockPath string, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("allocate loopback plugin port: %w", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr, "", nil
}

func verifySocketPermissions(_ string) error {
	return nil
}

// ProcessAlive reports whether an OS process with the given PID is still running.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return false
	}
	return exitCode == statusStillActive
}
