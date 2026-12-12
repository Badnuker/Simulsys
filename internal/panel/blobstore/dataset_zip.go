package blobstore

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// stageDatasetZip spools the compressed archive to disk for ZIP's random-access directory.
func (s *Service) stageDatasetZip(ctx context.Context, r io.Reader, control DatasetArchiveControl) (*StagedDataset, error) {
	f, err := os.CreateTemp("", "simulsys-dataset-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	limit := s.quotas.MaxDatasetTotalBytes + 16<<20 + control.MaxBytes
	size, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if size > limit {
		return nil, ErrQuotaExceeded
	}
	archive, err := zip.NewReader(f, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
	}
	files := make([]DatasetFileInput, 0, min(len(archive.File), s.quotas.MaxDatasetFiles))
	var controlEntry *zip.File
	var total uint64
	for _, entry := range archive.File {
		mode := entry.Mode()
		name, root, err := normalizeTarPath(entry.Name, mode.IsDir())
		if err != nil {
			return nil, err
		}
		isControl, err := control.classify(name, mode.IsDir())
		if err != nil {
			return nil, err
		}
		if mode.IsDir() {
			continue
		}
		if root || !mode.IsRegular() {
			return nil, fmt.Errorf("%w: ZIP entry %q is not a regular file", ErrUnsupportedMode, entry.Name)
		}
		if isControl {
			if controlEntry != nil {
				return nil, fmt.Errorf("%w: duplicate archive entry %q", ErrInvalidArchive, name)
			}
			controlEntry = entry
			continue
		}
		if len(files) == s.quotas.MaxDatasetFiles || entry.UncompressedSize64 > uint64(s.quotas.MaxDatasetTotalBytes)-total {
			return nil, ErrQuotaExceeded
		}
		total += entry.UncompressedSize64
		reader := &zipDatasetReader{file: entry}
		files = append(files, DatasetFileInput{Path: name, Mode: mode, Reader: reader})
	}
	var controlData []byte
	if controlEntry != nil {
		r, err := controlEntry.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: open %q: %v", ErrInvalidArchive, control.Path, err)
		}
		controlData, err = control.read(r, controlEntry.UncompressedSize64)
		_ = r.Close()
		if err != nil {
			return nil, err
		}
	}
	defer func() {
		for _, input := range files {
			reader := input.Reader.(*zipDatasetReader)
			if reader.inner != nil {
				_ = reader.inner.Close()
			}
		}
	}()
	staged, err := s.StageDatasetMerge(ctx, nil, files)
	if err != nil {
		if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
		}
		return nil, err
	}
	staged.controlFile = controlData
	return staged, nil
}

type zipDatasetReader struct {
	file  *zip.File
	inner io.ReadCloser
}

func (r *zipDatasetReader) Read(p []byte) (int, error) {
	if r.file == nil {
		return 0, io.EOF
	}
	if r.inner == nil {
		reader, err := r.file.Open()
		if err != nil {
			return 0, err
		}
		r.inner = reader
	}
	n, err := r.inner.Read(p)
	if err != nil {
		_ = r.inner.Close()
		r.inner = nil
		r.file = nil
	}
	return n, err
}
