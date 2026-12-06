package fsguard

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrPathViolation signals a path whitelist, traversal, symlink, or file-type violation.
	ErrPathViolation = errors.New("path violates task sandbox boundary")
	// ErrInvalidPathSyntax signals an empty, malformed, or illegal path argument.
	ErrInvalidPathSyntax = errors.New("invalid path syntax")
	// ErrFileSizeLimit signals that a verified regular file exceeds the requested byte limit.
	ErrFileSizeLimit = errors.New("file size exceeds limit")
)

// PathGuard enforces read-only whitelist and task_work_dir write confinement for a single Work Unit.
type PathGuard struct {
	taskWorkDir   string
	datasetDir    string
	resolvedPaths []string // materialized input files or directories (read-only)
}

// NewPathGuard constructs a PathGuard for a Work Unit's allowed host directories/files.
func NewPathGuard(taskWorkDir, datasetDir string, resolvedInputPaths []string) (*PathGuard, error) {
	tw := strings.TrimSpace(taskWorkDir)
	if tw == "" {
		return nil, fmt.Errorf("%w: task_work_dir is required", ErrInvalidPathSyntax)
	}
	absWork, err := filepath.Abs(tw)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve task_work_dir: %v", ErrInvalidPathSyntax, err)
	}
	absWork = filepath.Clean(absWork)

	var absDataset string
	if ds := strings.TrimSpace(datasetDir); ds != "" {
		if a, err := filepath.Abs(ds); err == nil {
			absDataset = filepath.Clean(a)
		}
	}

	resolved := make([]string, 0, len(resolvedInputPaths))
	for _, p := range resolvedInputPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if a, err := filepath.Abs(p); err == nil {
			resolved = append(resolved, filepath.Clean(a))
		}
	}

	return &PathGuard{
		taskWorkDir:   absWork,
		datasetDir:    absDataset,
		resolvedPaths: resolved,
	}, nil
}

// TaskWorkDir returns the cleaned absolute task_work_dir path.
func (g *PathGuard) TaskWorkDir() string {
	return g.taskWorkDir
}

// ResolveReadFile validates rawPath as a read-only regular file located strictly inside
// {task_work_dir, dataset_dir, resolved_inputs}, hard-rejecting "..", out-of-bounds paths,
// and any symlink component.
func (g *PathGuard) ResolveReadFile(rawPath string) (string, error) {
	if err := CheckRawPathSyntax(rawPath); err != nil {
		return "", err
	}
	candidate := resolveCandidate(g.taskWorkDir, rawPath)

	roots := make([]string, 0, 2+len(g.resolvedPaths))
	roots = append(roots, g.taskWorkDir)
	if g.datasetDir != "" {
		roots = append(roots, g.datasetDir)
	}
	roots = append(roots, g.resolvedPaths...)

	for _, root := range roots {
		rel, inside := relativeIfWithin(root, candidate)
		if !inside {
			continue
		}
		if err := verifyNoSymlinkWalk(root, rel, true); err != nil {
			return "", err
		}
		fi, err := os.Lstat(candidate)
		if err != nil {
			return "", fmt.Errorf("%w: stat %q: %v", ErrPathViolation, rawPath, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: symlink %q is forbidden", ErrPathViolation, rawPath)
		}
		if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("%w: %q is not a regular file", ErrPathViolation, rawPath)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("%w: read path %q is outside task whitelist", ErrPathViolation, rawPath)
}

// ResolveExportSource validates rawPath for ExportArtifact (regular file or directory strictly inside task_work_dir).
func (g *PathGuard) ResolveExportSource(rawPath string, expectDir bool) (string, error) {
	candidate, err := ResolveConfinedPath(g.taskWorkDir, rawPath)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: stat export source %q: %v", ErrPathViolation, rawPath, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: symlink %q is forbidden", ErrPathViolation, rawPath)
	}
	if expectDir {
		if !fi.IsDir() {
			return "", fmt.Errorf("%w: export dir_archive source %q is not a directory", ErrPathViolation, rawPath)
		}
	} else if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: export blob source %q is not a regular file", ErrPathViolation, rawPath)
	}
	return candidate, nil
}

