package blobstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// LocalFSOption customizes LocalFS construction.
type LocalFSOption func(*LocalFS)

// WithRenameFunc overrides the underlying rename function (used to test cross-volume EXDEV fallback).
func WithRenameFunc(fn func(oldpath, newpath string) error) LocalFSOption {
	return func(l *LocalFS) {
		if fn != nil {
			l.renameFn = fn
		}
	}
}

// LocalFS implements BlobStore on a local filesystem with layout:
//
//	<root>/blobs/<aa>/<bb>/<sha256>
//	<root>/datasets/<dataset_digest>/
//	<root>/staging/<node_id>/
//	<root>/tmp/
type LocalFS struct {
	root        string
	blobsDir    string
	datasetsDir string
	stagingDir  string
	tmpDir      string
	renameFn    func(oldpath, newpath string) error
}

// NewLocalFS initializes the LocalFS directory hierarchy under root.
func NewLocalFS(root string, opts ...LocalFSOption) (*LocalFS, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("localfs: root directory is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("localfs: resolve root: %w", err)
	}

	l := &LocalFS{
		root:        absRoot,
		blobsDir:    filepath.Join(absRoot, "blobs"),
		datasetsDir: filepath.Join(absRoot, "datasets"),
		stagingDir:  filepath.Join(absRoot, "staging"),
		tmpDir:      filepath.Join(absRoot, "tmp"),
		renameFn:    os.Rename,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(l)
		}
	}

	for _, dir := range []string{l.root, l.blobsDir, l.datasetsDir, l.stagingDir, l.tmpDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("localfs: ensure dir %s: %w", dir, err)
		}
	}
	return l, nil
}

func (l *LocalFS) BackendName() string { return "localfs" }
func (l *LocalFS) RootDir() string     { return l.root }
func (l *LocalFS) BlobsDir() string    { return l.blobsDir }
func (l *LocalFS) DatasetsDir() string { return l.datasetsDir }
func (l *LocalFS) StagingDir() string  { return l.stagingDir }

// NodeStagingDir returns the staging directory path for a validated nodeID.
func (l *LocalFS) NodeStagingDir(nodeID string) (string, error) {
	if !isSafeSingleSegment(nodeID) {
		return "", fmt.Errorf("%w: invalid node_id %q", ErrInvalidPath, nodeID)
	}
	return filepath.Join(l.stagingDir, nodeID), nil
}

// BlobPath returns the sharded filesystem path <root>/blobs/<aa>/<bb>/<sha256>.
func (l *LocalFS) BlobPath(digest string) (string, error) {
	d, err := NormalizeSHA256(digest)
	if err != nil {
		return "", err
	}
	return filepath.Join(l.blobsDir, d[:2], d[2:4], d), nil
}

// DatasetPath returns <root>/datasets/<dataset_digest>.
func (l *LocalFS) DatasetPath(datasetDigest string) (string, error) {
	d, err := NormalizeSHA256(datasetDigest)
	if err != nil {
		return "", err
	}
	return filepath.Join(l.datasetsDir, d), nil
}

// CheckReady verifies that LocalFS directories exist and tmp/ is readable and writable.
func (l *LocalFS) CheckReady(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, dir := range []string{l.blobsDir, l.datasetsDir, l.stagingDir, l.tmpDir} {
		fi, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("stat %s: %w", filepath.Base(dir), err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", filepath.Base(dir))
		}
	}
	probe, err := os.CreateTemp(l.tmpDir, ".readyz-*")
	if err != nil {
		return fmt.Errorf("write probe failed: %w", err)
	}
	probePath := probe.Name()
	_, writeErr := probe.WriteString("ok")
	closeErr := probe.Close()
	removeErr := os.Remove(probePath)
	if writeErr != nil {
		return fmt.Errorf("write probe content failed: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close probe failed: %w", closeErr)
	}
	if removeErr != nil {
		return fmt.Errorf("cleanup probe failed: %w", removeErr)
	}
	return nil
}

