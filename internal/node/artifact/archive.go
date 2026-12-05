package artifact

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	// DefaultMaxArchiveFiles caps the maximum number of regular files extracted from a dir_archive.
	DefaultMaxArchiveFiles = 10_000
	// DefaultMaxArchiveExtractedBytes caps the maximum total uncompressed file bytes extracted from a dir_archive (2 GiB).
	DefaultMaxArchiveExtractedBytes int64 = 2 * 1024 * 1024 * 1024
)

// Sentinel errors returned by Judge Node artifact packing, unpacking, export, and materialization.
var (
	ErrInvalidPath         = errors.New("invalid artifact path")
	ErrUnsupportedFileType = errors.New("unsupported file type in artifact")
	ErrInvalidArchive      = errors.New("invalid or unsafe dir_archive")
	ErrQuotaExceeded       = errors.New("artifact quota exceeded")
	ErrDigestMismatch      = errors.New("artifact sha256 digest mismatch")
	ErrSizeMismatch        = errors.New("artifact byte size mismatch")
	ErrUnknownTask         = errors.New("unknown or inactive task_token")
	ErrTransferFailed      = errors.New("artifact transfer failed")
)

// PackResult describes a deterministically packed tar.zst directory archive.
type PackResult struct {
	SHA256    string
	SizeBytes int64
	FileCount int
}

// UnpackLimits enforces archive-bomb bounds during dir_archive extraction.
type UnpackLimits struct {
	MaxFiles      int
	MaxTotalBytes int64
}

// DefaultUnpackLimits returns the standard safe extraction bounds.
func DefaultUnpackLimits() UnpackLimits {
	return UnpackLimits{
		MaxFiles:      DefaultMaxArchiveFiles,
		MaxTotalBytes: DefaultMaxArchiveExtractedBytes,
	}
}

// UnpackResult summarizes a safely extracted dir_archive.
type UnpackResult struct {
	FileCount  int
	TotalBytes int64
}

type packEntry struct {
	relPath  string
	fullPath string
	isDir    bool
	mode     int64
	size     int64
}

// PackDirArchive packs sourceDir into a deterministic tar.zst stream written to dst.
// Entries are sorted lexicographically by canonical POSIX relative path with volatile metadata
// (timestamps, uid/gid, owner names) zeroed out. Symlinks, devices, FIFOs, sockets, and any
// non-regular/non-directory entries are hard-rejected.
func PackDirArchive(ctx context.Context, sourceDir string, dst io.Writer, maxBytes int64) (PackResult, error) {
	if err := ctx.Err(); err != nil {
		return PackResult{}, err
	}
	if strings.TrimSpace(sourceDir) == "" {
		return PackResult{}, fmt.Errorf("%w: empty source directory", ErrInvalidPath)
	}
	rootInfo, err := os.Lstat(sourceDir)
	if err != nil {
		return PackResult{}, fmt.Errorf("lstat source dir: %w", err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return PackResult{}, fmt.Errorf("%w: source path must be a real directory", ErrUnsupportedFileType)
	}

	var entries []packEntry
	if err := collectPackEntries(ctx, sourceDir, "", &entries); err != nil {
		return PackResult{}, err
	}
	slices.SortFunc(entries, func(a, b packEntry) int {
		return strings.Compare(a.relPath, b.relPath)
	})

	hasher := sha256.New()
	cw := &quotaHashWriter{
		dst:      dst,
		hasher:   hasher,
		maxBytes: maxBytes,
	}
	zw, err := zstd.NewWriter(cw,
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderLevel(zstd.SpeedDefault),
		zstd.WithZeroFrames(true),
	)
	if err != nil {
		return PackResult{}, fmt.Errorf("create zstd writer: %w", err)
	}
	tw := tar.NewWriter(zw)

	zeroTime := time.Unix(0, 0).UTC()
	var fileCount int
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			_ = tw.Close()
			_ = zw.Close()
			return PackResult{}, err
		}
		if entry.isDir {
			hdr := &tar.Header{
				Typeflag: tar.TypeDir,
				Name:     entry.relPath,
				Mode:     0o755,
				ModTime:  zeroTime,
				Format:   tar.FormatPAX,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				_ = zw.Close()
				return PackResult{}, err
			}
			continue
		}

		// Re-lstat and open regular file carefully to avoid symlink swaps.
		fi, err := os.Lstat(entry.fullPath)
		if err != nil {
			_ = zw.Close()
			return PackResult{}, err
		}
		if !fi.Mode().IsRegular() {
			_ = zw.Close()
			return PackResult{}, fmt.Errorf("%w: %s is not a regular file", ErrUnsupportedFileType, entry.relPath)
		}
		f, err := os.Open(entry.fullPath)
		if err != nil {
			_ = zw.Close()
			return PackResult{}, err
		}
		statAfter, err := f.Stat()
		if err != nil || !statAfter.Mode().IsRegular() || !os.SameFile(fi, statAfter) {
			_ = f.Close()
			_ = zw.Close()
			return PackResult{}, fmt.Errorf("%w: %s changed during pack", ErrUnsupportedFileType, entry.relPath)
		}

		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     entry.relPath,
			Size:     statAfter.Size(),
			Mode:     canonicalFileMode(statAfter.Mode()),
			ModTime:  zeroTime,
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			_ = f.Close()
			_ = zw.Close()
			return PackResult{}, err
		}
		if statAfter.Size() > 0 {
			n, copyErr := io.Copy(tw, io.LimitReader(f, statAfter.Size()))
			_ = f.Close()
			if copyErr != nil {
				_ = zw.Close()
				return PackResult{}, copyErr
			}
			if n != statAfter.Size() {
				_ = zw.Close()
				return PackResult{}, fmt.Errorf("%w: %s truncated during pack", ErrSizeMismatch, entry.relPath)
			}
		} else {
			_ = f.Close()
		}
		fileCount++
	}

	if err := tw.Close(); err != nil {
		_ = zw.Close()
		return PackResult{}, err
	}
	if err := zw.Close(); err != nil {
		return PackResult{}, err
	}
	return PackResult{
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
		SizeBytes: cw.written,
		FileCount: fileCount,
	}, nil
}