// ResolveWriteFile validates rawPath as a writable file destination strictly inside task_work_dir.
// Returns both the cleaned absolute path and its POSIX relative path under task_work_dir.
func (g *PathGuard) ResolveWriteFile(rawPath string) (absPath string, relSlash string, err error) {
	if err := CheckRawPathSyntax(rawPath); err != nil {
		return "", "", err
	}
	candidate := resolveCandidate(g.taskWorkDir, rawPath)
	rel, inside := relativeIfWithin(g.taskWorkDir, candidate)
	if !inside || rel == "." {
		return "", "", fmt.Errorf("%w: write target %q must be a file inside task_work_dir", ErrPathViolation, rawPath)
	}
	if err := verifyNoSymlinkWalk(g.taskWorkDir, rel, false); err != nil {
		return "", "", err
	}
	if fi, statErr := os.Lstat(candidate); statErr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("%w: write target %q is a symlink", ErrPathViolation, rawPath)
		}
		if fi.IsDir() {
			return "", "", fmt.Errorf("%w: write target %q is a directory", ErrPathViolation, rawPath)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", "", fmt.Errorf("%w: lstat write target %q: %v", ErrPathViolation, rawPath, statErr)
	}
	return candidate, filepath.ToSlash(rel), nil
}

// WriteConfinedFile safely writes data to relSlash inside task_work_dir using os.OpenRoot confinement.
func (g *PathGuard) WriteConfinedFile(relSlash string, data []byte) error {
	cleanRel, err := ValidateRelPath(relSlash, false)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(g.taskWorkDir)
	if err != nil {
		return fmt.Errorf("open confined task_work_dir: %w", err)
	}
	defer root.Close()

	if idx := strings.LastIndex(cleanRel, "/"); idx > 0 {
		if err := MkdirAllConfined(root, cleanRel[:idx], 0o700); err != nil {
			return err
		}
	}
	if fi, err := root.Lstat(cleanRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
			return fmt.Errorf("%w: target %q is not a writable regular file", ErrPathViolation, cleanRel)
		}
	}
	f, err := root.OpenFile(cleanRel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open confined write target %q: %w", cleanRel, err)
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

// ResolveConfinedPath resolves rawPath strictly inside rootDir, hard-rejecting raw ".." traversal
// segments, NUL bytes, escapes outside rootDir, and any symlink component along the walk.
func ResolveConfinedPath(rootDir, rawPath string) (string, error) {
	if strings.TrimSpace(rootDir) == "" {
		return "", fmt.Errorf("%w: root directory is required", ErrInvalidPathSyntax)
	}
	if err := CheckRawPathSyntax(rawPath); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root: %v", ErrInvalidPathSyntax, err)
	}
	absRoot = filepath.Clean(absRoot)
	candidate := resolveCandidate(absRoot, rawPath)

	rel, inside := relativeIfWithin(absRoot, candidate)
	if !inside {
		return "", fmt.Errorf("%w: path %q escapes confined root", ErrPathViolation, rawPath)
	}
	if err := verifyNoSymlinkWalk(absRoot, rel, true); err != nil {
		return "", err
	}
	return candidate, nil
}

// OpenVerifiedRegularFile opens resolvedPath safely after verifying via os.Lstat and f.Stat + os.SameFile
// that the path is a regular file (never a symlink/FIFO/directory) and was not swapped while opening.
// If maxBytes > 0 and the file exceeds maxBytes, returns ErrFileSizeLimit without leaving the file open.
func OpenVerifiedRegularFile(resolvedPath string, maxBytes int64) (*os.File, os.FileInfo, error) {
	fi, err := os.Lstat(resolvedPath)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %q is not a regular file", ErrPathViolation, resolvedPath)
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, nil, fmt.Errorf("%w: file size %d exceeds limit %d", ErrFileSizeLimit, fi.Size(), maxBytes)
	}
	f, err := os.Open(resolvedPath)
	if err != nil {
		return nil, nil, err
	}
	statAfter, err := f.Stat()
	if err != nil || !statAfter.Mode().IsRegular() || !os.SameFile(fi, statAfter) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: file changed while opening", ErrPathViolation)
	}
	if maxBytes > 0 && statAfter.Size() > maxBytes {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%w: file size %d exceeds limit %d", ErrFileSizeLimit, statAfter.Size(), maxBytes)
	}
	return f, statAfter, nil
}

