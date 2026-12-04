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

// UserIdentity decouples external authentication providers (e.g., OIDC/OAuth2) from users (ADR-0007).
type UserIdentity struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Provider  string
	Subject   string
	Email     *string
	CreatedAt time.Time
}

// UserListFilter filters user listing queries.
type UserListFilter struct {
	GlobalRole string
	IsActive   *bool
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

// List returns users matching filter ordered chronologically by id (UUIDv7).
func (s *UserStore) List(ctx context.Context, filter UserListFilter) ([]User, error) {
	var where []string
	var args []any
	idx := 1

	if role := strings.TrimSpace(filter.GlobalRole); role != "" {
		where = append(where, fmt.Sprintf("global_role = $%d", idx))
		args = append(args, role)
		idx++
	}
	if filter.IsActive != nil {
		where = append(where, fmt.Sprintf("is_active = $%d", idx))
		args = append(args, *filter.IsActive)
		idx++
	}

	query := `SELECT id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at
		FROM users`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY id ASC"

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

// GetByIDForUpdateTx locks and returns a user inside a transaction.
func (s *UserStore) GetByIDForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (User, error) {
	var u User
	err := tx.QueryRow(
		ctx,
		`SELECT id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at
		 FROM users WHERE id = $1 FOR UPDATE`,
		id,
	).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("lock user by id: %w", err)
	}
	return u, nil
}

// UpdateAdminFieldsTx updates global_role, is_active, and display_name inside an existing transaction.
func (s *UserStore) UpdateAdminFieldsTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, globalRole string, isActive bool, displayName string, updatedAt time.Time) (User, error) {
	var u User
	err := tx.QueryRow(
		ctx,
		`UPDATE users
		 SET global_role = $2, is_active = $3, display_name = $4, updated_at = $5
		 WHERE id = $1
		 RETURNING id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at`,
		userID, globalRole, isActive, displayName, updatedAt,
	).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("update user admin fields: %w", err)
	}
	return u, nil
}

// CreateIdentityTx binds an external OIDC/OAuth2 identity to a user inside an existing transaction.
func (s *UserStore) CreateIdentityTx(ctx context.Context, tx pgx.Tx, ident UserIdentity) error {
	_, err := tx.Exec(
		ctx,
		`INSERT INTO user_identities (id, user_id, provider, subject, email, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		ident.ID, ident.UserID, strings.TrimSpace(ident.Provider), strings.TrimSpace(ident.Subject), ident.Email, ident.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user_identity: %w", err)
	}
	return nil
}

// GetByIdentity resolves a user by decoupled (provider, subject) external identity.
func (s *UserStore) GetByIdentity(ctx context.Context, provider, subject string) (User, error) {
	var u User
	err := s.pool.QueryRow(
		ctx,
		`SELECT u.id, u.username, u.email, u.display_name, u.password_hash, u.global_role, u.is_active, u.created_at, u.updated_at
		 FROM user_identities ui
		 JOIN users u ON u.id = ui.user_id
		 WHERE ui.provider = $1 AND ui.subject = $2`,
		strings.TrimSpace(provider), strings.TrimSpace(subject),
	).Scan(&u.ID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.GlobalRole, &u.IsActive, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("get user by identity: %w", err)
	}
	return u, nil
}

// ListIdentitiesByUser lists external identities linked to a user.
func (s *UserStore) ListIdentitiesByUser(ctx context.Context, userID uuid.UUID) ([]UserIdentity, error) {
	rows, err := s.pool.Query(
		ctx,
		`SELECT id, user_id, provider, subject, email, created_at
		 FROM user_identities
		 WHERE user_id = $1
		 ORDER BY id ASC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list user identities: %w", err)
	}
	defer rows.Close()

	var list []UserIdentity
	for rows.Next() {
		var ui UserIdentity
		if err := rows.Scan(&ui.ID, &ui.UserID, &ui.Provider, &ui.Subject, &ui.Email, &ui.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan user identity: %w", err)
		}
		list = append(list, ui)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user identities: %w", err)
	}
	return list, nil
}