// StageStream streams r into tmp/, computing SHA-256 and enforcing MaxSize / ExpectedSize / ExpectedSHA256.
// Callers MUST call either PromoteTemp or temp.Cleanup().
func (l *LocalFS) StageStream(ctx context.Context, r io.Reader, opts PutOptions) (*StagedTemp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var wantSHA string
	if strings.TrimSpace(opts.ExpectedSHA256) != "" {
		norm, err := NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return nil, err
		}
		wantSHA = norm
	}
	if opts.MaxSize > 0 && opts.ExpectedSize > opts.MaxSize {
		return nil, fmt.Errorf("%w: expected size %d exceeds limit %d", ErrQuotaExceeded, opts.ExpectedSize, opts.MaxSize)
	}

	tmpFile, err := os.CreateTemp(l.tmpDir, "upload-*")
	if err != nil {
		return nil, fmt.Errorf("localfs: create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	removeTmp := func() {
		_ = os.Remove(tmpPath)
	}

	hasher := sha256.New()
	var total int64
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			_ = tmpFile.Close()
			removeTmp()
			return nil, err
		}
		n, readErr := r.Read(buf)
		if n > 0 {
			total += int64(n)
			if opts.MaxSize > 0 && total > opts.MaxSize {
				_ = tmpFile.Close()
				removeTmp()
				return nil, fmt.Errorf("%w: stream exceeded max size %d bytes", ErrQuotaExceeded, opts.MaxSize)
			}
			if _, wErr := tmpFile.Write(buf[:n]); wErr != nil {
				_ = tmpFile.Close()
				removeTmp()
				return nil, fmt.Errorf("localfs: write temp file: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmpFile.Close()
			removeTmp()
			return nil, fmt.Errorf("localfs: read stream: %w", readErr)
		}
	}

	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		removeTmp()
		return nil, fmt.Errorf("localfs: sync temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		removeTmp()
		return nil, fmt.Errorf("localfs: close temp file: %w", err)
	}

	if opts.ExpectedSize > 0 && total != opts.ExpectedSize {
		removeTmp()
		return nil, fmt.Errorf("%w: expected %d bytes, got %d", ErrSizeMismatch, opts.ExpectedSize, total)
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if wantSHA != "" && gotSHA != wantSHA {
		removeTmp()
		return nil, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, wantSHA, gotSHA)
	}

	return &StagedTemp{
		Path:      tmpPath,
		SHA256:    gotSHA,
		SizeBytes: total,
		cleanup:   removeTmp,
	}, nil
}

// PromoteTemp atomically moves a staged temp file into blobs/<aa>/<bb>/<sha256>.
// If the target blob already exists, the temp file is removed and existed=true is returned.
func (l *LocalFS) PromoteTemp(ctx context.Context, temp *StagedTemp) (bool, error) {
	if temp == nil {
		return false, errors.New("localfs: nil staged temp")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	target, err := l.BlobPath(temp.SHA256)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return false, fmt.Errorf("localfs: ensure blob shard dir: %w", err)
	}

	// Fast dedup check: if already present, discard temp.
	if fi, statErr := os.Stat(target); statErr == nil && !fi.IsDir() {
		temp.Cleanup()
		return true, nil
	}

	if runtime.GOOS != "windows" {
		_ = os.Chmod(temp.Path, 0o444)
	}
	if err := l.renameFn(temp.Path, target); err != nil {
		// On Windows or concurrent races, if target now exists, treat as dedup.
		if fi, statErr := os.Stat(target); statErr == nil && !fi.IsDir() {
			temp.Cleanup()
			return true, nil
		}
		return false, fmt.Errorf("localfs: promote temp to %s: %w", target, err)
	}
	// Promoted successfully; disarm cleanup.
	temp.cleanup = nil
	return false, nil
}

// PutStream streams r, verifies SHA-256 / size / MaxSize, and atomically places it into blobs/.
func (l *LocalFS) PutStream(ctx context.Context, r io.Reader, opts PutOptions) (PutResult, error) {
	temp, err := l.StageStream(ctx, r, opts)
	if err != nil {
		return PutResult{}, err
	}
	existed, err := l.PromoteTemp(ctx, temp)
	if err != nil {
		temp.Cleanup()
		return PutResult{}, err
	}
	return PutResult{
		SHA256:    temp.SHA256,
		SizeBytes: temp.SizeBytes,
		Existed:   existed,
	}, nil
}

// VerifiedStagedSource holds a validated file path inside storage/staging/<node_id>/ ready for promotion.
type VerifiedStagedSource struct {
	FullPath  string
	SHA256    string
	SizeBytes int64
}

