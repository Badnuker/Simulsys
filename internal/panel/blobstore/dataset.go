package blobstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/store"
)

// DatasetManifestEntry describes a single file in an immutable canonical Dataset Manifest.
type DatasetManifestEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
}

// DatasetManifest is the canonical immutable file-level CAS description of a Problem Revision dataset.
type DatasetManifest struct {
	FormatVersion int                    `json:"format_version"`
	Entries       []DatasetManifestEntry `json:"entries"`
}

// ContainsBlob reports whether the manifest includes a file with the given sha256 (or matches the manifest digest itself).
func (m DatasetManifest) ContainsBlob(sha256 string) bool {
	norm, err := NormalizeSHA256(sha256)
	if err != nil {
		return false
	}
	for _, e := range m.Entries {
		if e.SHA256 == norm {
			return true
		}
	}
	return false
}

// DatasetFileInput represents a single file supplied to CreateDatasetFromFiles.
type DatasetFileInput struct {
	Path   string
	Mode   os.FileMode
	Reader io.Reader
}

// DatasetOptions configures reference ownership and retention for a created dataset.
type DatasetOptions struct {
	OwnerType string // defaults to store.BlobOwnerDraftDataset (7d); use store.BlobOwnerDatasetManifest for permanent
	OwnerID   string // defaults to dataset_digest
	Tx        pgx.Tx // optional business transaction for atomic ownership
}

// DatasetResult summarizes a created CAS dataset and its pre-assembled single-node view.
type DatasetResult struct {
	DatasetDigest string
	Manifest      DatasetManifest
	ManifestJSON  []byte
	FileCount     int
	TotalBytes    int64
	DatasetDir    string
}

type stagedDatasetFile struct {
	path string
	mode string
	temp *StagedTemp
	size int64
	sha  string
}

// StagedDataset holds temporary uploads and retained CAS entries until the caller
// validates their final paths and binds the result in a business transaction.
type StagedDataset struct {
	files       []stagedDatasetFile
	totalBytes  int64
	controlFile []byte
}

func (d *StagedDataset) Cleanup() {
	for _, f := range d.files {
		if f.temp != nil {
			f.temp.Cleanup()
		}
	}
}

func (d *StagedDataset) Paths() []string {
	paths := make([]string, len(d.files))
	for i, f := range d.files {
		paths[i] = f.path
	}
	return paths
}

// ControlFile returns the archive's control file, or nil when absent.
func (d *StagedDataset) ControlFile() []byte {
	return d.controlFile
}

// DatasetArchiveControl exempts one root control file from dataset quotas,
// giving it an independent byte limit and excluding it from the manifest.
// The zero value keeps all archive files subject to ordinary dataset quotas.
type DatasetArchiveControl struct {
	Path         string
	MaxBytes     int64
	ReservedPath func(string) bool
}

func (c DatasetArchiveControl) classify(name string, isDir bool) (bool, error) {
	if c.Path == "" {
		return false, nil
	}
	if name == c.Path && !isDir {
		return true, nil
	}
	if c.ReservedPath(name) {
		return false, fmt.Errorf("%w: path %q uses reserved name %s", ErrInvalidArchive, name, c.Path)
	}
	return false, nil
}

func (c DatasetArchiveControl) read(r io.Reader, size uint64) ([]byte, error) {
	if size > uint64(c.MaxBytes) {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidArchive, c.Path, c.MaxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(r, c.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %q: %v", ErrInvalidArchive, c.Path, err)
	}
	if int64(len(data)) > c.MaxBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidArchive, c.Path, c.MaxBytes)
	}
	return data, nil
}

// CreateDatasetFromFiles builds an immutable canonical Dataset Manifest from a slice of files,
// persists blobs + manifest + blob_references atomically in PostgreSQL, and pre-assembles the
// single-node read-only hardlink view storage/datasets/<dataset_digest>/.
func (s *Service) CreateDatasetFromFiles(ctx context.Context, files []DatasetFileInput, opts DatasetOptions) (DatasetResult, error) {
	d, err := s.StageDatasetMerge(ctx, nil, files)
	if err != nil {
		return DatasetResult{}, err
	}
	defer d.Cleanup()
	return s.CommitDataset(ctx, d, opts)
}

