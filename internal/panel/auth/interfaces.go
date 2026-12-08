package auth

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
)

// PrincipalType strictly partitions the three authentication principal classes (ADR-0007).
type PrincipalType string

const (
	PrincipalHumanSession     PrincipalType = "human_session"
	PrincipalPersonalAPIToken PrincipalType = "api_token"
	PrincipalNode             PrincipalType = "node"
)

// Principal represents the authenticated caller attached to a request context.
type Principal struct {
	Type        PrincipalType
	User        store.User
	SessionID   uuid.UUID
	TokenHash   string // hex-encoded SHA-256 of session token (for logout eviction)
	CSRFToken   string
	TokenID     uuid.UUID // populated for PersonalAPIToken
	TokenScopes []string  // populated for PersonalAPIToken
	NodeID      uuid.UUID // populated for NodePrincipal
	NodeName    string    // populated for NodePrincipal
}

// AllowsScope enforces coarse PAT scope narrowing via the canonical rbac implication matrix.
// HumanSession principals pass; NodePrincipal and unknown principal classes fail closed.
func (p *Principal) AllowsScope(required string) bool {
	if p == nil {
		return false
	}
	switch p.Type {
	case PrincipalHumanSession:
		return true
	case PrincipalPersonalAPIToken:
		return rbac.AllowsScope(p.TokenScopes, required)
	default:
		return false
	}
}

// AllowsAnyScope reports whether p satisfies at least one required PAT scope (HumanSession always passes).
func (p *Principal) AllowsAnyScope(required ...string) bool {
	if p == nil {
		return false
	}
	switch p.Type {
	case PrincipalHumanSession:
		return true
	case PrincipalPersonalAPIToken:
		return rbac.AllowsAnyScope(p.TokenScopes, required...)
	default:
		return false
	}
}

type principalKey struct{}

func ContextWithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	return p, ok && p != nil
}

// TokenAuthenticator is an extension seam for PersonalAPIToken (PAT) authentication (Ticket 02).
type TokenAuthenticator interface {
	AuthenticatePAT(ctx context.Context, rawToken string) (*Principal, error)
}

// NodeAuthenticator is an extension seam for Judge Node machine credential authentication (Ticket 04).
type NodeAuthenticator interface {
	AuthenticateNode(ctx context.Context, rawCredential string) (*Principal, error)
}

// CachedSession holds an active session snapshot in SessionCache.
type CachedSession struct {
	Session store.UserSession
	User    store.User
}

// SessionCache isolates short-TTL HumanSession read caching behind a clean interface (ADR-0009).
type SessionCache interface {
	Get(tokenHashHex string) (CachedSession, bool)
	Set(tokenHashHex string, entry CachedSession)
	Delete(tokenHashHex string)
	DeleteByUser(userID uuid.UUID)
}

type memoryCacheItem struct {
	entry     CachedSession
	expiresAt time.Time
}

// MemorySessionCache is the single-active in-process SessionCache implementation using an injected Clock.
type MemorySessionCache struct {
	mu       sync.RWMutex
	clk      clock.Clock
	ttl      time.Duration
	byToken  map[string]memoryCacheItem
	byUserID map[uuid.UUID]map[string]struct{}
}

func NewMemorySessionCache(clk clock.Clock, ttl time.Duration) *MemorySessionCache {
	if clk == nil {
		clk = clock.NewReal()
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &MemorySessionCache{
		clk:      clk,
		ttl:      ttl,
		byToken:  make(map[string]memoryCacheItem),
		byUserID: make(map[uuid.UUID]map[string]struct{}),
	}
}

func (c *MemorySessionCache) Get(tokenHashHex string) (CachedSession, bool) {
	now := c.clk.Now()
	c.mu.RLock()
	item, ok := c.byToken[tokenHashHex]
	c.mu.RUnlock()
	if !ok {
		return CachedSession{}, false
	}
	if !now.Before(item.expiresAt) {
		c.Delete(tokenHashHex)
		return CachedSession{}, false
	}
	return item.entry, true
}

func (c *MemorySessionCache) Set(tokenHashHex string, entry CachedSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byToken[tokenHashHex] = memoryCacheItem{
		entry:     entry,
		expiresAt: c.clk.Now().Add(c.ttl),
	}
	tokens := c.byUserID[entry.User.ID]
	if tokens == nil {
		tokens = make(map[string]struct{})
		c.byUserID[entry.User.ID] = tokens
	}
	tokens[tokenHashHex] = struct{}{}
}

func (c *MemorySessionCache) Delete(tokenHashHex string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.byToken[tokenHashHex]
	if !ok {
		return
	}
	delete(c.byToken, tokenHashHex)
	if tokens := c.byUserID[item.entry.User.ID]; tokens != nil {
		delete(tokens, tokenHashHex)
		if len(tokens) == 0 {
			delete(c.byUserID, item.entry.User.ID)
		}
	}
}

func (c *MemorySessionCache) DeleteByUser(userID uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tokens := c.byUserID[userID]
	for tok := range tokens {
		delete(c.byToken, tok)
	}
	delete(c.byUserID, userID)
}

// RateLimiter isolates rate limiting behind a clean interface (ADR-0009; expanded in Ticket 02).
type RateLimiter interface {
	Allow(ctx context.Context, key string) (allowed bool, retryAfter time.Duration, err error)
}

// RateLimiterResetter is an optional extension allowing callers (e.g., successful login) to clear backoff state.
type RateLimiterResetter interface {
	Reset(key string)
}

// NoopRateLimiter always allows requests.
type NoopRateLimiter struct{}

func (NoopRateLimiter) Allow(context.Context, string) (bool, time.Duration, error) {
	return true, 0, nil
}

// EvaluationEventTopic returns the canonical EventBroker topic name for an Evaluation's live stream.
func EvaluationEventTopic(evaluationID uuid.UUID) string {
	return "evaluation:" + evaluationID.String()
}

// EventBroker isolates live event fan-out behind a clean interface (ADR-0009).
type EventBroker interface {
	Publish(topic string, payload []byte)
	Subscribe(topic string) (ch <-chan []byte, unsubscribe func())
}

// MemoryEventBroker is an in-process non-blocking pub/sub EventBroker.
type MemoryEventBroker struct {
	mu   sync.RWMutex
	subs map[string]map[chan []byte]struct{}
}

func NewMemoryEventBroker() *MemoryEventBroker {
	return &MemoryEventBroker{
		subs: make(map[string]map[chan []byte]struct{}),
	}
}

func (b *MemoryEventBroker) Publish(topic string, payload []byte) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs[topic] {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (b *MemoryEventBroker) Subscribe(topic string) (<-chan []byte, func()) {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	if b.subs[topic] == nil {
		b.subs[topic] = make(map[chan []byte]struct{})
	}
	b.subs[topic][ch] = struct{}{}
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if subs := b.subs[topic]; subs != nil {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(b.subs, topic)
			}
		}
		close(ch)
	}
}
