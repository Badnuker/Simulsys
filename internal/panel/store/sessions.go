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

// UserSession represents a server-side revocable HumanSession persisted in user_sessions.
type UserSession struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  []byte
	CSRFToken  string
	ExpiresAt  time.Time
	LastSeenAt time.Time
	CreatedAt  time.Time
	RevokedAt  *time.Time
}

// SessionWithUser pairs an active UserSession with its owning User.
type SessionWithUser struct {
	Session UserSession
	User    User
}

// SessionStore provides SQL-first persistence for user_sessions.
type SessionStore struct {
	pool *pgxpool.Pool
}

func NewSessionStore(pool *pgxpool.Pool) *SessionStore {
	return &SessionStore{pool: pool}
}

func (s *SessionStore) Create(ctx context.Context, sess UserSession) error {
	_, err := s.pool.Exec(
		ctx,
		`INSERT INTO user_sessions (id, user_id, token_hash, csrf_token, expires_at, last_seen_at, created_at, revoked_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		sess.ID, sess.UserID, sess.TokenHash, sess.CSRFToken, sess.ExpiresAt, sess.LastSeenAt, sess.CreatedAt, sess.RevokedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user_session: %w", err)
	}
	return nil
}

// GetActiveByTokenHash returns a non-revoked, non-expired session and its user.
func (s *SessionStore) GetActiveByTokenHash(ctx context.Context, tokenHash []byte, now time.Time) (SessionWithUser, error) {
	var res SessionWithUser
	err := s.pool.QueryRow(
		ctx,
		`SELECT
			s.id, s.user_id, s.token_hash, s.csrf_token, s.expires_at, s.last_seen_at, s.created_at, s.revoked_at,
			u.id, u.username, u.email, u.display_name, u.password_hash, u.global_role, u.is_active, u.created_at, u.updated_at
		 FROM user_sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = $1
		   AND s.revoked_at IS NULL
		   AND s.expires_at > $2`,
		tokenHash, now,
	).Scan(
		&res.Session.ID, &res.Session.UserID, &res.Session.TokenHash, &res.Session.CSRFToken,
		&res.Session.ExpiresAt, &res.Session.LastSeenAt, &res.Session.CreatedAt, &res.Session.RevokedAt,
		&res.User.ID, &res.User.Username, &res.User.Email, &res.User.DisplayName,
		&res.User.PasswordHash, &res.User.GlobalRole, &res.User.IsActive, &res.User.CreatedAt, &res.User.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionWithUser{}, ErrNotFound
	}
	if err != nil {
		return SessionWithUser{}, fmt.Errorf("get active session: %w", err)
	}
	return res, nil
}

// UpdateSlidingExpiry updates last_seen_at and expires_at for an active session.
func (s *SessionStore) UpdateSlidingExpiry(ctx context.Context, sessionID uuid.UUID, lastSeenAt, expiresAt time.Time) error {
	_, err := s.pool.Exec(
		ctx,
		`UPDATE user_sessions
		 SET last_seen_at = $2, expires_at = $3
		 WHERE id = $1 AND revoked_at IS NULL`,
		sessionID, lastSeenAt, expiresAt,
	)
	if err != nil {
		return fmt.Errorf("update session sliding expiry: %w", err)
	}
	return nil
}

// RevokeByID revokes a single session by ID.
func (s *SessionStore) RevokeByID(ctx context.Context, sessionID uuid.UUID, revokedAt time.Time) error {
	_, err := s.pool.Exec(
		ctx,
		`UPDATE user_sessions SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL`,
		sessionID, revokedAt,
	)
	if err != nil {
		return fmt.Errorf("revoke session by id: %w", err)
	}
	return nil
}

// RevokeAllByUserTx revokes all active sessions for a user inside an existing transaction.
func (s *SessionStore) RevokeAllByUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, revokedAt time.Time) error {
	_, err := tx.Exec(
		ctx,
		`UPDATE user_sessions SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL`,
		userID, revokedAt,
	)
	if err != nil {
		return fmt.Errorf("revoke all user sessions: %w", err)
	}
	return nil
}
