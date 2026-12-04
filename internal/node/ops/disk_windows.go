//go:build windows

package ops

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// FreeDiskBytes returns available free disk bytes for the filesystem containing dir.
func FreeDiskBytes(dir string) (uint64, error) {
	pathPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, fmt.Errorf("utf16 path %q: %w", dir, err)
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(pathPtr, &freeBytesAvailable, &totalNumberOfBytes, &totalNumberOfFreeBytes); err != nil {
		return 0, fmt.Errorf("GetDiskFreeSpaceEx(%q): %w", dir, err)
	}
	return freeBytesAvailable, nil
}
