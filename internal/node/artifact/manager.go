package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/fsguard"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

const (
	// DefaultMaxReportAttachmentBytes is the per-artifact cap for report_attachment (64 MiB).
	DefaultMaxReportAttachmentBytes int64 = 64 * 1024 * 1024
	// DefaultMaxIntermediateBytes is the per-artifact cap for cross-stage intermediate artifacts (512 MiB).
	DefaultMaxIntermediateBytes int64 = 512 * 1024 * 1024
	// DefaultMaxEvaluationIntermediateTotalBytes is the cumulative intermediate cap per Evaluation (1 GiB).
	DefaultMaxEvaluationIntermediateTotalBytes int64 = 1024 * 1024 * 1024
)

var sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Quotas configures Judge Node-side artifact export and download caps.
type Quotas struct {
	MaxReportAttachmentBytes            int64
	MaxIntermediateBytes                int64
	MaxEvaluationIntermediateTotalBytes int64
}

// DefaultQuotas returns the standard artifact storage quotas.
func DefaultQuotas() Quotas {
	return Quotas{
		MaxReportAttachmentBytes:            DefaultMaxReportAttachmentBytes,
		MaxIntermediateBytes:                DefaultMaxIntermediateBytes,
		MaxEvaluationIntermediateTotalBytes: DefaultMaxEvaluationIntermediateTotalBytes,
	}
}

// Config configures a Judge Node artifact Manager.
type Config struct {
	StagingDir   string
	BlobsDir     string
	Quotas       Quotas
	UnpackLimits UnpackLimits
	HTTPClient   *http.Client
	Clock        clock.Clock
	OnCacheHit   func()
	OnCacheMiss  func()
}

// TaskSession binds an active Work Unit's opaque task_token to its scoped data-plane credentials
// and isolated task_work_dir.
type TaskSession struct {
	TaskToken       string
	NodeID          string
	EvaluationID    string
	TaskWorkDir     string
	DataBaseURL     string
	DataAccessToken string
}

// ExportSpec describes a single artifact export request resolved by the caller (typically
// Host Sandbox Broker). Exactly one of SourcePath or HasContent must be provided. When
// HasContent is true, Content is exported directly from memory as ARTIFACT_KIND_BLOB without
// writing a temporary file inside task_work_dir.
type ExportSpec struct {
	Name           string
	SourcePath     string
	SourceVerified bool
	Content        []byte
	HasContent     bool
	Kind           simulsysv1.ArtifactKind
	Purpose        simulsysv1.ArtifactPurpose
	Visibility     simulsysv1.Visibility
	MediaType      string
	Label          string
}

// MaterializeResult summarizes materialized input_artifacts for a downstream ExecuteUnit.
type MaterializeResult struct {
	Paths         map[string]string
	LocalHits     int
	HTTPDownloads int
}

type evalQuotaState struct {
	totalBytes int64
	digests    map[string]int64
}

// Manager coordinates Judge Node-side artifact export (shared staging zero-copy or authenticated
// HTTP HEAD+PUT) and downstream input_artifacts materialization (local :ro zero-copy or HTTP GET
// with SHA-256 verification and safe tar.zst extraction). Task session ownership belongs solely to
// Host Sandbox Broker; Manager accepts TaskSession explicitly on each Export or MaterializeInputs call.
type Manager struct {
	stagingDir   string
	blobsDir     string
	quotas       Quotas
	unpackLimits UnpackLimits
	httpClient   *http.Client
	clk          clock.Clock
	datasets     datasetCache

	mu          sync.Mutex
	evalQuotas  map[string]*evalQuotaState
	evalOrder   []string
	onCacheHit  func()
	onCacheMiss func()
}

