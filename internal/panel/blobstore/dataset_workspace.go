package blobstore

import (
	"context"
	"fmt"
	"strings"
)

// DatasetMove renames a file or an entire directory prefix.
type DatasetMove struct {
	From string `json:"from"`
	To string `json:"to"`
}

// MergeDataset applies changes to a manifest while retaining unchanged CAS blobs.
func (s *Service) MergeDataset(ctx context.Context, base string, files []DatasetFileInput, deletes []string, moves []DatasetMove, opts DatasetOptions) (DatasetResult, error) {
	entries := map[string]stagedDatasetFile{}
	if base != "" {
		m, _, err := s.GetDatasetManifest(ctx, base)
		if err != nil { return DatasetResult{}, err }
		for _, e := range m.Entries {
			entries[e.Path] = stagedDatasetFile{path: e.Path, mode: e.Mode, size: e.Size, sha: e.SHA256}
		}
	}
	for _, raw := range deletes {
		p, err := ValidateRelativePath(raw); if err != nil { return DatasetResult{}, err }
		for name := range entries { if name == p || strings.HasPrefix(name, p+"/") { delete(entries, name) } }
	}
	for _, move := range moves {
		from, err := ValidateRelativePath(move.From); if err != nil { return DatasetResult{}, err }
		to, err := ValidateRelativePath(move.To); if err != nil { return DatasetResult{}, err }
		if from == to || strings.HasPrefix(to, from+"/") { return DatasetResult{}, fmt.Errorf("%w: invalid rename", ErrInvalidPath) }
		changed := map[string]stagedDatasetFile{}
		for name, e := range entries { if name == from || strings.HasPrefix(name, from+"/") { e.path = to + strings.TrimPrefix(name, from); changed[e.path] = e } }
		for name := range entries { if name == from || strings.HasPrefix(name, from+"/") { delete(entries, name) } }
		for name, e := range changed { if _, exists := entries[name]; exists { return DatasetResult{}, fmt.Errorf("%w: destination exists", ErrInvalidArchive) }; entries[name] = e }
	}
	added, _, err := s.stageDatasetFiles(ctx, files)
	if err != nil { return DatasetResult{}, err }
	defer func() { for _, f := range added { f.temp.Cleanup() } }()
	for _, e := range added { entries[e.path] = e }
	if len(entries) > s.quotas.MaxDatasetFiles { return DatasetResult{}, fmt.Errorf("%w: too many files", ErrQuotaExceeded) }
	staged := make([]stagedDatasetFile, 0, len(entries))
	var total int64
	for _, e := range entries {
		total += e.size
		if total > s.quotas.MaxDatasetTotalBytes { return DatasetResult{}, fmt.Errorf("%w: dataset too large", ErrQuotaExceeded) }
		staged = append(staged, e)
	}
	return s.commitStagedDataset(ctx, staged, total, opts)
}