// CreateDatasetFromTar streams a tar archive, enforces strict archive security checks (no path traversal,
// absolute paths, backslashes, symlinks, hardlinks, devices/FIFOs, duplicate/colliding paths, or quota violations),
// and persists the canonical CAS Dataset Manifest + hardlink view.
func (s *Service) CreateDatasetFromTar(ctx context.Context, r io.Reader, opts DatasetOptions) (DatasetResult, error) {
	return s.createDatasetArchive(ctx, r, false, opts)
}

// CreateDatasetFromTarGz decompresses a gzip-wrapped tar stream and ingests it with full security & quota checks.
func (s *Service) CreateDatasetFromTarGz(ctx context.Context, r io.Reader, opts DatasetOptions) (DatasetResult, error) {
	return s.createDatasetArchive(ctx, r, true, opts)
}

func (s *Service) createDatasetArchive(ctx context.Context, r io.Reader, gzipped bool, opts DatasetOptions) (DatasetResult, error) {
	d, err := s.stageDatasetTar(ctx, r, gzipped, DatasetArchiveControl{})
	if err != nil {
		return DatasetResult{}, err
	}
	defer d.Cleanup()
	return s.CommitDataset(ctx, d, opts)
}

// StageDatasetArchive stages a tar, tgz or zip upload before the caller takes
// any database locks. The caller must defer Cleanup on success.
func (s *Service) StageDatasetArchive(ctx context.Context, r io.Reader, format string, control DatasetArchiveControl) (*StagedDataset, error) {
	if format == "zip" {
		return s.stageDatasetZip(ctx, r, control)
	}
	return s.stageDatasetTar(ctx, r, format == "tgz", control)
}

func (s *Service) stageDatasetTar(ctx context.Context, r io.Reader, gzipped bool, control DatasetArchiveControl) (*StagedDataset, error) {
	if gzipped {
		gr, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid gzip stream: %v", ErrInvalidArchive, err)
		}
		defer gr.Close()
		r = gr
	}

	d := &StagedDataset{}
	if err := s.stageTarEntries(ctx, tar.NewReader(r), d, control); err != nil {
		d.Cleanup()
		return nil, err
	}
	return d, nil
}

func (s *Service) stageTarEntries(ctx context.Context, tr *tar.Reader, d *StagedDataset, control DatasetArchiveControl) error {
	seenPaths := make(map[string]struct{})
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: read tar header: %v", ErrInvalidArchive, err)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			name, _, err := normalizeTarPath(hdr.Name, true)
			if err != nil {
				return err
			}
			if _, err := control.classify(name, true); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			cleanPath, isRoot, err := normalizeTarPath(hdr.Name, false)
			if err != nil {
				return err
			}
			if isRoot {
				return fmt.Errorf("%w: regular file cannot have root path %q", ErrInvalidPath, hdr.Name)
			}
			if _, dup := seenPaths[cleanPath]; dup {
				return fmt.Errorf("%w: duplicate archive entry %q", ErrInvalidArchive, cleanPath)
			}
			seenPaths[cleanPath] = struct{}{}

			if hdr.Size < 0 {
				return fmt.Errorf("%w: negative file size for %q", ErrInvalidArchive, cleanPath)
			}
			isControl, err := control.classify(cleanPath, false)
			if err != nil {
				return err
			}
			if isControl {
				d.controlFile, err = control.read(tr, uint64(hdr.Size))
				if err != nil {
					return err
				}
				continue
			}
			if len(d.files) >= s.quotas.MaxDatasetFiles {
				return fmt.Errorf("%w: dataset exceeds max file count %d", ErrQuotaExceeded, s.quotas.MaxDatasetFiles)
			}
			remaining := s.quotas.MaxDatasetTotalBytes - d.totalBytes
			if hdr.Size > remaining {
				return fmt.Errorf("%w: dataset exceeds max total size %d bytes", ErrQuotaExceeded, s.quotas.MaxDatasetTotalBytes)
			}

			temp, err := s.backend.StageStream(ctx, tr, PutOptions{
				ExpectedSize: hdr.Size,
				MaxSize:      remaining,
			})
			if err != nil {
				return err
			}
			d.totalBytes += temp.SizeBytes
			d.files = append(d.files, stagedDatasetFile{
				path: cleanPath,
				mode: canonicalFileMode(os.FileMode(hdr.Mode)),
				temp: temp,
				size: temp.SizeBytes,
				sha:  temp.SHA256,
			})
		case tar.TypeSymlink:
			return fmt.Errorf("%w: symlink entry %q is forbidden", ErrUnsupportedMode, hdr.Name)
		case tar.TypeLink:
			return fmt.Errorf("%w: hardlink entry %q is forbidden", ErrUnsupportedMode, hdr.Name)
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return fmt.Errorf("%w: device/special file entry %q is forbidden", ErrUnsupportedMode, hdr.Name)
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			// Metadata headers handled by archive/tar; skip if surfaced.
			continue
		default:
			return fmt.Errorf("%w: unsupported tar entry type %q for %q", ErrInvalidArchive, hdr.Typeflag, hdr.Name)
		}
	}
}

