//go:build !windows

package ops

import (
	"fmt"
	"syscall"
)

// FreeDiskBytes returns available free disk bytes for the filesystem containing dir.
func FreeDiskBytes(dir string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, fmt.Errorf("statfs(%q): %w", dir, err)
	}
	return stat.Bavail * uint64(stat.Bsize), nil
}