// VerifyStagedFile validates a staged file under storage/staging/<node_id>/<relPath> against
// path traversal, symlinks, non-regular files, MaxSize, ExpectedSize, and ExpectedSHA256.
func (l *LocalFS) VerifyStagedFile(ctx context.Context, nodeID, relPath string, opts PutOptions) (VerifiedStagedSource, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedStagedSource{}, err
	}
	nodeDir, err := l.NodeStagingDir(nodeID)
	if err != nil {
		return VerifiedStagedSource{}, err
	}
	cleanRel, err := ValidateRelativePath(relPath)
	if err != nil {
		return VerifiedStagedSource{}, err
	}

	fullPath := filepath.Join(nodeDir, filepath.FromSlash(cleanRel))
	// Check every path component from nodeDir down to fullPath for symlinks.
	if err := rejectSymlinksInSubpath(nodeDir, cleanRel); err != nil {
		return VerifiedStagedSource{}, err
	}

	lfi, err := os.Lstat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return VerifiedStagedSource{}, ErrNotFound
		}
		return VerifiedStagedSource{}, fmt.Errorf("localfs: lstat staged file: %w", err)
	}
	if !lfi.Mode().IsRegular() {
		return VerifiedStagedSource{}, fmt.Errorf("%w: staged path must be a regular file", ErrUnsupportedMode)
	}
	if opts.MaxSize > 0 && lfi.Size() > opts.MaxSize {
		return VerifiedStagedSource{}, fmt.Errorf("%w: staged file size %d exceeds limit %d", ErrQuotaExceeded, lfi.Size(), opts.MaxSize)
	}

	var wantSHA string
	if strings.TrimSpace(opts.ExpectedSHA256) != "" {
		norm, err := NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return VerifiedStagedSource{}, err
		}
		wantSHA = norm
	}

	f, err := os.Open(fullPath)
	if err != nil {
		return VerifiedStagedSource{}, fmt.Errorf("localfs: open staged file: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	var total int64
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return VerifiedStagedSource{}, err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			total += int64(n)
			if opts.MaxSize > 0 && total > opts.MaxSize {
				return VerifiedStagedSource{}, fmt.Errorf("%w: staged file exceeded limit %d", ErrQuotaExceeded, opts.MaxSize)
			}
			_, _ = hasher.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return VerifiedStagedSource{}, fmt.Errorf("localfs: read staged file: %w", readErr)
		}
	}

	if opts.ExpectedSize > 0 && total != opts.ExpectedSize {
		return VerifiedStagedSource{}, fmt.Errorf("%w: expected %d bytes, got %d", ErrSizeMismatch, opts.ExpectedSize, total)
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if wantSHA != "" && gotSHA != wantSHA {
		return VerifiedStagedSource{}, fmt.Errorf("%w: expected %s, got %s", ErrDigestMismatch, wantSHA, gotSHA)
	}

	return VerifiedStagedSource{
		FullPath:  fullPath,
		SHA256:    gotSHA,
		SizeBytes: total,
	}, nil
}

// PromoteStagedFile moves a verified staged file into blobs/<aa>/<bb>/<sha256> via atomic rename,
// automatically falling back to verified streaming copy + remove on cross-device (EXDEV) errors.
func (l *LocalFS) PromoteStagedFile(ctx context.Context, src VerifiedStagedSource) (existed bool, fellBackToCopy bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	target, err := l.BlobPath(src.SHA256)
	if err != nil {
		return false, false, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return false, false, fmt.Errorf("localfs: ensure blob shard dir: %w", err)
	}

	// Dedup fast path.
	if fi, statErr := os.Stat(target); statErr == nil && !fi.IsDir() {
		_ = os.Remove(src.FullPath)
		return true, false, nil
	}

	if runtime.GOOS != "windows" {
		_ = os.Chmod(src.FullPath, 0o444)
	}
	renameErr := l.renameFn(src.FullPath, target)
	if renameErr == nil {
		return false, false, nil
	}
	if !isCrossDeviceError(renameErr) {
		// Check if another writer raced and placed the exact same CAS blob.
		if fi, statErr := os.Stat(target); statErr == nil && !fi.IsDir() {
			_ = os.Remove(src.FullPath)
			return true, false, nil
		}
		return false, false, fmt.Errorf("localfs: rename staged file: %w", renameErr)
	}

	// Cross-volume fallback: stream copy with full SHA-256 + length re-verification into tmp/ then atomic rename.
	f, err := os.Open(src.FullPath)
	if err != nil {
		return false, true, fmt.Errorf("localfs: open staged file for cross-volume copy: %w", err)
	}
	res, putErr := l.PutStream(ctx, f, PutOptions{
		ExpectedSHA256: src.SHA256,
		ExpectedSize:   src.SizeBytes,
	})
	_ = f.Close()
	if putErr != nil {
		return false, true, putErr
	}
	if runtime.GOOS == "windows" {
		_ = os.Chmod(src.FullPath, 0o600)
	}
	_ = os.Remove(src.FullPath)
	return res.Existed, true, nil
}