// CommitDataset freezes a staged Dataset Manifest with its blob references.
func (s *Service) CommitDataset(ctx context.Context, d *StagedDataset, opts DatasetOptions) (DatasetResult, error) {
	stagedFiles, totalBytes := d.files, d.totalBytes
	// Sort entries lexicographically by Path and check for file-vs-directory prefix collisions.
	sort.Slice(stagedFiles, func(i, j int) bool {
		return stagedFiles[i].path < stagedFiles[j].path
	})
	if err := checkPathPrefixCollisions(stagedFiles); err != nil {
		return DatasetResult{}, err
	}

	entries := make([]DatasetManifestEntry, len(stagedFiles))
	// Map unique sha256 -> one StagedTemp (duplicates cleaned up after commit).
	uniqueTemps := make(map[string]*StagedTemp, len(stagedFiles)+1)
	uniqueMedia := make(map[string]string, len(stagedFiles)+1)
	for i, sf := range stagedFiles {
		entries[i] = DatasetManifestEntry{
			Path:   sf.path,
			SHA256: sf.sha,
			Size:   sf.size,
			Mode:   sf.mode,
		}
		if old, exists := uniqueTemps[sf.sha]; !exists || (old == nil && sf.temp != nil) {
			uniqueTemps[sf.sha] = sf.temp
			uniqueMedia[sf.sha] = "application/octet-stream"
		}
	}

	manifest := DatasetManifest{
		FormatVersion: 1,
		Entries:       entries,
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return DatasetResult{}, fmt.Errorf("marshal canonical dataset manifest: %w", err)
	}

	// Stage the canonical manifest JSON itself as a CAS blob (its sha256 IS the dataset_digest!).
	manifestTemp, err := s.backend.StageStream(ctx, bytes.NewReader(manifestJSON), PutOptions{
		ExpectedSize: int64(len(manifestJSON)),
		MediaType:    "application/json",
	})
	if err != nil {
		return DatasetResult{}, err
	}
	defer manifestTemp.Cleanup()

	datasetDigest := manifestTemp.SHA256
	if _, exists := uniqueTemps[datasetDigest]; !exists {
		uniqueTemps[datasetDigest] = manifestTemp
		uniqueMedia[datasetDigest] = "application/json"
	}

	// Sort unique digests lexicographically before acquiring PG FOR UPDATE locks to prevent deadlocks.
	sortedDigests := make([]string, 0, len(uniqueTemps))
	for d := range uniqueTemps {
		sortedDigests = append(sortedDigests, d)
	}
	sort.Strings(sortedDigests)

	ownerType := strings.TrimSpace(opts.OwnerType)
	if ownerType == "" {
		ownerType = store.BlobOwnerDraftDataset
	}
	ownerID := strings.TrimSpace(opts.OwnerID)
	if ownerID == "" {
		ownerID = datasetDigest
	}
	now := s.clk.Now().UTC()

	persist := func(ctx context.Context, tx pgx.Tx) error {
		for _, digest := range sortedDigests {
			tmp := uniqueTemps[digest]
			if tmp == nil {
				obj, err := s.dbStore.LockObjectForUpdateTx(ctx, tx, digest)
				if err != nil {
					return err
				}
				if obj.Status == store.BlobStatusDeleting {
					return ErrBlobDeleting
				}
			} else {
				_, promote, err := s.lockOrInsertBlobTx(ctx, tx, digest, tmp.SizeBytes, uniqueMedia[digest], now)
				if err != nil {
					return err
				}
				if promote {
					if _, err := s.backend.PromoteTemp(ctx, tmp); err != nil {
						return err
					}
				}
			}
		}

		// Persist dataset_manifests record idempotently.
		if err := s.dbStore.UpsertDatasetManifestTx(ctx, tx, store.DatasetManifestRecord{
			DatasetDigest:      datasetDigest,
			ManifestBlobSHA256: datasetDigest,
			ManifestJSON:       manifestJSON,
			FileCount:          len(entries),
			TotalBytes:         totalBytes,
			CreatedAt:          now,
		}); err != nil {
			return err
		}

		// Register synchronous blob_references for the manifest blob and every unique member blob.
		for _, digest := range sortedDigests {
			if _, err := s.insertRefLockedTx(ctx, tx, ReferenceSpec{
				BlobSHA256: digest,
				OwnerType:  ownerType,
				OwnerID:    ownerID,
				Visibility: store.BlobVisibilityHidden,
				Permanent:  ownerType == store.BlobOwnerDatasetManifest,
			}, now); err != nil {
				return err
			}
		}
		return nil
	}
	if opts.Tx != nil {
		err = persist(ctx, opts.Tx)
	} else {
		err = store.WithTx(ctx, s.pool, persist)
	}
	if err != nil {
		return DatasetResult{}, err
	}

	// Pre-assemble single-node zero-copy hardlink view storage/datasets/<dataset_digest>/.
	var datasetDir string
	if s.localFS != nil {
		dir, err := s.localFS.AssembleDatasetView(ctx, datasetDigest, manifest)
		if err != nil {
			return DatasetResult{}, fmt.Errorf("assemble single-node dataset view: %w", err)
		}
		datasetDir = dir
	}

	return DatasetResult{
		DatasetDigest: datasetDigest,
		Manifest:      manifest,
		ManifestJSON:  manifestJSON,
		FileCount:     len(entries),
		TotalBytes:    totalBytes,
		DatasetDir:    datasetDir,
	}, nil
}