// ReadBoundedRegularFile reads a TOCTOU-verified regular file up to maxBytes (0 = unbounded).
func ReadBoundedRegularFile(resolvedPath string, maxBytes int64) ([]byte, error) {
	f, _, err := OpenVerifiedRegularFile(resolvedPath, maxBytes)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if maxBytes <= 0 {
		return io.ReadAll(f)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeded limit %d bytes", ErrFileSizeLimit, maxBytes)
	}
	return data, nil
}

// MkdirAllConfined creates each directory segment of rel (slash-separated relative path) inside root,
// rejecting any existing symlink or non-directory component.
func MkdirAllConfined(root *os.Root, rel string, perm os.FileMode) error {
	cleanRel, err := ValidateRelPath(rel, true)
	if err != nil {
		return err
	}
	parts := strings.Split(cleanRel, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		fi, err := root.Lstat(cur)
		if err == nil {
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return fmt.Errorf("%w: parent %q is not a real directory", ErrPathViolation, cur)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: lstat %q: %v", ErrPathViolation, cur, err)
		}
		if err := root.Mkdir(cur, perm); err != nil {
			return fmt.Errorf("create confined dir %q: %w", cur, err)
		}
	}
	return nil
}

// ValidateRelPath ensures raw is a clean relative POSIX path without traversal, drive letters,
// backslashes, or NUL bytes. When allowTrailingSlash is true (directories), one trailing "/" is stripped.
func ValidateRelPath(raw string, allowTrailingSlash bool) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty relative path", ErrInvalidPathSyntax)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: NUL byte in path", ErrInvalidPathSyntax)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: backslash forbidden in path %q", ErrInvalidPathSyntax, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("%w: absolute path %q is forbidden", ErrPathViolation, raw)
	}
	if len(raw) >= 2 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' {
		return "", fmt.Errorf("%w: drive-letter path %q is forbidden", ErrPathViolation, raw)
	}
	if allowTrailingSlash {
		raw = strings.TrimSuffix(raw, "/")
		if raw == "" {
			return "", fmt.Errorf("%w: empty directory path", ErrInvalidPathSyntax)
		}
	} else if strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: trailing slash forbidden for file path %q", ErrInvalidPathSyntax, raw)
	}
	parts := strings.Split(raw, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: illegal path segment %q in %q", ErrPathViolation, seg, raw)
		}
	}
	return strings.Join(parts, "/"), nil
}

// CheckRawPathSyntax rejects empty paths, NUL bytes, and any raw ".." traversal segment before Clean could fold it.
func CheckRawPathSyntax(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%w: empty path", ErrInvalidPathSyntax)
	}
	if strings.ContainsRune(raw, '\x00') {
		return fmt.Errorf("%w: NUL byte in path", ErrInvalidPathSyntax)
	}
	normalized := strings.ReplaceAll(raw, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: path traversal (..) is forbidden in %q", ErrPathViolation, raw)
		}
	}
	return nil
}

func resolveCandidate(rootDir, rawPath string) string {
	if filepath.IsAbs(rawPath) {
		return filepath.Clean(rawPath)
	}
	return filepath.Clean(filepath.Join(rootDir, rawPath))
}

func relativeIfWithin(root, candidate string) (string, bool) {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func verifyNoSymlinkWalk(root, rel string, mustExist bool) error {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("%w: lstat root %q: %v", ErrPathViolation, root, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: root %q is a symlink", ErrPathViolation, root)
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return fmt.Errorf("%w: path traversal segment '..'", ErrPathViolation)
		}
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			if !mustExist && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("%w: lstat %q: %v", ErrPathViolation, seg, err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink component %q is forbidden", ErrPathViolation, seg)
		}
	}
	return nil
}
