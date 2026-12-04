package auth

import (
	"context"
	"errors"
	"fmt"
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

// UserTokenRevoker is an internal seam allowing UserAdminService to revoke all PATs
// in the same transaction as user deactivation.
type UserTokenRevoker interface {
	RevokeAllByUserTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, revokedAt time.Time) error
}

// BatchUserInput defines one user record in a CSV or JSON admin batch import.
type BatchUserInput struct {
	Username         string `json:"username"`
	Email            string `json:"email"`
	DisplayName      string `json:"display_name"`
	Password         string `json:"password"`
	GlobalRole       string `json:"global_role"`
	ExternalProvider string `json:"external_provider,omitempty"`
	ExternalSubject  string `json:"external_subject,omitempty"`
}

// UserPatchInput describes partial admin updates to an existing user account.
type UserPatchInput struct {
	GlobalRole  *string `json:"global_role"`
	IsActive    *bool   `json:"is_active"`
	DisplayName *string `json:"display_name"`
}

// UserAdminService handles Admin user management: batch import, listing, role changes,
// and immediate deactivation kickout with mandatory Audit Log recording.
type UserAdminService struct {
	pool         *pgxpool.Pool
	users        *store.UserStore
	sessions     *store.SessionStore
	tokenRevoker UserTokenRevoker
	audit        *AuditService
	cache        SessionCache
	clk          clock.Clock
}

func NewUserAdminService(
	pool *pgxpool.Pool,
	cache SessionCache,
	audit *AuditService,
	tokenRevoker UserTokenRevoker,
	clk clock.Clock,
) *UserAdminService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &UserAdminService{
		pool:         pool,
		users:        store.NewUserStore(pool),
		sessions:     store.NewSessionStore(pool),
		tokenRevoker: tokenRevoker,
		audit:        audit,
		cache:        cache,
		clk:          clk,
	}
}

// ListUsers returns platform users matching filter.
func (s *UserAdminService) ListUsers(ctx context.Context, filter store.UserListFilter) ([]store.User, error) {
	if filter.GlobalRole != "" && !rbac.IsValidGlobalRole(filter.GlobalRole) {
		return nil, fmt.Errorf("%w: invalid global_role %q", ErrInvalidInput, filter.GlobalRole)
	}
	return s.users.List(ctx, filter)
}