// NewManager constructs a Judge Node artifact Manager.
func NewManager(cfg Config) *Manager {
	q := cfg.Quotas
	if q.MaxReportAttachmentBytes <= 0 {
		q.MaxReportAttachmentBytes = DefaultMaxReportAttachmentBytes
	}
	if q.MaxIntermediateBytes <= 0 {
		q.MaxIntermediateBytes = DefaultMaxIntermediateBytes
	}
	if q.MaxEvaluationIntermediateTotalBytes <= 0 {
		q.MaxEvaluationIntermediateTotalBytes = DefaultMaxEvaluationIntermediateTotalBytes
	}
	limits := cfg.UnpackLimits
	if limits.MaxFiles <= 0 {
		limits.MaxFiles = DefaultMaxArchiveFiles
	}
	if limits.MaxTotalBytes <= 0 {
		limits.MaxTotalBytes = DefaultMaxArchiveExtractedBytes
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	return &Manager{
		stagingDir:   strings.TrimSpace(cfg.StagingDir),
		blobsDir:     strings.TrimSpace(cfg.BlobsDir),
		quotas:       q,
		unpackLimits: limits,
		httpClient:   client,
		clk:          clk,
		evalQuotas:   make(map[string]*evalQuotaState),
		onCacheHit:   cfg.OnCacheHit,
		onCacheMiss:  cfg.OnCacheMiss,
	}
}

// SetCacheMetricsCallbacks wires local cache hit and HTTP cache miss metric callbacks.
func (m *Manager) SetCacheMetricsCallbacks(onHit, onMiss func()) {
	m.mu.Lock()
	m.onCacheHit = onHit
	m.onCacheMiss = onMiss
	m.mu.Unlock()
}

func (m *Manager) recordCacheHit() {
	m.mu.Lock()
	fn := m.onCacheHit
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (m *Manager) recordCacheMiss() {
	m.mu.Lock()
	fn := m.onCacheMiss
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Export exports a single file (BLOB), directory (deterministic tar.zst DIR_ARCHIVE), or
// in-memory byte slice (BLOB via HasContent) for the given TaskSession to Panel's data plane,
// enforcing per-purpose and per-evaluation quotas.
func (m *Manager) Export(ctx context.Context, session TaskSession, spec ExportSpec) (*simulsysv1.ArtifactRef, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: artifact name is required", ErrInvalidPath)
	}
	kind := spec.Kind
	if kind != simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB && kind != simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
		return nil, fmt.Errorf("%w: unsupported artifact kind %v", ErrInvalidPath, kind)
	}
	purpose := spec.Purpose
	if purpose != simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE && purpose != simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT {
		return nil, fmt.Errorf("%w: unsupported artifact purpose %v", ErrInvalidPath, purpose)
	}

	hasSource := strings.TrimSpace(spec.SourcePath) != ""
	if hasSource == spec.HasContent {
		return nil, fmt.Errorf("%w: exactly one of source_path or in-memory content must be provided", ErrInvalidPath)
	}

	var sourcePath string
	if spec.HasContent {
		if kind != simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB {
			return nil, fmt.Errorf("%w: in-memory export only supports ARTIFACT_KIND_BLOB", ErrInvalidPath)
		}
	} else if spec.SourceVerified {
		sourcePath = spec.SourcePath
	} else {
		resolved, err := fsguard.ResolveConfinedPath(session.TaskWorkDir, spec.SourcePath)
		if err != nil {
			if errors.Is(err, fsguard.ErrInvalidPathSyntax) || errors.Is(err, fsguard.ErrPathViolation) {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
			}
			return nil, err
		}
		sourcePath = resolved
	}

	maxBytes := m.quotas.MaxReportAttachmentBytes
	if purpose == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
		maxBytes = m.quotas.MaxIntermediateBytes
	}

	mediaType := strings.TrimSpace(spec.MediaType)
	if mediaType == "" {
		if kind == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
			mediaType = "application/zstd"
		} else {
			mediaType = "application/octet-stream"
		}
	}

	vis := spec.Visibility
	if vis == simulsysv1.Visibility_VISIBILITY_UNSPECIFIED {
		vis = simulsysv1.Visibility_VISIBILITY_HIDDEN
	}

	if session.DataBaseURL == "" || session.DataAccessToken == "" || session.NodeID == "" {
		return nil, fmt.Errorf("%w: missing data plane endpoint, node_id, or token", ErrTransferFailed)
	}

	var (
		digest    string
		sizeBytes int64
		err       error
	)
	if spec.HasContent {
		sizeBytes = int64(len(spec.Content))
		if maxBytes > 0 && sizeBytes > maxBytes {
			return nil, fmt.Errorf("%w: artifact size %d exceeds limit %d", ErrQuotaExceeded, sizeBytes, maxBytes)
		}
		sum := sha256.Sum256(spec.Content)
		digest = hex.EncodeToString(sum[:])
		if purpose == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
			if err := m.checkIntermediateQuota(session.EvaluationID, digest, sizeBytes); err != nil {
				return nil, err
			}
		}
	}

	if m.stagingDir != "" {
		digest, sizeBytes, err = m.exportViaStaging(ctx, session, spec, sourcePath, mediaType, maxBytes, digest, sizeBytes)
	} else {
		digest, sizeBytes, err = m.exportViaHTTP(ctx, session, spec, sourcePath, mediaType, maxBytes, digest, sizeBytes)
	}
	if err != nil {
		return nil, err
	}

	if purpose == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
		m.recordIntermediateExport(session.EvaluationID, digest, sizeBytes)
	}

	return &simulsysv1.ArtifactRef{
		ArtifactId: uuidv7.NewAt(m.clk.Now().UTC()).String(),
		Name:       name,
		Sha256:     digest,
		SizeBytes:  sizeBytes,
		Kind:       kind,
		Purpose:    purpose,
		Visibility: vis,
		MediaType:  mediaType,
		Label:      spec.Label,
	}, nil
}

