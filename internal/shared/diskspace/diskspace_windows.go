//go:build windows

package diskspace

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Stat returns free available and total bytes for the filesystem containing dir.
func Stat(dir string) (Stats, error) {
	pathPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return Stats{}, fmt.Errorf("utf16 path %q: %w", dir, err)
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(pathPtr, &freeBytesAvailable, &totalNumberOfBytes, &totalNumberOfFreeBytes); err != nil {
		return Stats{}, fmt.Errorf("GetDiskFreeSpaceEx(%q): %w", dir, err)
	}
	return Stats{
		FreeBytes:  freeBytesAvailable,
		TotalBytes: totalNumberOfBytes,
	}, nil
}