func collectPackEntries(ctx context.Context, rootDir, relDir string, out *[]packEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	absDir := rootDir
	if relDir != "" {
		absDir = filepath.Join(rootDir, filepath.FromSlash(relDir))
	}
	dirEntries, err := os.ReadDir(absDir)
	if err != nil {
		return fmt.Errorf("read dir %q: %w", relDir, err)
	}
	for _, de := range dirEntries {
		name := de.Name()
		full := filepath.Join(absDir, name)
		fi, err := os.Lstat(full)
		if err != nil {
			return fmt.Errorf("lstat %q: %w", name, err)
		}
		rel := name
		if relDir != "" {
			rel = relDir + "/" + name
		}
		cleanRel, err := validateArchiveRelativePath(rel, false)
		if err != nil {
			return err
		}
		mode := fi.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			return fmt.Errorf("%w: symlink %q is forbidden", ErrUnsupportedFileType, cleanRel)
		case mode.IsDir():
			*out = append(*out, packEntry{
				relPath:  cleanRel,
				fullPath: full,
				isDir:    true,
				mode:     0o755,
			})
			if err := collectPackEntries(ctx, rootDir, cleanRel, out); err != nil {
				return err
			}
		case mode.IsRegular():
			*out = append(*out, packEntry{
				relPath:  cleanRel,
				fullPath: full,
				isDir:    false,
				mode:     canonicalFileMode(mode),
				size:     fi.Size(),
			})
		default:
			return fmt.Errorf("%w: special file %q (mode %s) is forbidden", ErrUnsupportedFileType, cleanRel, mode.String())
		}
	}
	return nil
}

// UnpackDirArchive safely extracts a tar.zst dir_archive stream into destDir.
// It confines all filesystem operations via os.OpenRoot, rejects path traversal, absolute paths,
// backslashes, symlinks, hardlinks, device/FIFO special files, and enforces MaxFiles and MaxTotalBytes.
func UnpackDirArchive(ctx context.Context, r io.Reader, destDir string, limits UnpackLimits) (UnpackResult, error) {
	if err := ctx.Err(); err != nil {
		return UnpackResult{}, err
	}
	if limits.MaxFiles <= 0 {
		limits.MaxFiles = DefaultMaxArchiveFiles
	}
	if limits.MaxTotalBytes <= 0 {
		limits.MaxTotalBytes = DefaultMaxArchiveExtractedBytes
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return UnpackResult{}, fmt.Errorf("create dest dir: %w", err)
	}
	root, err := os.OpenRoot(destDir)
	if err != nil {
		return UnpackResult{}, fmt.Errorf("open confined dest root: %w", err)
	}
	defer root.Close()

	zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return UnpackResult{}, fmt.Errorf("%w: open zstd stream: %v", ErrInvalidArchive, err)
	}
	defer zr.Close()

	tr := tar.NewReader(zr)
	var (
		fileCount  int
		dirCount   int
		totalBytes int64
		maxDirs    = max(limits.MaxFiles*2, limits.MaxFiles+1024)
		buf        = make([]byte, 32*1024)
	)
	for {
		if err := ctx.Err(); err != nil {
			return UnpackResult{}, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return UnpackResult{}, fmt.Errorf("%w: read tar header: %v", ErrInvalidArchive, err)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			cleanRel, err := validateArchiveRelativePath(hdr.Name, true)
			if err != nil {
				return UnpackResult{}, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
			}
			dirCount++
			if dirCount > maxDirs {
				return UnpackResult{}, fmt.Errorf("%w: directory entry count exceeded limit %d", ErrQuotaExceeded, maxDirs)
			}
			if err := mkdirAllConfined(root, cleanRel); err != nil {
				return UnpackResult{}, err
			}

		case tar.TypeReg:
			cleanRel, err := validateArchiveRelativePath(hdr.Name, false)
			if err != nil {
				return UnpackResult{}, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
			}
			if hdr.Size < 0 {
				return UnpackResult{}, fmt.Errorf("%w: negative file size for %q", ErrInvalidArchive, cleanRel)
			}
			fileCount++
			if fileCount > limits.MaxFiles {
				return UnpackResult{}, fmt.Errorf("%w: extracted file count exceeded limit %d", ErrQuotaExceeded, limits.MaxFiles)
			}
			if totalBytes+hdr.Size > limits.MaxTotalBytes {
				return UnpackResult{}, fmt.Errorf("%w: extracted bytes would exceed limit %d", ErrQuotaExceeded, limits.MaxTotalBytes)
			}
			if parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(cleanRel))); parent != "." && parent != "" {
				if err := mkdirAllConfined(root, parent); err != nil {
					return UnpackResult{}, err
				}
			}
			perm := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				perm = 0o755
			}
			f, err := root.OpenFile(cleanRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
			if err != nil {
				return UnpackResult{}, fmt.Errorf("%w: create extracted file %q: %v", ErrInvalidArchive, cleanRel, err)
			}
			remaining := limits.MaxTotalBytes - totalBytes
			n, copyErr := copyWithLimit(ctx, f, tr, remaining, buf)
			closeErr := f.Close()
			if copyErr != nil {
				return UnpackResult{}, copyErr
			}
			if closeErr != nil {
				return UnpackResult{}, closeErr
			}
			totalBytes += n

		case tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return UnpackResult{}, fmt.Errorf("%w: forbidden tar entry type %q for %q", ErrInvalidArchive, string(hdr.Typeflag), hdr.Name)

		default:
			return UnpackResult{}, fmt.Errorf("%w: unsupported tar entry type %d for %q", ErrInvalidArchive, hdr.Typeflag, hdr.Name)
		}
	}
	return UnpackResult{
		FileCount:  fileCount,
		TotalBytes: totalBytes,
	}, nil
}