// Open opens a stored blob for streaming reads & seeking (HTTP Range compatible).
func (l *LocalFS) Open(ctx context.Context, digest string) (ReadSeekCloser, ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, ObjectInfo{}, err
	}
	p, err := l.BlobPath(digest)
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ObjectInfo{}, ErrNotFound
		}
		return nil, ObjectInfo{}, fmt.Errorf("localfs: open blob: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, ObjectInfo{}, fmt.Errorf("localfs: stat blob: %w", err)
	}
	norm, _ := NormalizeSHA256(digest)
	return f, ObjectInfo{
		SHA256:    norm,
		SizeBytes: fi.Size(),
		ModTime:   fi.ModTime().UTC(),
	}, nil
}

// Stat returns size and modification metadata for a stored blob.
func (l *LocalFS) Stat(ctx context.Context, digest string) (ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return ObjectInfo{}, err
	}
	p, err := l.BlobPath(digest)
	if err != nil {
		return ObjectInfo{}, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ObjectInfo{}, ErrNotFound
		}
		return ObjectInfo{}, fmt.Errorf("localfs: stat blob: %w", err)
	}
	norm, _ := NormalizeSHA256(digest)
	return ObjectInfo{
		SHA256:    norm,
		SizeBytes: fi.Size(),
		ModTime:   fi.ModTime().UTC(),
	}, nil
}

// Delete removes a blob file idempotently (ENOENT is ignored).
func (l *LocalFS) Delete(ctx context.Context, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := l.BlobPath(digest)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Chmod(p, 0o600)
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("localfs: remove blob %s: %w", digest, err)
	}
	return nil
}

func (l *LocalFS) removeStagedCopy(fullPath string) error {
	if runtime.GOOS == "windows" {
		_ = os.Chmod(fullPath, 0o600)
	}
	if err := os.Remove(fullPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// isCrossDeviceError detects EXDEV (Unix) and ERROR_NOT_SAME_DEVICE (Windows errno 17).
func isCrossDeviceError(err error) bool {
	if errors.Is(err, syscall.EXDEV) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		// On Windows ERROR_NOT_SAME_DEVICE is 17 (0x11); on Unix EXDEV is 18.
		if errno == syscall.EXDEV || errno == syscall.Errno(17) {
			return true
		}
	}
	return false
}

func isSafeSingleSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	if strings.ContainsAny(seg, `/\:`+"\x00") {
		return false
	}
	return true
}

// ValidateRelativePath normalizes and strictly validates a POSIX relative path for CAS manifests or staging.
// It rejects empty paths, absolute paths, backslashes, Windows drive letters, NUL bytes, and "."/".." segments.
func ValidateRelativePath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslashes are not permitted in %q", ErrInvalidPath, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: absolute path not permitted: %q", ErrInvalidPath, raw)
	}
	// Reject Windows drive-letter prefixes like "C:foo" or "C:/foo".
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return "", fmt.Errorf("%w: drive-letter path not permitted: %q", ErrInvalidPath, raw)
	}
	if strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: trailing slash not permitted for file path: %q", ErrInvalidPath, raw)
	}

	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: illegal path segment %q in %q", ErrInvalidPath, seg, raw)
		}
	}
	return strings.Join(parts, "/"), nil
}

func rejectSymlinksInSubpath(baseDir, cleanRel string) error {
	// Also check baseDir itself if it exists.
	if fi, err := os.Lstat(baseDir); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink base directory not permitted", ErrInvalidPath)
		}
	}
	cur := baseDir
	for _, part := range strings.Split(cleanRel, "/") {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrNotFound
			}
			return fmt.Errorf("lstat %s: %w", part, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink not permitted at %q", ErrInvalidPath, part)
		}
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
