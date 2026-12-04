package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/config"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

var (
	ErrInvalidCredentials       = errors.New("invalid username or password")
	ErrAccountDisabled          = errors.New("user account is disabled")
	ErrSessionInvalid           = errors.New("session is invalid or expired")
	ErrWeakPassword             = errors.New("password must be at least 8 characters")
	ErrSelfRegistrationDisabled = errors.New("self-registration is disabled")
	ErrInvalidInput             = errors.New("invalid input")
	ErrConflict                 = errors.New("resource already exists")
)

// LoginResult is returned upon successful local credential login.
type LoginResult struct {
	User      store.User
	SessionID uuid.UUID
	RawToken  string
	CSRFToken string
	ExpiresAt time.Time
}

// Service manages local user authentication, bootstrap Admin creation, HumanSession lifecycle,
// 15-minute sliding expiration debounce, and synchronous SessionCache eviction.
type Service struct {
	pool            *pgxpool.Pool
	users           *store.UserStore
	sessions        *store.SessionStore
	settings        *store.SettingsStore
	audit           *AuditService
	cache           SessionCache
	clk             clock.Clock
	sessionTTL      time.Duration
	sessionDebounce time.Duration
}

// NewService constructs an auth.Service.
func NewService(
	pool *pgxpool.Pool,
	cache SessionCache,
	clk clock.Clock,
	sessionTTL time.Duration,
	sessionDebounce time.Duration,
) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	if sessionTTL <= 0 {
		sessionTTL = config.DefaultSessionTTL
	}
	if sessionDebounce <= 0 {
		sessionDebounce = config.DefaultSessionDebounce
	}
	if cache == nil {
		cache = NewMemorySessionCache(clk, config.DefaultSessionCacheTTL)
	}
	return &Service{
		pool:            pool,
		users:           store.NewUserStore(pool),
		sessions:        store.NewSessionStore(pool),
		settings:        store.NewSettingsStore(pool),
		audit:           NewAuditService(pool, clk),
		cache:           cache,
		clk:             clk,
		sessionTTL:      sessionTTL,
		sessionDebounce: sessionDebounce,
	}
}

// SetAuditService overrides the AuditService used by auth.Service.
func (s *Service) SetAuditService(a *AuditService) {
	if a != nil {
		s.audit = a
	}
}

// SessionCache returns the underlying SessionCache (useful for downstream services such as user deactivation).
func (s *Service) SessionCache() SessionCache {
	return s.cache
}

// BootstrapFirstAdmin idempotently creates the first Admin user if and only if zero Admin accounts exist.
func (s *Service) BootstrapFirstAdmin(ctx context.Context, cfg config.BootstrapAdminConfig) (bool, error) {
	if !cfg.Enabled() {
		return false, nil
	}

	username := strings.TrimSpace(cfg.Username)
	email := strings.TrimSpace(cfg.Email)
	if email == "" {
		email = username + "@localhost"
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		displayName = username
	}

	var created bool
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		var adminCount int64
		if err := tx.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE global_role = $1", store.RoleAdmin).Scan(&adminCount); err != nil {
			return fmt.Errorf("count admins: %w", err)
		}
		if adminCount > 0 {
			created = false
			return nil
		}

		hash, err := HashPassword(cfg.Password)
		if err != nil {
			return fmt.Errorf("hash bootstrap admin password: %w", err)
		}

		now := s.clk.Now()
		u := store.User{
			ID:           uuidv7.NewAt(now),
			Username:     username,
			Email:        email,
			DisplayName:  displayName,
			PasswordHash: hash,
			GlobalRole:   store.RoleAdmin,
			IsActive:     true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := s.users.CreateWithTx(ctx, tx, u); err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

// Login verifies Argon2id credentials and creates a revocable HumanSession.
func (s *Service) Login(ctx context.Context, identifier, password string) (*LoginResult, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" || password == "" {
		return nil, ErrInvalidCredentials
	}

	user, err := s.users.GetByUsernameOrEmail(ctx, identifier)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}

	ok, err := VerifyPassword(password, user.PasswordHash)
	if err != nil || !ok {
		return nil, ErrInvalidCredentials
	}
	if !user.IsActive {
		return nil, ErrAccountDisabled
	}

	rawToken, err := generateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate session token: %w", err)
	}
	csrfToken, err := generateOpaqueToken(32)
	if err != nil {
		return nil, fmt.Errorf("generate csrf token: %w", err)
	}

	hashBytes := sha256Sum(rawToken)
	hashHex := hex.EncodeToString(hashBytes)
	now := s.clk.Now()
	expiresAt := now.Add(s.sessionTTL)

	sess := store.UserSession{
		ID:         uuidv7.NewAt(now),
		UserID:     user.ID,
		TokenHash:  hashBytes,
		CSRFToken:  csrfToken,
		ExpiresAt:  expiresAt,
		LastSeenAt: now,
		CreatedAt:  now,
	}
	if err := s.sessions.Create(ctx, sess); err != nil {
		return nil, err
	}

	s.cache.Set(hashHex, CachedSession{
		Session: sess,
		User:    user,
	})

	return &LoginResult{
		User:      user,
		SessionID: sess.ID,
		RawToken:  rawToken,
		CSRFToken: csrfToken,
		ExpiresAt: expiresAt,
	}, nil
}

