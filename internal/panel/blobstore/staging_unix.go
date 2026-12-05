//go:build unix

package blobstore

import (
	"os"
	"syscall"
)

const stagedReadFlags = os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func hasSingleStagingLink(_ *os.File, info os.FileInfo) (bool, error) {
	return info.Sys().(*syscall.Stat_t).Nlink == 1, nil
}