func mkdirAllConfined(root *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		fi, err := root.Lstat(cur)
		if err == nil {
			if !fi.IsDir() {
				return fmt.Errorf("%w: path conflict at %q", ErrInvalidArchive, cur)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: lstat %q: %v", ErrInvalidArchive, cur, err)
		}
		if err := root.Mkdir(cur, 0o755); err != nil {
			return fmt.Errorf("%w: mkdir %q: %v", ErrInvalidArchive, cur, err)
		}
	}
	return nil
}

func copyWithLimit(ctx context.Context, dst io.Writer, src io.Reader, limit int64, buf []byte) (int64, error) {
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, rErr := src.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > limit {
				return written, fmt.Errorf("%w: extracted content exceeded max total bytes", ErrQuotaExceeded)
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return written, wErr
			}
		}
		if errors.Is(rErr, io.EOF) {
			return written, nil
		}
		if rErr != nil {
			return written, fmt.Errorf("%w: read archive entry: %v", ErrInvalidArchive, rErr)
		}
	}
}

func validateArchiveRelativePath(raw string, allowTrailingSlash bool) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty path", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: NUL byte in path", ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslash not permitted in %q", ErrInvalidPath, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: absolute path not permitted: %q", ErrInvalidPath, raw)
	}
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return "", fmt.Errorf("%w: drive-letter path not permitted: %q", ErrInvalidPath, raw)
	}
	if allowTrailingSlash {
		raw = strings.TrimSuffix(raw, "/")
		if raw == "" {
			return "", fmt.Errorf("%w: empty directory path", ErrInvalidPath)
		}
	} else if strings.HasSuffix(raw, "/") {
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

func canonicalFileMode(mode os.FileMode) int64 {
	if mode&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

type quotaHashWriter struct {
	dst      io.Writer
	hasher   io.Writer
	maxBytes int64
	written  int64
}

func (w *quotaHashWriter) Write(p []byte) (int, error) {
	if w.maxBytes > 0 && w.written+int64(len(p)) > w.maxBytes {
		return 0, fmt.Errorf("%w: archive exceeded max size %d bytes", ErrQuotaExceeded, w.maxBytes)
	}
	n, err := w.dst.Write(p)
	if n > 0 {
		w.written += int64(n)
		_, _ = w.hasher.Write(p[:n])
	}
	return n, err
}

// MakeTreeReadOnly marks files and directories under root as read-only for downstream ExecuteUnit inputs.
func MakeTreeReadOnly(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		perm := os.FileMode(0o444)
		if runtime.GOOS != "windows" && fi.Mode()&0o111 != 0 {
			perm = 0o555
		}
		return os.Chmod(p, perm)
	})
	if err != nil {
		return err
	}
	// Chmod directories bottom-up so child files remain accessible during traversal.
	for i := len(dirs) - 1; i >= 0; i-- {
		if runtime.GOOS != "windows" {
			if err := os.Chmod(dirs[i], 0o555); err != nil {
				return err
			}
		}
	}
	return nil
}

// RemoveTree restores write permissions before removing a directory tree (safe for read-only materialized inputs).
func RemoveTree(root string) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
	return os.RemoveAll(root)
}
