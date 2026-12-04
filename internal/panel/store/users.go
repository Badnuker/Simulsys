package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	RoleAdmin      = "admin"
	RoleInstructor = "instructor"
	RoleStudent    = "student"
)

// User represents a local platform user account.
type User struct {
	ID           uuid.UUID
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	GlobalRole   string
	IsActive     bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// UserStore provides SQL-first persistence for users.
type UserStore struct {
	pool *pgxpool.Pool
}

func NewUserStore(pool *pgxpool.Pool) *UserStore {
	return &UserStore{pool: pool}
}

func (s *UserStore) CountAdmins(ctx context.Context) (int64, error) {
	var count int64
	err := s.pool.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE global_role = $1", RoleAdmin).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count admins: %w", err)
	}
	return count, nil
}

// CreateWithTx inserts a user inside an existing transaction.
func (s *UserStore) CreateWithTx(ctx context.Context, tx pgx.Tx, u User) error {
	_, err := tx.Exec(
		ctx,
		`INSERT INTO users (id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		u.ID, strings.TrimSpace(u.Username), strings.TrimSpace(u.Email), u.DisplayName, u.PasswordHash, u.GlobalRole, u.IsActive, u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// Insert inserts a user directly on the pool.
func (s *UserStore) Insert(ctx context.Context, u User) error {
	_, err := s.pool.Exec(
		ctx,
		`INSERT INTO users (id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		u.ID, strings.TrimSpace(u.Username), strings.TrimSpace(u.Email), u.DisplayName, u.PasswordHash, u.GlobalRole, u.IsActive, u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

func (s *UserStore) GetByID(ctx context.Context, id uuid.UUID) (User, error) {
	var u User
	err := s.pool.QueryRow(
		ctx,
		`SELECT id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at
		 FROM users WHERE id = $1`,
		id,
	).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user by id: %w", err)
	}
	return u, nil
}

// GetByUsernameOrEmail looks up a user case-insensitively by username or email.
func (s *UserStore) GetByUsernameOrEmail(ctx context.Context, identifier string) (User, error) {
	id := strings.ToLower(strings.TrimSpace(identifier))
	var u User
	err := s.pool.QueryRow(
		ctx,
		`SELECT id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at
		 FROM users
		 WHERE LOWER(username) = $1 OR LOWER(email) = $1
		 LIMIT 1`,
		id,
	).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user by identifier: %w", err)
	}
	return u, nil
}

// UpdatePasswordHashTx updates a user's password hash inside an existing transaction.
func (s *UserStore) UpdatePasswordHashTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, passwordHash string, updatedAt time.Time) error {
	tag, err := tx.Exec(
		ctx,
		`UPDATE users SET password_hash = $2, updated_at = $3 WHERE id = $1`,
		userID, passwordHash, updatedAt,
	)
	if err != nil {
		return fmt.Errorf("update password hash: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
