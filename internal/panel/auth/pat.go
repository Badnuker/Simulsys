package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

const (
	PATPrefix            = "sim_pat_"
	NodeCredentialPrefix = "sim_node_"
	patLastUsedDebounce  = 5 * time.Minute
)

var (
	ErrTokenInvalid       = errors.New("API token is invalid or expired")
	ErrPrincipalIsolation = errors.New("credential type is forbidden on this interface")
)

// CreatePATResult returns the created PAT metadata plus the one-time raw plaintext token.
type CreatePATResult struct {
	Token    store.APIToken
	RawToken string
}

// PATService manages Personal API Token (PAT) issuance, authentication, listing, and revocation.
type PATService struct {
	tokens *store.TokenStore
	clk    clock.Clock
}

func NewPATService(pool *pgxpool.Pool, clk clock.Clock) *PATService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &PATService{
		tokens: store.NewTokenStore(pool),
		clk:    clk,
	}
}

// Create issues a new scoped PAT for userID and persists only its SHA-256 hash.
func (s *PATService) Create(ctx context.Context, userID uuid.UUID, name string, scopes []string, expiresAt time.Time) (*CreatePATResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: token name is required", ErrInvalidInput)
	}
	if len(scopes) == 0 {
		return nil, fmt.Errorf("%w: at least one scope is required", ErrInvalidInput)
	}

	normalizedScopes := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if !rbac.IsValidScope(sc) {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalidInput, sc)
		}
		if !slices.Contains(normalizedScopes, sc) {
			normalizedScopes = append(normalizedScopes, sc)
		}
	}

	now := s.clk.Now().UTC()
	if !expiresAt.After(now) {
		return nil, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidInput)
	}

	secretPart, err := generateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate PAT secret: %w", err)
	}
	rawToken := PATPrefix + secretPart
	hashBytes := sha256Sum(rawToken)
	prefix := rawToken
	if len(prefix) > len(PATPrefix)+6 {
		prefix = rawToken[:len(PATPrefix)+6]
	}

	tok := store.APIToken{
		ID:          uuidv7.NewAt(now),
		UserID:      userID,
		Name:        name,
		TokenHash:   hashBytes,
		TokenPrefix: prefix,
		Scopes:      normalizedScopes,
		ExpiresAt:   expiresAt.UTC(),
		CreatedAt:   now,
	}
	if err := s.tokens.Create(ctx, tok); err != nil {
		return nil, err
	}
	return &CreatePATResult{
		Token:    tok,
		RawToken: rawToken,
	}, nil
}

// List returns all PAT metadata records owned by userID (never includes plaintext tokens).
func (s *PATService) List(ctx context.Context, userID uuid.UUID) ([]store.APIToken, error) {
	return s.tokens.ListByUser(ctx, userID)
}

// Revoke immediately revokes a PAT owned by userID.
func (s *PATService) Revoke(ctx context.Context, userID, tokenID uuid.UUID) error {
	return s.tokens.RevokeByIDAndUser(ctx, tokenID, userID, s.clk.Now().UTC())
}

// RevokeAllByUserTx revokes all active PATs of userID inside an existing transaction.
func (s *PATService) RevokeAllByUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, revokedAt time.Time) error {
	return s.tokens.RevokeAllByUserTx(ctx, tx, userID, revokedAt)
}

// AuthenticatePAT validates a sim_pat_* bearer token and returns a PersonalAPIToken Principal.
func (s *PATService) AuthenticatePAT(ctx context.Context, rawToken string) (*Principal, error) {
	if !strings.HasPrefix(rawToken, PATPrefix) {
		return nil, ErrTokenInvalid
	}

	now := s.clk.Now().UTC()
	hashBytes := sha256Sum(rawToken)
	row, err := s.tokens.GetActiveByHash(ctx, hashBytes, now)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	if !row.User.IsActive {
		return nil, ErrAccountDisabled
	}

	// Debounce last_used_at writes to avoid write amplification on hot API scripts (ADR-0009).
	if row.Token.LastUsedAt == nil || now.Sub(*row.Token.LastUsedAt) >= patLastUsedDebounce {
		_ = s.tokens.UpdateLastUsed(ctx, row.Token.ID, now)
	}

	return &Principal{
		Type:        PrincipalPersonalAPIToken,
		User:        row.User,
		TokenID:     row.Token.ID,
		TokenScopes: row.Token.Scopes,
	}, nil
}