// GetDatasetManifest loads a parsed DatasetManifest and its raw canonical JSON from PostgreSQL.
func (s *Service) GetDatasetManifest(ctx context.Context, datasetDigest string) (DatasetManifest, []byte, error) {
	return s.GetDatasetManifestTx(ctx, nil, datasetDigest)
}

// GetDatasetManifestTx reads using the caller's connection while a draft is locked.
func (s *Service) GetDatasetManifestTx(ctx context.Context, tx pgx.Tx, datasetDigest string) (DatasetManifest, []byte, error) {
	norm, err := NormalizeSHA256(datasetDigest)
	if err != nil {
		return DatasetManifest{}, nil, err
	}
	rec, err := s.dbStore.GetDatasetManifest(ctx, tx, norm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return DatasetManifest{}, nil, ErrNotFound
		}
		return DatasetManifest{}, nil, err
	}
	var m DatasetManifest
	if err := json.Unmarshal(rec.ManifestJSON, &m); err != nil {
		return DatasetManifest{}, nil, fmt.Errorf("unmarshal dataset manifest %s: %w", norm, err)
	}
	return m, rec.ManifestJSON, nil
}

// PinDatasetForRevisionTx registers permanent (expires_at = NULL) blob_references with
// owner_type = 'dataset_manifest' for the manifest blob and every unique member blob
// inside the caller's Problem Revision publish transaction, acquiring FOR UPDATE locks
// in sorted digest order to maintain strict exclusion with GC Phase 1.
func (s *Service) PinDatasetForRevisionTx(ctx context.Context, tx pgx.Tx, datasetDigest, revisionID string) error {
	norm, err := NormalizeSHA256(datasetDigest)
	if err != nil {
		return err
	}
	manifest, _, err := s.GetDatasetManifestTx(ctx, tx, norm)
	if err != nil {
		return err
	}
	digestSet := make(map[string]struct{}, len(manifest.Entries)+1)
	digestSet[norm] = struct{}{}
	for _, entry := range manifest.Entries {
		digestSet[entry.SHA256] = struct{}{}
	}
	sorted := make([]string, 0, len(digestSet))
	for d := range digestSet {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)

	for _, d := range sorted {
		if _, err := s.RegisterReferenceTx(ctx, tx, ReferenceSpec{
			BlobSHA256: d,
			OwnerType:  store.BlobOwnerDatasetManifest,
			OwnerID:    revisionID,
			Visibility: store.BlobVisibilityHidden,
			Permanent:  true,
		}); err != nil {
			return err
		}
	}
	return nil
}