// AuthenticateSession validates an opaque HumanSession cookie token using SessionCache + PostgreSQL,
// applying the 15-minute sliding expiry debounce before writing to user_sessions.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (*Principal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, ErrSessionInvalid
	}

	now := s.clk.Now()
	hashBytes := sha256Sum(rawToken)
	hashHex := hex.EncodeToString(hashBytes)

	var entry CachedSession
	cached, ok := s.cache.Get(hashHex)
	if ok {
		if !now.Before(cached.Session.ExpiresAt) || cached.Session.RevokedAt != nil {
			s.cache.Delete(hashHex)
			return nil, ErrSessionInvalid
		}
		if !cached.User.IsActive {
			s.cache.DeleteByUser(cached.User.ID)
			return nil, ErrAccountDisabled
		}
		entry = cached
	} else {
		row, err := s.sessions.GetActiveByTokenHash(ctx, hashBytes, now)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSessionInvalid
		}
		if err != nil {
			return nil, err
		}
		if !row.User.IsActive {
			return nil, ErrAccountDisabled
		}
		entry = CachedSession{
			Session: row.Session,
			User:    row.User,
		}
		s.cache.Set(hashHex, entry)
	}

	// 15-minute sliding expiration debounce: only write to PostgreSQL once >= sessionDebounce elapsed.
	if now.Sub(entry.Session.LastSeenAt) >= s.sessionDebounce {
		newExpiresAt := now.Add(s.sessionTTL)
		if err := s.sessions.UpdateSlidingExpiry(ctx, entry.Session.ID, now, newExpiresAt); err != nil {
			return nil, err
		}
		entry.Session.LastSeenAt = now
		entry.Session.ExpiresAt = newExpiresAt
		s.cache.Set(hashHex, entry)
	}

	return &Principal{
		Type:      PrincipalHumanSession,
		User:      entry.User,
		SessionID: entry.Session.ID,
		TokenHash: hashHex,
		CSRFToken: entry.Session.CSRFToken,
	}, nil
}

// Logout revokes the session in PostgreSQL and synchronously evicts it from SessionCache.
func (s *Service) Logout(ctx context.Context, sessionID uuid.UUID, tokenHashHex string) error {
	if err := s.sessions.RevokeByID(ctx, sessionID, s.clk.Now()); err != nil {
		return err
	}
	if tokenHashHex != "" {
		s.cache.Delete(tokenHashHex)
	}
	return nil
}

// ChangePassword verifies currentPassword, updates the Argon2id hash, revokes ALL active sessions
// of userID in the same transaction, and synchronously evicts all cached sessions for userID.
func (s *Service) ChangePassword(ctx context.Context, userID uuid.UUID, currentPassword, newPassword string) error {
	if len(newPassword) < 8 {
		return ErrWeakPassword
	}

	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if !user.IsActive {
		return ErrAccountDisabled
	}

	ok, err := VerifyPassword(currentPassword, user.PasswordHash)
	if err != nil || !ok {
		return ErrInvalidCredentials
	}

	newHash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("hash new password: %w", err)
	}

	now := s.clk.Now()
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.users.UpdatePasswordHashTx(ctx, tx, userID, newHash, now); err != nil {
			return err
		}
		if err := s.sessions.RevokeAllByUserTx(ctx, tx, userID, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Synchronous cache eviction guarantees immediate invalidation of all existing cookies.
	s.cache.DeleteByUser(userID)
	return nil
}

// GetSelfRegistrationEnabled returns whether anonymous self-registration is currently enabled.
func (s *Service) GetSelfRegistrationEnabled(ctx context.Context) (bool, error) {
	return s.settings.GetBool(ctx, store.SettingSelfRegistrationEnabled, false)
}

// SetSelfRegistrationEnabled updates the self-registration toggle and records an Audit Log entry.
func (s *Service) SetSelfRegistrationEnabled(ctx context.Context, actor *Principal, enabled bool, ipAddress string) error {
	now := s.clk.Now().UTC()
	return store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.settings.SetBoolTx(ctx, tx, store.SettingSelfRegistrationEnabled, enabled, now); err != nil {
			return err
		}
		if s.audit != nil {
			actorUserID, actorType := ActorFromPrincipal(actor)
			if err := s.audit.RecordTx(ctx, tx, AuditEntry{
				ActorUserID: actorUserID,
				ActorType:   actorType,
				Action:      AuditActionSettingsUpdated,
				TargetType:  "system_setting",
				TargetID:    store.SettingSelfRegistrationEnabled,
				Metadata: map[string]any{
					"key":   store.SettingSelfRegistrationEnabled,
					"value": enabled,
				},
				IPAddress: ipAddress,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Register creates a new local Student account when self-registration is enabled.
func (s *Service) Register(ctx context.Context, username, email, displayName, password string) (store.User, error) {
	enabled, err := s.GetSelfRegistrationEnabled(ctx)
	if err != nil {
		return store.User{}, err
	}
	if !enabled {
		return store.User{}, ErrSelfRegistrationDisabled
	}

	username = strings.TrimSpace(username)
	email = strings.TrimSpace(email)
	displayName = strings.TrimSpace(displayName)
	if username == "" || email == "" {
		return store.User{}, fmt.Errorf("%w: username and email are required", ErrInvalidInput)
	}
	if len(password) < 8 {
		return store.User{}, ErrWeakPassword
	}
	if displayName == "" {
		displayName = username
	}

	hash, err := HashPassword(password)
	if err != nil {
		return store.User{}, fmt.Errorf("hash password: %w", err)
	}

	now := s.clk.Now().UTC()
	u := store.User{
		ID:           uuidv7.NewAt(now),
		Username:     username,
		Email:        email,
		DisplayName:  displayName,
		PasswordHash: hash,
		GlobalRole:   store.RoleStudent,
		IsActive:     true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.users.Insert(ctx, u); err != nil {
		if store.IsUniqueViolation(err) {
			return store.User{}, ErrConflict
		}
		return store.User{}, err
	}
	return u, nil
}

func generateOpaqueToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Sum(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}