func (m *Manager) exportViaStaging(
	ctx context.Context,
	session TaskSession,
	spec ExportSpec,
	sourcePath string,
	mediaType string,
	maxBytes int64,
	digest string,
	sizeBytes int64,
) (string, int64, error) {
	nodeStageDir := resolveNodeStagingDir(m.stagingDir, session.NodeID)
	if err := os.MkdirAll(nodeStageDir, 0o755); err != nil {
		return "", 0, fmt.Errorf("create node staging dir: %w", err)
	}

	ext := ".blob"
	if spec.Kind == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
		ext = ".tar.zst"
	}
	relName := "art-" + uuidv7.NewAt(m.clk.Now().UTC()).String() + ext
	stagedFullPath := filepath.Join(nodeStageDir, relName)

	stagedFile, err := os.OpenFile(stagedFullPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", 0, fmt.Errorf("create staged artifact file: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(stagedFullPath)
		}
	}()

	if spec.HasContent {
		_, err = stagedFile.Write(spec.Content)
	} else {
		switch spec.Kind {
		case simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB:
			digest, sizeBytes, err = copyRegularFileWithHash(ctx, sourcePath, stagedFile, maxBytes)
		case simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE:
			var packRes PackResult
			packRes, err = PackDirArchive(ctx, sourcePath, stagedFile, maxBytes)
			digest, sizeBytes = packRes.SHA256, packRes.SizeBytes
		}
	}
	syncErr := stagedFile.Sync()
	closeErr := stagedFile.Close()
	if err != nil {
		return "", 0, err
	}
	if syncErr != nil {
		return "", 0, syncErr
	}
	if closeErr != nil {
		return "", 0, closeErr
	}

	if !spec.HasContent && spec.Purpose == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
		if err := m.checkIntermediateQuota(session.EvaluationID, digest, sizeBytes); err != nil {
			return "", 0, err
		}
	}

	if err := m.commitStagedHTTP(ctx, session, relName, digest, sizeBytes, mediaType); err != nil {
		return "", 0, err
	}
	committed = true
	return digest, sizeBytes, nil
}

