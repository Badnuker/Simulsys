package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// APIToken represents a scoped Personal API Token (PAT) stored in api_tokens (hash only).
type APIToken struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	Name        string
	TokenHash   []byte
	TokenPrefix string
	Scopes      []string
	ExpiresAt   time.Time
	LastUsedAt  *time.Time
	RevokedAt   *time.Time
	CreatedAt   time.Time
}

// APITokenWithUser pairs an active APIToken with its owning User.
type APITokenWithUser struct {
	Token APIToken
	User  User
}

// TokenStore provides SQL-first persistence for api_tokens.
type TokenStore struct {
	pool *pgxpool.Pool
}

func NewTokenStore(pool *pgxpool.Pool) *TokenStore {
	return &TokenStore{pool: pool}
}

func (s *TokenStore) Create(ctx context.Context, tok APIToken) error {
	_, err := s.pool.Exec(
		ctx,
		`INSERT INTO api_tokens (id, user_id, name, token_hash, token_prefix, scopes, expires_at, last_used_at, revoked_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		tok.ID, tok.UserID, tok.Name, tok.TokenHash, tok.TokenPrefix, tok.Scopes, tok.ExpiresAt, tok.LastUsedAt, tok.RevokedAt, tok.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert api_token: %w", err)
	}
	return nil
}

// GetActiveByHash returns a non-revoked, non-expired PAT joined with its owning User.
func (s *TokenStore) GetActiveByHash(ctx context.Context, tokenHash []byte, now time.Time) (APITokenWithUser, error) {
	var res APITokenWithUser
	err := s.pool.QueryRow(
		ctx,
		`SELECT
			t.id, t.user_id, t.name, t.token_hash, t.token_prefix, t.scopes, t.expires_at, t.last_used_at, t.revoked_at, t.created_at,
			u.id, u.username, u.email, u.display_name, u.password_hash, u.global_role, u.is_active, u.created_at, u.updated_at
		 FROM api_tokens t
		 JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = $1
		   AND t.revoked_at IS NULL
		   AND t.expires_at > $2`,
		tokenHash, now,
	).Scan(
		&res.Token.ID, &res.Token.UserID, &res.Token.Name, &res.Token.TokenHash, &res.Token.TokenPrefix,
		&res.Token.Scopes, &res.Token.ExpiresAt, &res.Token.LastUsedAt, &res.Token.RevokedAt, &res.Token.CreatedAt,
		&res.User.ID, &res.User.Username, &res.User.Email, &res.User.DisplayName,
		&res.User.PasswordHash, &res.User.GlobalRole, &res.User.IsActive, &res.User.CreatedAt, &res.User.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return APITokenWithUser{}, ErrNotFound
	}
	if err != nil {
		return APITokenWithUser{}, fmt.Errorf("get active api_token: %w", err)
	}
	return res, nil
}

// ListByUser returns all non-revoked (or all) PATs owned by userID ordered newest first.
func (s *TokenStore) ListByUser(ctx context.Context, userID uuid.UUID) ([]APIToken, error) {
	rows, err := s.pool.Query(
		ctx,
		`SELECT id, user_id, name, token_hash, token_prefix, scopes, expires_at, last_used_at, revoked_at, created_at
		 FROM api_tokens
		 WHERE user_id = $1
		 ORDER BY created_at DESC, id DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list api_tokens: %w", err)
	}
	defer rows.Close()

	var tokens []APIToken
	for rows.Next() {
		var tok APIToken
		if err := rows.Scan(
			&tok.ID, &tok.UserID, &tok.Name, &tok.TokenHash, &tok.TokenPrefix,
			&tok.Scopes, &tok.ExpiresAt, &tok.LastUsedAt, &tok.RevokedAt, &tok.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan api_token: %w", err)
		}
		tokens = append(tokens, tok)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate api_tokens: %w", err)
	}
	return tokens, nil
}

// RevokeByIDAndUser revokes a single PAT owned by userID.
func (s *TokenStore) RevokeByIDAndUser(ctx context.Context, tokenID, userID uuid.UUID, revokedAt time.Time) error {
	tag, err := s.pool.Exec(
		ctx,
		`UPDATE api_tokens
		 SET revoked_at = $3
		 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`,
		tokenID, userID, revokedAt,
	)
	if err != nil {
		return fmt.Errorf("revoke api_token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeAllByUserTx revokes all active PATs belonging to userID inside an existing transaction.
func (s *TokenStore) RevokeAllByUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, revokedAt time.Time) error {
	_, err := tx.Exec(
		ctx,
		`UPDATE api_tokens
		 SET revoked_at = $2
		 WHERE user_id = $1 AND revoked_at IS NULL`,
		userID, revokedAt,
	)
	if err != nil {
		return fmt.Errorf("revoke all user api_tokens: %w", err)
	}
	return nil
}

// UpdateLastUsed updates last_used_at for a PAT.
func (s *TokenStore) UpdateLastUsed(ctx context.Context, tokenID uuid.UUID, lastUsedAt time.Time) error {
	_, err := s.pool.Exec(
		ctx,
		`UPDATE api_tokens SET last_used_at = $2 WHERE id = $1 AND revoked_at IS NULL`,
		tokenID, lastUsedAt,
	)
	if err != nil {
		return fmt.Errorf("update api_token last_used_at: %w", err)
	}
	return nil
}
