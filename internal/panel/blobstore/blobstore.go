package blobstore

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

// Default security & storage quotas.
const (
	DefaultMaxDatasetFiles                      = 5000
	DefaultMaxDatasetTotalBytes           int64 = 2 * 1024 * 1024 * 1024 // 2 GiB
	DefaultMaxSubmissionAttach            int64 = 50 * 1024 * 1024       // 50 MiB
	DefaultMaxReportAttach                int64 = 64 * 1024 * 1024       // 64 MiB
	DefaultMaxIntermediateArtifact        int64 = 512 * 1024 * 1024      // 512 MiB
	DefaultMaxEvaluationIntermediateTotal int64 = 1024 * 1024 * 1024     // 1 GiB
	DefaultGCGracePeriod                        = time.Hour
	DefaultDraftDatasetTTL                      = 7 * 24 * time.Hour
	DefaultDiagnosticOverflowTTL                = 14 * 24 * time.Hour
	DefaultIntermediateArtifactTTL              = 24 * time.Hour
)

// Sentinel errors returned by BlobStore, DatasetService, and GC operations.
var (
	ErrNotFound                    = errors.New("blob not found")
	ErrInvalidDigest               = errors.New("invalid sha256 digest")
	ErrDigestMismatch              = errors.New("sha256 digest mismatch")
	ErrSizeMismatch                = errors.New("byte size mismatch")
	ErrQuotaExceeded               = errors.New("storage quota exceeded")
	ErrInvalidPath                 = errors.New("invalid path")
	ErrInvalidArchive              = errors.New("invalid archive")
	ErrBlobDeleting                = errors.New("blob is currently being deleted by GC; retry shortly")
	ErrUnsupportedMode             = errors.New("unsupported file type")
	ErrInvalidArtifact             = errors.New("invalid exported artifact")
	ErrInvalidSubmissionAttachment = errors.New("invalid submission attachment")
)

var sha256Regex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// NormalizeSHA256 trims and lowercases a SHA-256 hex digest and verifies its 64-hex format.
func NormalizeSHA256(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !sha256Regex.MatchString(s) {
		return "", ErrInvalidDigest
	}
	return s, nil
}

// ReadSeekCloser combines io.Reader, io.Seeker, and io.Closer (compatible with http.ServeContent).
type ReadSeekCloser interface {
	io.Reader
	io.Seeker
	io.Closer
}

// PutOptions configures streaming upload validation and limits.
type PutOptions struct {
	ExpectedSHA256       string
	ExpectedSize         int64 // <= 0 means unspecified (unless RequireExactZeroSize is true)
	RequireExactZeroSize bool
	MaxSize              int64 // <= 0 means no explicit cap enforced by BlobStore
	MediaType            string
}

// PutResult describes a verified stored or staged blob.
type PutResult struct {
	SHA256    string
	SizeBytes int64
	Existed   bool
}

// ObjectInfo describes metadata for an existing blob object on the backend.
type ObjectInfo struct {
	SHA256    string
	SizeBytes int64
	ModTime   time.Time
}

// StagedTemp represents a verified temporary file waiting for atomic promotion into blobs/.
type StagedTemp struct {
	Path      string
	SHA256    string
	SizeBytes int64
	cleanup   func()
}

// Cleanup removes the temporary file if it has not been promoted yet.
func (s *StagedTemp) Cleanup() {
	if s != nil && s.cleanup != nil {
		fn := s.cleanup
		s.cleanup = nil
		fn()
	}
}

// BlobStore is the pluggable content-addressed binary storage interface.
type BlobStore interface {
	BackendName() string
	PutStream(ctx context.Context, r io.Reader, opts PutOptions) (PutResult, error)
	StageStream(ctx context.Context, r io.Reader, opts PutOptions) (*StagedTemp, error)
	PromoteTemp(ctx context.Context, temp *StagedTemp) (existed bool, err error)
	Open(ctx context.Context, sha256 string) (ReadSeekCloser, ObjectInfo, error)
	Stat(ctx context.Context, sha256 string) (ObjectInfo, error)
	Delete(ctx context.Context, sha256 string) error
	CheckReady(ctx context.Context) error
}