func (m *Manager) exportViaHTTP(
	ctx context.Context,
	session TaskSession,
	spec ExportSpec,
	sourcePath string,
	mediaType string,
	maxBytes int64,
	digest string,
	sizeBytes int64,
) (string, int64, error) {
	var (
		openBody func() (io.ReadCloser, error)
		err      error
	)

	if spec.HasContent {
		content := spec.Content
		openBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(content)), nil
		}
	} else {
		var uploadPath string
		switch spec.Kind {
		case simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB:
			digest, sizeBytes, err = hashRegularFile(ctx, sourcePath, maxBytes)
			if err != nil {
				return "", 0, err
			}
			uploadPath = sourcePath
		case simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE:
			tmpDir := filepath.Join(session.TaskWorkDir, ".export-tmp")
			if err := os.MkdirAll(tmpDir, 0o700); err != nil {
				return "", 0, fmt.Errorf("create export tmp dir: %w", err)
			}
			tmpFile, err := os.CreateTemp(tmpDir, "archive-*.tar.zst")
			if err != nil {
				return "", 0, fmt.Errorf("create temp archive file: %w", err)
			}
			tmpPath := tmpFile.Name()
			defer func() { _ = os.Remove(tmpPath) }()

			packRes, packErr := PackDirArchive(ctx, sourcePath, tmpFile, maxBytes)
			closeErr := tmpFile.Close()
			if packErr != nil {
				return "", 0, packErr
			}
			if closeErr != nil {
				return "", 0, closeErr
			}
			digest, sizeBytes = packRes.SHA256, packRes.SizeBytes
			uploadPath = tmpPath
		}
		expectedLen := sizeBytes
		openBody = func() (io.ReadCloser, error) {
			f, err := os.Open(uploadPath)
			if err != nil {
				return nil, fmt.Errorf("open file for PUT: %w", err)
			}
			return limitedReadCloser{Reader: io.LimitReader(f, expectedLen), Closer: f}, nil
		}
	}

	if !spec.HasContent && spec.Purpose == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
		if err := m.checkIntermediateQuota(session.EvaluationID, digest, sizeBytes); err != nil {
			return "", 0, err
		}
	}

	// 1. Authenticated HEAD dedup probe.
	hit, err := m.headBlobHTTP(ctx, session, digest, sizeBytes)
	if err != nil {
		return "", 0, err
	}
	if hit {
		return digest, sizeBytes, nil
	}

	// 2. Authenticated PUT streaming upload with SHA-256 and exact length verification.
	if err := m.putBlobHTTP(ctx, session, openBody, digest, sizeBytes, mediaType); err != nil {
		return "", 0, err
	}
	return digest, sizeBytes, nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

const maxConflictRetries = 3

var errConflictRetry = errors.New("conflict retry")

func (m *Manager) retryOnConflict(ctx context.Context, op string, fn func() error) error {
	for attempt := 0; attempt < maxConflictRetries; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		if !errors.Is(err, errConflictRetry) {
			return err
		}
		if attempt < maxConflictRetries-1 {
			if sleepErr := m.sleepWithContext(ctx, time.Duration(attempt+1)*150*time.Millisecond); sleepErr != nil {
				return sleepErr
			}
			continue
		}
		return fmt.Errorf("%w: %s exhausted retries on 409 conflict", ErrTransferFailed, op)
	}
	return fmt.Errorf("%w: %s exhausted retries on 409 conflict", ErrTransferFailed, op)
}

