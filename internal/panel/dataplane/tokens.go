package dataplane

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/shared/clock"
)

const (
	// DataTokenPrefix identifies short-lived scoped node data plane tokens issued by Panel.
	DataTokenPrefix = "sim_data_"
	// DefaultTokenTTL is the fallback lifetime when a caller omits TTL.
	DefaultTokenTTL = 10 * time.Minute
)

var (
	ErrTokenInvalid = errors.New("invalid scoped data token")
	ErrTokenExpired = errors.New("scoped data token expired")
)

// TokenClaims scopes data access to one node and either one Work Unit lease or one validation.
type TokenClaims struct {
	NodeID               string   `json:"nid"`
	WorkUnitID           string   `json:"wid,omitempty"`
	LeaseID              string   `json:"lid,omitempty"`
	ValidationRequestID  string   `json:"vid,omitempty"`
	AllowedDatasetDigest string   `json:"ds,omitempty"`
	AllowedBlobSHA256s   []string `json:"blobs,omitempty"`
	AllowStagingCommit   bool     `json:"stg,omitempty"`
	AllowBlobUpload      bool     `json:"up,omitempty"`
	MaxUploadBytes       int64    `json:"max,omitempty"`
	IssuedAt             int64    `json:"iat"`
	ExpiresAt            int64    `json:"exp"`
}

// AllowsDataset reports whether the token authorizes access to datasetDigest.
func (c TokenClaims) AllowsDataset(datasetDigest string) bool {
	if c.AllowedDatasetDigest == "" {
		return false
	}
	norm, err := blobstore.NormalizeSHA256(datasetDigest)
	if err != nil {
		return false
	}
	return c.AllowedDatasetDigest == norm
}

// AllowsBlob reports whether the token explicitly lists sha256 in AllowedBlobSHA256s.
func (c TokenClaims) AllowsBlob(digest string) bool {
	norm, err := blobstore.NormalizeSHA256(digest)
	if err != nil {
		return false
	}
	return slices.Contains(c.AllowedBlobSHA256s, norm)
}

// TokenEngine issues and verifies HMAC-SHA256 signed scoped data-plane tokens.
type TokenEngine struct {
	secret []byte
	clk    clock.Clock
}

// NewTokenEngine creates a TokenEngine. If secret is empty, a fresh 32-byte random secret is generated.
func NewTokenEngine(secret string, clk clock.Clock) (*TokenEngine, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	var key []byte
	if strings.TrimSpace(secret) != "" {
		sum := sha256.Sum256([]byte(secret))
		key = sum[:]
	} else {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate data token secret: %w", err)
		}
	}
	return &TokenEngine{
		secret: key,
		clk:    clk,
	}, nil
}

// Issue mints a signed sim_data_<payload>.<sig> token valid for ttl from Clock.Now().
func (e *TokenEngine) Issue(claims TokenClaims, ttl time.Duration) (string, error) {
	if !claims.hasRequestBinding() {
		return "", errors.New("data token requires a node and exactly one request binding")
	}
	if ttl <= 0 {
		ttl = DefaultTokenTTL
	}
	if claims.AllowedDatasetDigest != "" {
		norm, err := blobstore.NormalizeSHA256(claims.AllowedDatasetDigest)
		if err != nil {
			return "", fmt.Errorf("invalid allowed_dataset_digest: %w", err)
		}
		claims.AllowedDatasetDigest = norm
	}
	if len(claims.AllowedBlobSHA256s) > 0 {
		normed := make([]string, len(claims.AllowedBlobSHA256s))
		for i, b := range claims.AllowedBlobSHA256s {
			n, err := blobstore.NormalizeSHA256(b)
			if err != nil {
				return "", fmt.Errorf("invalid allowed_blob_sha256 %q: %w", b, err)
			}
			normed[i] = n
		}
		claims.AllowedBlobSHA256s = normed
	}

	now := e.clk.Now().UTC()
	claims.IssuedAt = now.Unix()
	claims.ExpiresAt = now.Add(ttl).Unix()

	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal data token claims: %w", err)
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := e.sign(encodedPayload)
	encodedSig := base64.RawURLEncoding.EncodeToString(sig)
	return DataTokenPrefix + encodedPayload + "." + encodedSig, nil
}

// Verify validates prefix, HMAC signature, structure, and expiration against Clock.Now().
func (e *TokenEngine) Verify(rawToken string) (TokenClaims, error) {
	if !strings.HasPrefix(rawToken, DataTokenPrefix) {
		return TokenClaims{}, ErrTokenInvalid
	}
	body := strings.TrimPrefix(rawToken, DataTokenPrefix)
	parts := strings.Split(body, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return TokenClaims{}, ErrTokenInvalid
	}

	providedSig, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return TokenClaims{}, ErrTokenInvalid
	}
	expectedSig := e.sign(parts[0])
	if subtle.ConstantTimeCompare(providedSig, expectedSig) != 1 {
		return TokenClaims{}, ErrTokenInvalid
	}

	payloadBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return TokenClaims{}, ErrTokenInvalid
	}
	var claims TokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return TokenClaims{}, ErrTokenInvalid
	}
	if !claims.hasRequestBinding() {
		return TokenClaims{}, ErrTokenInvalid
	}
	if e.clk.Now().UTC().Unix() >= claims.ExpiresAt {
		return TokenClaims{}, ErrTokenExpired
	}
	return claims, nil
}

func (c TokenClaims) hasRequestBinding() bool {
	if !nonzeroUUID(c.NodeID) {
		return false
	}
	if c.ValidationRequestID != "" {
		return nonzeroUUID(c.ValidationRequestID) && c.WorkUnitID == "" && c.LeaseID == "" &&
			c.AllowedDatasetDigest != "" && len(c.AllowedBlobSHA256s) == 0 &&
			!c.AllowBlobUpload && !c.AllowStagingCommit && c.MaxUploadBytes == 0
	}
	return nonzeroUUID(c.WorkUnitID) && nonzeroUUID(c.LeaseID)
}

func nonzeroUUID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func (e *TokenEngine) sign(encodedPayload string) []byte {
	mac := hmac.New(sha256.New, e.secret)
	_, _ = mac.Write([]byte(encodedPayload))
	return mac.Sum(nil)
}
