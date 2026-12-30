package blobstore

import (
	"bytes"
	"context"
	"fmt"

	"simulsys/internal/shared/dataset"
)

// DatasetMove renames a file or an entire directory prefix.
type DatasetMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// StageDatasetMerge applies uploads over retained manifest entries keyed by
// their destination paths. Retained data never needs to be read or rehashed.
// The caller must defer Cleanup on success.
func (s *Service) StageDatasetMerge(ctx context.Context, retained map[string]dataset.Entry, files []DatasetFileInput) (*StagedDataset, error) {
	if len(files) > s.quotas.MaxDatasetFiles {
		return nil, fmt.Errorf("%w: dataset file count %d exceeds limit %d", ErrQuotaExceeded, len(files), s.quotas.MaxDatasetFiles)
	}
	seen := make(map[string]bool, len(files))
	count := len(retained)
	for _, f := range files {
		if _, err := ValidateRelativePath(f.Path); err != nil {
			return nil, err
		}
		if seen[f.Path] {
			return nil, fmt.Errorf("%w: duplicate path %q", ErrInvalidArchive, f.Path)
		}
		seen[f.Path] = true
		if _, exists := retained[f.Path]; !exists {
			count++
		}
	}
	if count > s.quotas.MaxDatasetFiles {
		return nil, fmt.Errorf("%w: too many files", ErrQuotaExceeded)
	}

	d := &StagedDataset{files: make([]stagedDatasetFile, 0, count)}
	for dest, entry := range retained {
		if seen[dest] {
			continue
		}
		if dest != entry.Path {
			if _, err := ValidateRelativePath(dest); err != nil {
				return nil, err
			}
		}
		d.totalBytes += entry.Size
		d.files = append(d.files, stagedDatasetFile{path: dest, mode: entry.Mode, size: entry.Size, sha: entry.SHA256})
	}
	if d.totalBytes > s.quotas.MaxDatasetTotalBytes {
		return nil, fmt.Errorf("%w: dataset too large", ErrQuotaExceeded)
	}
	for _, f := range files {
		r := f.Reader
		if r == nil {
			r = bytes.NewReader(nil)
		}
		remaining := s.quotas.MaxDatasetTotalBytes - d.totalBytes
		// A zero MaxSize disables the stream limit; still allow empty files at quota.
		temp, err := s.backend.StageStream(ctx, r, PutOptions{MaxSize: max(1, remaining)})
		if err != nil {
			d.Cleanup()
			return nil, err
		}
		d.totalBytes += temp.SizeBytes
		d.files = append(d.files, stagedDatasetFile{path: f.Path, mode: canonicalFileMode(f.Mode), temp: temp, size: temp.SizeBytes, sha: temp.SHA256})
		if d.totalBytes > s.quotas.MaxDatasetTotalBytes {
			d.Cleanup()
			return nil, fmt.Errorf("%w: dataset too large", ErrQuotaExceeded)
		}
	}
	return d, nil
}