func verifyBlobResponseJSON(op string, respBody []byte, expectedDigest string, expectedSize int64) error {
	var out struct {
		SHA256    string `json:"sha256"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return fmt.Errorf("%w: decode %s response: %v", ErrTransferFailed, op, err)
	}
	if out.SHA256 != expectedDigest {
		return fmt.Errorf("%w: %s returned sha256 %s, want %s", ErrDigestMismatch, op, out.SHA256, expectedDigest)
	}
	if out.SizeBytes != expectedSize {
		return fmt.Errorf("%w: %s returned size %d, want %d", ErrSizeMismatch, op, out.SizeBytes, expectedSize)
	}
	return nil
}

func (m *Manager) commitStagedHTTP(ctx context.Context, session TaskSession, relPath, digest string, sizeBytes int64, mediaType string) error {
	endpoint := strings.TrimRight(session.DataBaseURL, "/") + "/data/v1/nodes/" + session.NodeID + "/staging/commit"
	bodyBytes, err := json.Marshal(map[string]any{
		"staged_path":     filepath.ToSlash(relPath),
		"expected_sha256": digest,
		"expected_size":   sizeBytes,
		"media_type":      mediaType,
	})
	if err != nil {
		return err
	}

	return m.retryOnConflict(ctx, "staging commit", func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+session.DataAccessToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := m.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("%w: staging commit request: %v", ErrTransferFailed, err)
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("%w: read staging commit response: %v", ErrTransferFailed, readErr)
		}
		if resp.StatusCode == http.StatusConflict {
			return errConflictRetry
		}
		if resp.StatusCode == http.StatusRequestEntityTooLarge {
			return fmt.Errorf("%w: panel rejected staging commit size (%d)", ErrQuotaExceeded, sizeBytes)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("%w: staging commit returned status %d: %s", ErrTransferFailed, resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return verifyBlobResponseJSON("staging commit", respBody, digest, sizeBytes)
	})
}

func (m *Manager) headBlobHTTP(ctx context.Context, session TaskSession, digest string, expectedSize int64) (bool, error) {
	endpoint := strings.TrimRight(session.DataBaseURL, "/") + "/data/v1/nodes/" + session.NodeID + "/blobs/" + digest
	var hit bool
	err := m.retryOnConflict(ctx, "HEAD", func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+session.DataAccessToken)
		resp, err := m.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("%w: HEAD blob request: %v", ErrTransferFailed, err)
		}
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			if hdrSHA := strings.TrimSpace(resp.Header.Get("X-Content-SHA256")); hdrSHA != "" && !strings.EqualFold(hdrSHA, digest) {
				return fmt.Errorf("%w: HEAD X-Content-SHA256=%s want=%s", ErrDigestMismatch, hdrSHA, digest)
			}
			if resp.ContentLength >= 0 && resp.ContentLength != expectedSize {
				return fmt.Errorf("%w: HEAD Content-Length=%d want=%d", ErrSizeMismatch, resp.ContentLength, expectedSize)
			}
			hit = true
			return nil
		case http.StatusNotFound:
			hit = false
			return nil
		case http.StatusConflict:
			return errConflictRetry
		default:
			return fmt.Errorf("%w: HEAD returned status %d", ErrTransferFailed, resp.StatusCode)
		}
	})
	return hit, err
}

func (m *Manager) putBlobHTTP(ctx context.Context, session TaskSession, openBody func() (io.ReadCloser, error), digest string, sizeBytes int64, mediaType string) error {
	endpoint := strings.TrimRight(session.DataBaseURL, "/") + "/data/v1/nodes/" + session.NodeID + "/blobs/" + digest
	return m.retryOnConflict(ctx, "PUT", func() error {
		body, err := openBody()
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, body)
		if err != nil {
			_ = body.Close()
			return err
		}
		req.ContentLength = sizeBytes
		req.Header.Set("Authorization", "Bearer "+session.DataAccessToken)
		req.Header.Set("Content-Type", mediaType)
		req.Header.Set("X-Content-Length", strconv.FormatInt(sizeBytes, 10))

		resp, doErr := m.httpClient.Do(req)
		_ = body.Close()
		if doErr != nil {
			return fmt.Errorf("%w: PUT blob request: %v", ErrTransferFailed, doErr)
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("%w: read PUT blob response: %v", ErrTransferFailed, readErr)
		}
		if resp.StatusCode == http.StatusConflict {
			return errConflictRetry
		}
		if resp.StatusCode == http.StatusRequestEntityTooLarge {
			return fmt.Errorf("%w: panel rejected PUT size (%d)", ErrQuotaExceeded, sizeBytes)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("%w: PUT blob returned status %d: %s", ErrTransferFailed, resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return verifyBlobResponseJSON("PUT", respBody, digest, sizeBytes)
	})
}

// MaterializeInputs materializes all declared resolved_inputs for a downstream ExecuteUnit into
// local read-only paths before plugin execution. When BlobsDir is configured and holds the blob,
// single-file blobs are returned directly via zero-copy :ro path and dir_archives are unpacked
// directly from local CAS without HTTP; otherwise blobs are streamed over authenticated HTTP GET,
// verified against SHA-256 and byte length, and dir_archives are safely extracted to read-only dirs.
func (m *Manager) MaterializeInputs(ctx context.Context, session TaskSession, resolvedInputs map[string]*simulsysv1.ArtifactRef) (MaterializeResult, error) {
	result := MaterializeResult{
		Paths: make(map[string]string, len(resolvedInputs)),
	}
	if len(resolvedInputs) == 0 {
		return result, nil
	}
	inputsRoot := filepath.Join(session.TaskWorkDir, "inputs")
	if err := os.MkdirAll(inputsRoot, 0o700); err != nil {
		return MaterializeResult{}, fmt.Errorf("create inputs root: %w", err)
	}

	maxDownload := max(m.quotas.MaxIntermediateBytes, m.quotas.MaxReportAttachmentBytes)
	for _, alias := range slices.Sorted(maps.Keys(resolvedInputs)) {
		if err := ctx.Err(); err != nil {
			return MaterializeResult{}, err
		}
		if !isSafeSingleSegment(alias) {
			return MaterializeResult{}, fmt.Errorf("%w: illegal input alias %q", ErrInvalidPath, alias)
		}
		ref := resolvedInputs[alias]
		if ref == nil {
			return MaterializeResult{}, fmt.Errorf("%w: nil artifact ref for alias %q", ErrInvalidPath, alias)
		}
		digest := strings.ToLower(strings.TrimSpace(ref.GetSha256()))
		if !sha256HexRe.MatchString(digest) {
			return MaterializeResult{}, fmt.Errorf("%w: invalid sha256 %q for alias %q", ErrDigestMismatch, ref.GetSha256(), alias)
		}
		expectedSize := ref.GetSizeBytes()
		if expectedSize < 0 {
			return MaterializeResult{}, fmt.Errorf("%w: negative size for alias %q", ErrSizeMismatch, alias)
		}

		// Try local :ro BlobsDir zero-copy hit first.
		if localPath, hit, err := m.tryLocalBlob(ctx, digest, expectedSize, maxDownload); err != nil {
			return MaterializeResult{}, err
		} else if hit {
			if ref.GetKind() == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
				destDir := filepath.Join(inputsRoot, alias)
				if err := m.unpackVerifiedFile(ctx, localPath, destDir); err != nil {
					return MaterializeResult{}, err
				}
				result.Paths[alias] = destDir
			} else {
				result.Paths[alias] = localPath
			}
			result.LocalHits++
			m.recordCacheHit()
			continue
		}

		// Otherwise stream via authenticated HTTP GET.
		if session.DataBaseURL == "" || session.DataAccessToken == "" || session.NodeID == "" {
			return MaterializeResult{}, fmt.Errorf("%w: missing data plane endpoint, node_id, or token for alias %q", ErrTransferFailed, alias)
		}
		tmpDir := filepath.Join(session.TaskWorkDir, ".inputs-tmp")
		if err := os.MkdirAll(tmpDir, 0o700); err != nil {
			return MaterializeResult{}, fmt.Errorf("create inputs tmp dir: %w", err)
		}
		endpoint := strings.TrimRight(session.DataBaseURL, "/") + "/data/v1/nodes/" + session.NodeID + "/blobs/" + digest
		downloadedPath, err := m.downloadBlobHTTP(ctx, endpoint, session.DataAccessToken, tmpDir, digest, expectedSize, maxDownload)
		if err != nil {
			return MaterializeResult{}, err
		}

		if ref.GetKind() == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
			destDir := filepath.Join(inputsRoot, alias)
			unpackErr := m.unpackVerifiedFile(ctx, downloadedPath, destDir)
			_ = os.Remove(downloadedPath)
			if unpackErr != nil {
				_ = RemoveTree(destDir)
				return MaterializeResult{}, unpackErr
			}
			result.Paths[alias] = destDir
		} else {
			destPath := filepath.Join(inputsRoot, alias)
			if err := os.Rename(downloadedPath, destPath); err != nil {
				_ = os.Remove(downloadedPath)
				return MaterializeResult{}, fmt.Errorf("place materialized blob %q: %w", alias, err)
			}
			_ = os.Chmod(destPath, 0o444)
			result.Paths[alias] = destPath
		}
		result.HTTPDownloads++
		m.recordCacheMiss()
	}
	return result, nil
}

func (m *Manager) tryLocalBlob(ctx context.Context, digest string, expectedSize, maxBytes int64) (string, bool, error) {
	if m.blobsDir == "" {
		return "", false, nil
	}
	p := filepath.Join(m.blobsDir, digest[:2], digest[2:4], digest)
	fi, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("lstat local blob %s: %w", digest, err)
	}
	if !fi.Mode().IsRegular() {
		return "", false, fmt.Errorf("%w: local blob %s is not a regular file", ErrUnsupportedFileType, digest)
	}
	gotSHA, gotSize, err := hashRegularFile(ctx, p, maxBytes)
	if err != nil {
		return "", false, err
	}
	if gotSHA != digest {
		return "", false, fmt.Errorf("%w: local blob %s hash mismatch (%s)", ErrDigestMismatch, digest, gotSHA)
	}
	if gotSize != expectedSize {
		return "", false, fmt.Errorf("%w: local blob %s size=%d want=%d", ErrSizeMismatch, digest, gotSize, expectedSize)
	}
	return p, true, nil
}

func (m *Manager) downloadBlobHTTP(ctx context.Context, endpoint, token, tmpDir, digest string, expectedSize, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: GET blob %s: %v", ErrTransferFailed, digest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", fmt.Errorf("%w: GET blob %s returned status %d: %s", ErrTransferFailed, digest, resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
	}

	tmpFile, err := os.CreateTemp(tmpDir, "blob-*")
	if err != nil {
		return "", fmt.Errorf("create temp download file: %w", err)
	}
	tmpPath := tmpFile.Name()
	removeTmp := func() { _ = os.Remove(tmpPath) }

	hasher := sha256.New()
	var total int64
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			_ = tmpFile.Close()
			removeTmp()
			return "", err
		}
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			total += int64(n)
			if maxBytes > 0 && total > maxBytes {
				_ = tmpFile.Close()
				removeTmp()
				return "", fmt.Errorf("%w: downloaded blob %s exceeded max size %d", ErrQuotaExceeded, digest, maxBytes)
			}
			if _, wErr := tmpFile.Write(buf[:n]); wErr != nil {
				_ = tmpFile.Close()
				removeTmp()
				return "", fmt.Errorf("write downloaded blob: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			_ = tmpFile.Close()
			removeTmp()
			return "", fmt.Errorf("%w: read blob %s body: %v", ErrTransferFailed, digest, rErr)
		}
	}
	if err := tmpFile.Close(); err != nil {
		removeTmp()
		return "", err
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if gotSHA != digest {
		removeTmp()
		return "", fmt.Errorf("%w: downloaded blob expected %s, got %s", ErrDigestMismatch, digest, gotSHA)
	}
	if expectedSize >= 0 && total != expectedSize {
		removeTmp()
		return "", fmt.Errorf("%w: downloaded blob expected %d bytes, got %d", ErrSizeMismatch, expectedSize, total)
	}
	return tmpPath, nil
}

func (m *Manager) unpackVerifiedFile(ctx context.Context, archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open verified archive: %w", err)
	}
	_, unpackErr := UnpackDirArchive(ctx, f, destDir, m.unpackLimits)
	_ = f.Close()
	if unpackErr != nil {
		return unpackErr
	}
	if err := MakeTreeReadOnly(destDir); err != nil {
		return fmt.Errorf("mark materialized input read-only: %w", err)
	}
	return nil
}

func (m *Manager) checkIntermediateQuota(evalID, digest string, sizeBytes int64) error {
	if sizeBytes > m.quotas.MaxIntermediateBytes {
		return fmt.Errorf("%w: intermediate artifact size %d exceeds limit %d", ErrQuotaExceeded, sizeBytes, m.quotas.MaxIntermediateBytes)
	}
	if strings.TrimSpace(evalID) == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.evalQuotas[evalID]
	if !ok {
		if sizeBytes > m.quotas.MaxEvaluationIntermediateTotalBytes {
			return fmt.Errorf("%w: evaluation cumulative intermediate bytes %d exceeds limit %d", ErrQuotaExceeded, sizeBytes, m.quotas.MaxEvaluationIntermediateTotalBytes)
		}
		return nil
	}
	if _, already := st.digests[digest]; already {
		return nil
	}
	if st.totalBytes+sizeBytes > m.quotas.MaxEvaluationIntermediateTotalBytes {
		return fmt.Errorf("%w: evaluation cumulative intermediate bytes %d + %d exceeds limit %d", ErrQuotaExceeded, st.totalBytes, sizeBytes, m.quotas.MaxEvaluationIntermediateTotalBytes)
	}
	return nil
}

func (m *Manager) recordIntermediateExport(evalID, digest string, sizeBytes int64) {
	if strings.TrimSpace(evalID) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.evalQuotas[evalID]
	if !ok {
		// Evict oldest evaluation quota tracking entry if map grows large.
		if len(m.evalOrder) >= 4096 {
			oldest := m.evalOrder[0]
			m.evalOrder = m.evalOrder[1:]
			delete(m.evalQuotas, oldest)
		}
		st = &evalQuotaState{digests: make(map[string]int64)}
		m.evalQuotas[evalID] = st
		m.evalOrder = append(m.evalOrder, evalID)
	}
	if _, exists := st.digests[digest]; !exists {
		st.digests[digest] = sizeBytes
		st.totalBytes += sizeBytes
	}
}

func resolveNodeStagingDir(stagingRoot, nodeID string) string {
	cleaned := filepath.Clean(stagingRoot)
	if filepath.Base(cleaned) == nodeID {
		return cleaned
	}
	return filepath.Join(cleaned, nodeID)
}

func hashRegularFile(ctx context.Context, path string, maxBytes int64) (string, int64, error) {
	return copyRegularFileWithHash(ctx, path, io.Discard, maxBytes)
}

func copyRegularFileWithHash(ctx context.Context, srcPath string, dst io.Writer, maxBytes int64) (string, int64, error) {
	f, _, err := fsguard.OpenVerifiedRegularFile(srcPath, maxBytes)
	if err != nil {
		if errors.Is(err, fsguard.ErrFileSizeLimit) {
			return "", 0, fmt.Errorf("%w: %v", ErrQuotaExceeded, err)
		}
		if errors.Is(err, fsguard.ErrPathViolation) {
			return "", 0, fmt.Errorf("%w: %v", ErrUnsupportedFileType, err)
		}
		return "", 0, err
	}
	defer f.Close()

	hasher := sha256.New()
	var total int64
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		n, rErr := f.Read(buf)
		if n > 0 {
			total += int64(n)
			if maxBytes > 0 && total > maxBytes {
				return "", 0, fmt.Errorf("%w: file exceeded limit %d", ErrQuotaExceeded, maxBytes)
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return "", 0, wErr
			}
			_, _ = hasher.Write(buf[:n])
		}
		if errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			return "", 0, rErr
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), total, nil
}

func isSafeSingleSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	return !strings.ContainsAny(seg, `/\:`+"\x00")
}

func (m *Manager) sleepWithContext(ctx context.Context, d time.Duration) error {
	t := m.clk.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}
