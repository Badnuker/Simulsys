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

	if (opts.ExpectedSize > 0 || opts.RequireExactZeroSize) && total != opts.ExpectedSize {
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

// prepareStagedBlob returns only Panel-owned bytes ready for CAS promotion.
// On the same volume, it atomically claims the staged file into Panel-owned tmp/
// before hashing and verification (zero-copy default). If the claimed file has
// extra hardlinks (nlink > 1) or the rename crosses devices (EXDEV), it falls
// back to streaming-copying into a fresh Panel-owned temp file while verifying.
func (l *LocalFS) prepareStagedBlob(ctx context.Context, nodeID, relPath string, opts PutOptions) (*StagedTemp, bool, func(bool), error) {
	if _, err := l.NodeStagingDir(nodeID); err != nil {
		return nil, false, nil, err
	}
	rel, err := ValidateRelativePath(relPath)
	if err != nil {
		return nil, false, nil, err
	}
	parent, name, err := l.openStagingParent(nodeID, rel)
	if err != nil {
		return nil, false, nil, err
	}
	info, err := regularStagedFile(parent, name)
	if err != nil {
		parent.Close()
		return nil, false, nil, err
	}

	dir, err := os.MkdirTemp(l.tmpDir, "claim-*")
	if err != nil {
		parent.Close()
		return nil, false, nil, err
	}
	origPath := filepath.Join(parent.Name(), name)
	claimed := filepath.Join(dir, "blob")
	err = l.renameFn(origPath, claimed)
	if err == nil {
		temp, copied, err := l.verifyClaimedFile(ctx, dir, claimed, opts)
		if err != nil {
			parent.Close()
			_ = os.RemoveAll(dir)
			return nil, false, nil, err
		}
		return temp, copied, func(committed bool) {
			defer parent.Close()
			if !committed {
				if rootInfo, err1 := parent.Stat("."); err1 == nil {
					if pathInfo, err2 := os.Stat(parent.Name()); err2 == nil && os.SameFile(rootInfo, pathInfo) {
						if _, statErr := parent.Lstat(name); errors.Is(statErr, os.ErrNotExist) {
							_ = os.Rename(claimed, origPath)
						}
					}
				}
			}
			_ = os.RemoveAll(dir)
		}, nil
	}
	_ = os.RemoveAll(dir)
	if !isCrossDeviceError(err) {
		parent.Close()
		return nil, false, nil, fmt.Errorf("claim staged file: %w", err)
	}

	f, err := openStagedFile(parent, name, info)
	if err != nil {
		parent.Close()
		return nil, false, nil, err
	}
	temp, err := l.StageStream(ctx, f, opts)
	_ = f.Close()
	if err != nil {
		parent.Close()
		return nil, false, nil, err
	}
	return temp, true, func(committed bool) {
		defer parent.Close()
		if committed {
			if current, err := parent.Lstat(name); err == nil && os.SameFile(info, current) {
				_ = parent.Remove(name)
			}
		}
	}, nil
}

func (l *LocalFS) openStagingParent(nodeID, rel string) (*os.Root, string, error) {
	root, err := os.OpenRoot(l.stagingDir)
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(nodeID+"/"+rel, "/")
	for _, dir := range parts[:len(parts)-1] {
		before, err := root.Lstat(dir)
		if err != nil || !before.IsDir() {
			root.Close()
			return nil, "", stagingPathError(err)
		}
		next, err := root.OpenRoot(dir)
		root.Close()
		if err != nil {
			return nil, "", stagingPathError(err)
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(before, opened) {
			next.Close()
			return nil, "", stagingPathError(err)
		}
		root = next
	}
	return root, parts[len(parts)-1], nil
}

func regularStagedFile(root *os.Root, name string) (os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, stagingPathError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: staged path must be a regular file", ErrUnsupportedMode)
	}
	return info, nil
}

func openStagedFile(root *os.Root, name string, expected os.FileInfo) (*os.File, error) {
	f, err := root.OpenFile(name, stagedReadFlags, 0)
	if err != nil {
		return nil, stagingPathError(err)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(expected, info) {
		f.Close()
		return nil, stagingPathError(err)
	}
	return f, nil
}

func stagingPathError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return fmt.Errorf("%w: not a confined staging path: %v", ErrInvalidPath, err)
}

func (l *LocalFS) verifyClaimedFile(ctx context.Context, dir, claimed string, opts PutOptions) (*StagedTemp, bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	name := filepath.Base(claimed)
	info, err := regularStagedFile(root, name)
	if err != nil {
		return nil, false, err
	}
	f, err := openStagedFile(root, name, info)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	statInfo, err := f.Stat()
	if err != nil {
		return nil, false, stagingPathError(err)
	}
	singleLink, err := hasSingleStagingLink(f, statInfo)
	if err != nil {
		return nil, false, stagingPathError(err)
	}
	if !singleLink {
		// Shared hardlink (nlink > 1): copy into a fresh Panel-owned temp file and re-verify
		// rather than trusting an inode still linked elsewhere.
		temp, err := l.StageStream(ctx, f, opts)
		if err != nil {
			return nil, false, err
		}
		return temp, true, nil
	}
	h := sha256.New()
	var size int64
	var buf [32 * 1024]byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		n, err := f.Read(buf[:])
		size += int64(n)
		if opts.MaxSize > 0 && size > opts.MaxSize {
			return nil, false, ErrQuotaExceeded
		}
		_, _ = h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if (opts.ExpectedSize > 0 || opts.RequireExactZeroSize) && size != opts.ExpectedSize {
		return nil, false, ErrSizeMismatch
	}
	if strings.TrimSpace(opts.ExpectedSHA256) != "" {
		want, err := NormalizeSHA256(opts.ExpectedSHA256)
		if err != nil {
			return nil, false, err
		}
		if digest != want {
			return nil, false, ErrDigestMismatch
		}
	}
	return &StagedTemp{SHA256: digest, SizeBytes: size, Path: claimed}, false, nil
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

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
