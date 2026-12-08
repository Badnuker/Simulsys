//go:build !windows

package diskspace

import (
	"fmt"
	"syscall"
)

// Stat returns free available and total bytes for the filesystem containing dir.
func Stat(dir string) (Stats, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return Stats{}, fmt.Errorf("statfs(%q): %w", dir, err)
	}
	bsize := uint64(st.Bsize)
	return Stats{
		FreeBytes:  st.Bavail * bsize,
		TotalBytes: st.Blocks * bsize,
	}, nil
}
