package auth

import (
	"context"
	"sync"
	"time"

	"simulsys/internal/shared/clock"
)

// BackoffRateLimitConfig tunes exponential backoff login rate limiting.
type BackoffRateLimitConfig struct {
	MaxAttempts int           // Number of attempts allowed before backoff engages.
	Window      time.Duration // Inactivity window after which per-key state resets.
	BaseBackoff time.Duration // Initial backoff duration on first violation.
	MaxBackoff  time.Duration // Upper bound on exponential backoff duration.
}

// DefaultBackoffRateLimitConfig returns production defaults for login brute-force protection.
func DefaultBackoffRateLimitConfig() BackoffRateLimitConfig {
	return BackoffRateLimitConfig{
		MaxAttempts: 5,
		Window:      15 * time.Minute,
		BaseBackoff: 5 * time.Second,
		MaxBackoff:  15 * time.Minute,
	}
}

type rateLimitState struct {
	attempts     int
	violations   int
	blockedUntil time.Time
	lastSeen     time.Time
}

// MemoryBackoffRateLimiter is an in-process exponential-backoff RateLimiter using an injected Clock (ADR-0009).
type MemoryBackoffRateLimiter struct {
	mu      sync.Mutex
	clk     clock.Clock
	cfg     BackoffRateLimitConfig
	entries map[string]*rateLimitState
}

func NewMemoryBackoffRateLimiter(clk clock.Clock, cfg BackoffRateLimitConfig) *MemoryBackoffRateLimiter {
	if clk == nil {
		clk = clock.NewReal()
	}
	defaults := DefaultBackoffRateLimitConfig()
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaults.MaxAttempts
	}
	if cfg.Window <= 0 {
		cfg.Window = defaults.Window
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = defaults.BaseBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = defaults.MaxBackoff
	}
	if cfg.MaxBackoff < cfg.BaseBackoff {
		cfg.MaxBackoff = cfg.BaseBackoff
	}
	return &MemoryBackoffRateLimiter{
		clk:     clk,
		cfg:     cfg,
		entries: make(map[string]*rateLimitState),
	}
}

// Allow checks whether key may proceed, applying exponential backoff once MaxAttempts is exceeded.
func (l *MemoryBackoffRateLimiter) Allow(_ context.Context, key string) (bool, time.Duration, error) {
	now := l.clk.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	st, ok := l.entries[key]
	if ok && (st.blockedUntil.IsZero() || !now.Before(st.blockedUntil)) && now.Sub(st.lastSeen) >= l.cfg.Window {
		delete(l.entries, key)
		ok = false
	}

	if !ok {
		l.entries[key] = &rateLimitState{
			attempts: 1,
			lastSeen: now,
		}
		return true, 0, nil
	}

	// Currently inside an active backoff period.
	if !st.blockedUntil.IsZero() && now.Before(st.blockedUntil) {
		return false, st.blockedUntil.Sub(now), nil
	}

	// Previous backoff period just expired: allow one probe attempt.
	// If it succeeds, caller calls Reset(key); if it fails, the next attempt escalates backoff.
	if !st.blockedUntil.IsZero() && !now.Before(st.blockedUntil) {
		st.blockedUntil = time.Time{}
		st.attempts = l.cfg.MaxAttempts
		st.lastSeen = now
		return true, 0, nil
	}

	// Exceeded MaxAttempts -> engage / double exponential backoff.
	if st.attempts >= l.cfg.MaxAttempts {
		st.violations++
		backoff := l.computeBackoff(st.violations)
		st.blockedUntil = now.Add(backoff)
		st.lastSeen = now
		return false, backoff, nil
	}

	st.attempts++
	st.lastSeen = now
	return true, 0, nil
}

// Reset clears accumulated failures and backoff state for key (e.g., on successful login).
func (l *MemoryBackoffRateLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *MemoryBackoffRateLimiter) computeBackoff(violations int) time.Duration {
	if violations <= 1 {
		return l.cfg.BaseBackoff
	}
	shift := violations - 1
	if shift > 16 {
		shift = 16
	}
	d := l.cfg.BaseBackoff * (1 << shift)
	if d <= 0 || d > l.cfg.MaxBackoff {
		return l.cfg.MaxBackoff
	}
	return d
}