// BatchImport atomically validates and imports users (with optional decoupled user_identities)
// and appends a user.batch_imported Audit Log record in the same transaction.
func (s *UserAdminService) BatchImport(ctx context.Context, actor *Principal, inputs []BatchUserInput, format string, ipAddress string) ([]store.User, error) {
	if len(inputs) == 0 {
		return nil, fmt.Errorf("%w: at least one user is required", ErrInvalidInput)
	}

	type preparedUser struct {
		user     store.User
		identity *store.UserIdentity
	}

	now := s.clk.Now().UTC()
	seenUsernames := make(map[string]struct{}, len(inputs))
	seenEmails := make(map[string]struct{}, len(inputs))
	prepared := make([]preparedUser, 0, len(inputs))

	// Validate and hash passwords BEFORE opening the PostgreSQL transaction.
	for i, in := range inputs {
		username := strings.TrimSpace(in.Username)
		email := strings.TrimSpace(in.Email)
		displayName := strings.TrimSpace(in.DisplayName)
		role := strings.ToLower(strings.TrimSpace(in.GlobalRole))
		if role == "" {
			role = rbac.RoleStudent
		}
		if username == "" || email == "" {
			return nil, fmt.Errorf("%w: row %d requires non-empty username and email", ErrInvalidInput, i+1)
		}
		if !rbac.IsValidGlobalRole(role) {
			return nil, fmt.Errorf("%w: row %d has invalid global_role %q", ErrInvalidInput, i+1, in.GlobalRole)
		}

		lowerUser := strings.ToLower(username)
		lowerEmail := strings.ToLower(email)
		if _, dup := seenUsernames[lowerUser]; dup {
			return nil, fmt.Errorf("%w: duplicate username %q in batch", ErrConflict, username)
		}
		if _, dup := seenEmails[lowerEmail]; dup {
			return nil, fmt.Errorf("%w: duplicate email %q in batch", ErrConflict, email)
		}
		seenUsernames[lowerUser] = struct{}{}
		seenEmails[lowerEmail] = struct{}{}

		extProvider := strings.TrimSpace(in.ExternalProvider)
		extSubject := strings.TrimSpace(in.ExternalSubject)
		if (extProvider == "") != (extSubject == "") {
			return nil, fmt.Errorf("%w: row %d external_provider and external_subject must both be set or both empty", ErrInvalidInput, i+1)
		}

		var passwordHash string
		if in.Password != "" {
			if len(in.Password) < 8 {
				return nil, fmt.Errorf("%w: row %d password must be at least 8 characters", ErrWeakPassword, i+1)
			}
			hash, err := HashPassword(in.Password)
			if err != nil {
				return nil, fmt.Errorf("hash password for row %d: %w", i+1, err)
			}
			passwordHash = hash
		} else if extProvider == "" {
			return nil, fmt.Errorf("%w: row %d requires a password or external identity", ErrInvalidInput, i+1)
		}

		if displayName == "" {
			displayName = username
		}

		userID := uuidv7.NewAt(now)
		u := store.User{
			ID:           userID,
			Username:     username,
			Email:        email,
			DisplayName:  displayName,
			PasswordHash: passwordHash,
			GlobalRole:   role,
			IsActive:     true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}

		var ident *store.UserIdentity
		if extProvider != "" {
			emailCopy := email
			ident = &store.UserIdentity{
				ID:        uuidv7.NewAt(now),
				UserID:    userID,
				Provider:  extProvider,
				Subject:   extSubject,
				Email:     &emailCopy,
				CreatedAt: now,
			}
		}
		prepared = append(prepared, preparedUser{user: u, identity: ident})
	}

	created := make([]store.User, 0, len(prepared))
	usernames := make([]string, 0, len(prepared))

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		for _, item := range prepared {
			if err := s.users.CreateWithTx(ctx, tx, item.user); err != nil {
				if store.IsUniqueViolation(err) {
					return ErrConflict
				}
				return err
			}
			if item.identity != nil {
				if err := s.users.CreateIdentityTx(ctx, tx, *item.identity); err != nil {
					if store.IsUniqueViolation(err) {
						return ErrConflict
					}
					return err
				}
			}
			created = append(created, item.user)
			usernames = append(usernames, item.user.Username)
		}

		if s.audit != nil {
			actorUserID, actorType := ActorFromPrincipal(actor)
			if err := s.audit.RecordTx(ctx, tx, AuditEntry{
				ActorUserID: actorUserID,
				ActorType:   actorType,
				Action:      AuditActionUserBatchImported,
				TargetType:  "users",
				TargetID:    fmt.Sprintf("batch:%d", len(created)),
				Metadata: map[string]any{
					"imported_count": len(created),
					"format":         format,
					"usernames":      usernames,
				},
				IPAddress: ipAddress,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateUser updates a user's global_role, is_active, or display_name.
// Deactivation atomically revokes all active HumanSessions and PATs, writes an Audit Log entry,
// and synchronously evicts the user's SessionCache entries immediately after commit.
func (s *UserAdminService) UpdateUser(ctx context.Context, actor *Principal, targetUserID uuid.UUID, patch UserPatchInput, ipAddress string) (store.User, error) {
	if patch.GlobalRole == nil && patch.IsActive == nil && patch.DisplayName == nil {
		return store.User{}, fmt.Errorf("%w: at least one field must be provided", ErrInvalidInput)
	}
	if patch.GlobalRole != nil {
		role := strings.ToLower(strings.TrimSpace(*patch.GlobalRole))
		if !rbac.IsValidGlobalRole(role) {
			return store.User{}, fmt.Errorf("%w: invalid global_role %q", ErrInvalidInput, *patch.GlobalRole)
		}
		patch.GlobalRole = &role
	}

	now := s.clk.Now().UTC()
	var updated store.User
	var needCacheEvict bool

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		existing, err := s.users.GetByIDForUpdateTx(ctx, tx, targetUserID)
		if errors.Is(err, store.ErrNotFound) {
			return store.ErrNotFound
		}
		if err != nil {
			return err
		}

		newRole := existing.GlobalRole
		if patch.GlobalRole != nil {
			newRole = *patch.GlobalRole
		}
		newActive := existing.IsActive
		if patch.IsActive != nil {
			newActive = *patch.IsActive
		}
		newDisplayName := existing.DisplayName
		if patch.DisplayName != nil {
			trimmed := strings.TrimSpace(*patch.DisplayName)
			if trimmed == "" {
				return fmt.Errorf("%w: display_name cannot be empty", ErrInvalidInput)
			}
			newDisplayName = trimmed
		}

		updated, err = s.users.UpdateAdminFieldsTx(ctx, tx, targetUserID, newRole, newActive, newDisplayName, now)
		if err != nil {
			return err
		}

		actorUserID, actorType := ActorFromPrincipal(actor)

		// Role change audit + cache eviction.
		if newRole != existing.GlobalRole {
			needCacheEvict = true
			if s.audit != nil {
				if err := s.audit.RecordTx(ctx, tx, AuditEntry{
					ActorUserID: actorUserID,
					ActorType:   actorType,
					Action:      AuditActionUserGlobalRoleChanged,
					TargetType:  "user",
					TargetID:    targetUserID.String(),
					Metadata: map[string]any{
						"username": existing.Username,
						"old_role": existing.GlobalRole,
						"new_role": newRole,
					},
					IPAddress: ipAddress,
				}); err != nil {
					return err
				}
			}
		}

		// Deactivation: revoke all HumanSessions + all PATs + mandatory audit log.
		if !newActive && (existing.IsActive || (patch.IsActive != nil && !*patch.IsActive)) {
			needCacheEvict = true
			if err := s.sessions.RevokeAllByUserTx(ctx, tx, targetUserID, now); err != nil {
				return err
			}
			if s.tokenRevoker != nil {
				if err := s.tokenRevoker.RevokeAllByUserTx(ctx, tx, targetUserID, now); err != nil {
					return err
				}
			}
			if existing.IsActive && s.audit != nil {
				if err := s.audit.RecordTx(ctx, tx, AuditEntry{
					ActorUserID: actorUserID,
					ActorType:   actorType,
					Action:      AuditActionUserDeactivated,
					TargetType:  "user",
					TargetID:    targetUserID.String(),
					Metadata: map[string]any{
						"username":           existing.Username,
						"previous_is_active": existing.IsActive,
					},
					IPAddress: ipAddress,
				}); err != nil {
					return err
				}
			}
		} else if newActive && !existing.IsActive {
			needCacheEvict = true
			if s.audit != nil {
				if err := s.audit.RecordTx(ctx, tx, AuditEntry{
					ActorUserID: actorUserID,
					ActorType:   actorType,
					Action:      AuditActionUserReactivated,
					TargetType:  "user",
					TargetID:    targetUserID.String(),
					Metadata: map[string]any{
						"username": existing.Username,
					},
					IPAddress: ipAddress,
				}); err != nil {
					return err
				}
			}
		}

		return nil
	})
	if err != nil {
		return store.User{}, err
	}

	if needCacheEvict && s.cache != nil {
		s.cache.DeleteByUser(targetUserID)
	}
	return updated, nil
}