// RebuildDatasets reconstructs every storage/datasets/<dataset_digest>/ read-only hardlink view
// from PostgreSQL dataset_manifests and storage/blobs/ (disaster recovery command).
func (s *Service) RebuildDatasets(ctx context.Context) (int, error) {
	if s.localFS == nil {
		return 0, errors.New("rebuild-datasets requires LocalFS backend")
	}
	if err := s.localFS.CleanupStaleDatasetTemps(); err != nil {
		return 0, err
	}
	records, err := s.dbStore.ListAllDatasetManifests(ctx)
	if err != nil {
		return 0, err
	}

	rebuilt := 0
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return rebuilt, err
		}
		var m DatasetManifest
		if err := json.Unmarshal(rec.ManifestJSON, &m); err != nil {
			return rebuilt, fmt.Errorf("unmarshal manifest %s: %w", rec.DatasetDigest, err)
		}
		// Force clean reconstruction to repair any missing or corrupted files in storage/datasets/<digest>/.
		if err := s.localFS.RemoveDatasetView(rec.DatasetDigest); err != nil {
			return rebuilt, fmt.Errorf("remove stale dataset view %s: %w", rec.DatasetDigest, err)
		}
		if _, err := s.localFS.AssembleDatasetView(ctx, rec.DatasetDigest, m); err != nil {
			return rebuilt, fmt.Errorf("rebuild dataset %s: %w", rec.DatasetDigest, err)
		}
		rebuilt++
	}
	return rebuilt, nil
}

// AssembleDatasetView builds storage/datasets/<dataset_digest>/ atomically using same-owner hardlinks
// from storage/blobs/<aa>/<bb>/<sha256> with zero byte copying.
func (l *LocalFS) AssembleDatasetView(ctx context.Context, datasetDigest string, manifest DatasetManifest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	finalDir, err := l.DatasetPath(datasetDigest)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(l.datasetsDir, 0o755); err != nil {
		return "", fmt.Errorf("localfs: ensure datasets dir: %w", err)
	}

	// Fast path: if already assembled, keep it.
	if fi, statErr := os.Stat(finalDir); statErr == nil && fi.IsDir() {
		return finalDir, nil
	}

	tmpDir := filepath.Join(l.datasetsDir, fmt.Sprintf(".tmp-%s-%s", datasetDigest[:12], randomHex(6)))
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", fmt.Errorf("localfs: create temp dataset dir: %w", err)
	}
	cleanupTmp := func() {
		_ = removeTreeWritable(tmpDir)
	}

	createdDirs := make(map[string]struct{})
	for _, entry := range manifest.Entries {
		if err := ctx.Err(); err != nil {
			cleanupTmp()
			return "", err
		}
		cleanRel, err := ValidateRelativePath(entry.Path)
		if err != nil {
			cleanupTmp()
			return "", err
		}
		blobPath, err := l.BlobPath(entry.SHA256)
		if err != nil {
			cleanupTmp()
			return "", err
		}
		dstPath := filepath.Join(tmpDir, filepath.FromSlash(cleanRel))
		parentDir := filepath.Dir(dstPath)
		if err := os.MkdirAll(parentDir, 0o755); err != nil {
			cleanupTmp()
			return "", fmt.Errorf("localfs: mkdir dataset subdir: %w", err)
		}
		createdDirs[parentDir] = struct{}{}

		// Zero-copy same-owner hardlink from blobs/ -> datasets/.
		if err := os.Link(blobPath, dstPath); err != nil {
			cleanupTmp()
			return "", fmt.Errorf("localfs: hardlink blob %s -> %s: %w", entry.SHA256, entry.Path, err)
		}
	}

	// On Unix, mark dataset directories read-only (0555) so local Judge Node views are strictly immutable.
	// On Windows, keep standard NTFS directory permissions so cleanup/tempdir removal works reliably
	// while still enforcing real NTFS hardlinks (verified via os.SameFile).
	if runtime.GOOS != "windows" {
		dirs := make([]string, 0, len(createdDirs))
		for d := range createdDirs {
			if d != tmpDir {
				dirs = append(dirs, d)
			}
		}
		// Chmod deepest subdirectories first.
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		for _, d := range dirs {
			_ = os.Chmod(d, 0o555)
		}
		_ = os.Chmod(tmpDir, 0o555)
	}

	if err := os.Rename(tmpDir, finalDir); err != nil {
		if fi, statErr := os.Stat(finalDir); statErr == nil && fi.IsDir() {
			cleanupTmp()
			return finalDir, nil
		}
		cleanupTmp()
		return "", fmt.Errorf("localfs: promote dataset view %s: %w", datasetDigest, err)
	}
	return finalDir, nil
}

