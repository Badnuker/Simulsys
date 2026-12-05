package blobstore

import (
	"os"

	"golang.org/x/sys/windows"
)

const stagedReadFlags = os.O_RDONLY

func hasSingleStagingLink(f *os.File, _ os.FileInfo) (bool, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return false, err
	}
	return info.NumberOfLinks == 1, nil
}