// RemoveDatasetView safely removes storage/datasets/<dataset_digest>/ (idempotent on ENOENT).
func (l *LocalFS) RemoveDatasetView(datasetDigest string) error {
	finalDir, err := l.DatasetPath(datasetDigest)
	if err != nil {
		return err
	}
	return removeTreeWritable(finalDir)
}

// CleanupStaleDatasetTemps removes leftover .tmp-* directories under storage/datasets/.
func (l *LocalFS) CleanupStaleDatasetTemps() error {
	entries, err := os.ReadDir(l.datasetsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			_ = removeTreeWritable(filepath.Join(l.datasetsDir, e.Name()))
		}
	}
	return nil
}

// MakeTreeWritable ensures directories under root are writable (0755) so cleanup on Unix
// can remove read-only (0555) dataset views safely.
func MakeTreeWritable(root string) {
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return
	}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o755)
		} else if runtime.GOOS == "windows" {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
}

// RemoveTreeWritable makes any read-only directories under root writable and removes root idempotently.
func RemoveTreeWritable(root string) error {
	return removeTreeWritable(root)
}

func removeTreeWritable(root string) error {
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	MakeTreeWritable(root)
	if err := os.RemoveAll(root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func normalizeTarPath(raw string, isDir bool) (clean string, isRoot bool, err error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty tar entry path", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", false, fmt.Errorf("%w: NUL byte in tar entry path", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", false, fmt.Errorf("%w: backslash not permitted in tar entry %q", ErrInvalidPath, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("%w: absolute path not permitted: %q", ErrInvalidPath, raw)
	}
	trimmed := raw
	if isDir {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "." || trimmed == "./" || trimmed == "" {
		return "", true, nil
	}
	// Strip a single benign leading "./" commonly produced by `tar -cf out.tar .`.
	if strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
		if trimmed == "" || trimmed == "." {
			return "", true, nil
		}
	}
	validated, err := ValidateRelativePath(trimmed)
	if err != nil {
		return "", false, err
	}
	return validated, false, nil
}

func checkPathPrefixCollisions(sorted []stagedDatasetFile) error {
	for i := 0; i+1 < len(sorted); i++ {
		if strings.HasPrefix(sorted[i+1].path, sorted[i].path+"/") {
			return fmt.Errorf("%w: path %q collides with nested entry %q", ErrInvalidArchive, sorted[i].path, sorted[i+1].path)
		}
	}
	return nil
}

func canonicalFileMode(mode os.FileMode) string {
	if mode&0o111 != 0 {
		return "0755"
	}
	return "0644"
}
