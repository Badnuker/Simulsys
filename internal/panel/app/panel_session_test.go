package app_test

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/auth"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

type countingSessionCache struct {
	inner        auth.SessionCache
	hits         atomic.Int64
	deleteByUser atomic.Int64
}

func (c *countingSessionCache) Get(tokenHashHex string) (auth.CachedSession, bool) {
	v, ok := c.inner.Get(tokenHashHex)
	if ok {
		c.hits.Add(1)
	}
	return v, ok
}

func (c *countingSessionCache) Set(tokenHashHex string, entry auth.CachedSession) {
	c.inner.Set(tokenHashHex, entry)
}

func (c *countingSessionCache) Delete(tokenHashHex string) {
	c.inner.Delete(tokenHashHex)
}

func (c *countingSessionCache) DeleteByUser(userID uuid.UUID) {
	c.deleteByUser.Add(1)
	c.inner.DeleteByUser(userID)
}

func TestPanel_SessionSlidingDebounce15Min_AndChangePasswordImmediateEviction(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	startTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fc := clock.NewFake(startTime)
	ctx := context.Background()

	cfg := testPanelConfig(t, tdb.DSN)
	cfg.BootstrapAdmin = bootstrapAdminConfig()
	cfg.SessionTTL = 1 * time.Hour
	cfg.SessionCacheTTL = 60 * time.Second
	cfg.SessionDebounce = 15 * time.Minute

	cacheSpy := &countingSessionCache{
		inner: auth.NewMemorySessionCache(fc, cfg.SessionCacheTTL),
	}

	p, err := app.NewPanel(cfg, app.WithClock(fc), app.WithSessionCache(cacheSpy))
	if err != nil {
		t.Fatalf("NewPanel: %v", err)
	}
	if err := p.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Shutdown(ctx)

	baseURL := "http://" + p.HTTPAddr()
	client := &http.Client{Timeout: 5 * time.Second}

	login := func(password string) (*http.Cookie, string) {
		t.Helper()
		resp := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/login", map[string]string{
			"username": "admin",
			"password": password,
		}, nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected login 200, got %d", resp.StatusCode)
		}
		sc := findCookie(resp.Cookies(), "simulsys_session")
		cc := findCookie(resp.Cookies(), "simulsys_csrf")
		if sc == nil || cc == nil {
			t.Fatalf("missing auth cookies")
		}
		return sc, cc.Value
	}

	// --- Part 1: 15-minute sliding debounce ---
	// Login at T0 = 10:00 -> initial expires_at = 11:00, last_seen_at = 10:00.
	sess1, _ := login(bootstrapAdminConfig().Password)

	// Immediate repeat request hits SessionCache within 60s TTL.
	fc.Advance(30 * time.Second)
	resp := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sess1})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /me 200 at +30s, got %d", resp.StatusCode)
	}
	if cacheSpy.hits.Load() == 0 {
		t.Fatal("expected SessionCache hit within 60s TTL")
	}

	// Advance to T0 + 14m (< 15m debounce, > 60s cache TTL so DB is queried).
	// This MUST NOT write/slide user_sessions.last_seen_at or expires_at.
	fc.Set(startTime.Add(14 * time.Minute))
	resp = doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sess1})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /me 200 at +14m, got %d", resp.StatusCode)
	}

	// Verify in PostgreSQL that last_seen_at is still T0 (zero write inside 15m window).
	var dbLastSeen, dbExpires time.Time
	if err := tdb.Pool.QueryRow(ctx, "SELECT last_seen_at, expires_at FROM user_sessions ORDER BY created_at DESC LIMIT 1").Scan(&dbLastSeen, &dbExpires); err != nil {
		t.Fatalf("query user_sessions: %v", err)
	}
	if !dbLastSeen.Equal(startTime) || !dbExpires.Equal(startTime.Add(time.Hour)) {
		t.Fatalf("expected no sliding DB write within 15m; want last_seen=%v expires=%v, got last_seen=%v expires=%v",
			startTime, startTime.Add(time.Hour), dbLastSeen, dbExpires)
	}

	// Confirm via external HTTP API: at T0 + 1h + 1s, sess1 expires because +14m did NOT extend expiry.
	fc.Set(startTime.Add(time.Hour + time.Second))
	resp = doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sess1})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected sess1 to expire at T0+1h1s (no slide at +14m), got %d", resp.StatusCode)
	}

	// Now login again at T1 and advance >= 15m (16m) -> MUST slide expires_at to T1 + 16m + 1h.
	t1 := fc.Now()
	sess2, _ := login(bootstrapAdminConfig().Password)

	fc.Set(t1.Add(16 * time.Minute))
	resp = doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sess2})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /me 200 at T1+16m, got %d", resp.StatusCode)
	}

	// Advance past original T1+1h (to T1+1h5m) -> sess2 MUST STILL BE VALID due to sliding write at +16m!
	fc.Set(t1.Add(time.Hour + 5*time.Minute))
	resp = doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sess2})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected sess2 to stay valid at T1+1h5m after sliding refresh, got %d", resp.StatusCode)
	}

	// --- Part 2: Change password synchronously evicts SessionCache & invalidates ALL sessions ---
	browserA, csrfA := login(bootstrapAdminConfig().Password)
	browserB, _ := login(bootstrapAdminConfig().Password)

	// Warm both sessions in SessionCache (within 60s TTL).
	for _, sc := range []*http.Cookie{browserA, browserB} {
		r := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sc})
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("expected warm /me 200, got %d", r.StatusCode)
		}
	}

	// Missing CSRF on change-password -> 403.
	noCSRF := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/change-password", map[string]string{
		"current_password": bootstrapAdminConfig().Password,
		"new_password":     "N3wS3curePass!",
	}, nil, []*http.Cookie{browserA})
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF_INVALID on change-password without CSRF, got %d", noCSRF.StatusCode)
	}

	// Wrong current password -> 401.
	badCur := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/change-password", map[string]string{
		"current_password": "wrong-current",
		"new_password":     "N3wS3curePass!",
	}, map[string]string{"X-CSRF-Token": csrfA}, []*http.Cookie{browserA})
	badCur.Body.Close()
	if badCur.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong current password, got %d", badCur.StatusCode)
	}

	// Valid change-password from Browser A.
	evictsBefore := cacheSpy.deleteByUser.Load()
	chgResp := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/change-password", map[string]string{
		"current_password": bootstrapAdminConfig().Password,
		"new_password":     "N3wS3curePass!",
	}, map[string]string{"X-CSRF-Token": csrfA}, []*http.Cookie{browserA})
	chgResp.Body.Close()
	if chgResp.StatusCode != http.StatusOK {
		t.Fatalf("expected change-password 200, got %d", chgResp.StatusCode)
	}
	if cacheSpy.deleteByUser.Load() <= evictsBefore {
		t.Fatal("expected synchronous SessionCache.DeleteByUser on password change")
	}

	// WITHOUT advancing clock (still within 60s SessionCache TTL), ALL existing sessions MUST immediately fail (401)!
	for name, sc := range map[string]*http.Cookie{"browserA": browserA, "browserB": browserB, "sess2": sess2} {
		r := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sc})
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected %s cookie to be invalidated immediately after password change, got %d", name, r.StatusCode)
		}
	}

	// Old password fails; new password succeeds.
	oldLogin := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": bootstrapAdminConfig().Password,
	}, nil, nil)
	oldLogin.Body.Close()
	if oldLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected login with old password to fail 401, got %d", oldLogin.StatusCode)
	}

	newSess, _ := login("N3wS3curePass!")
	meNew := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{newSess})
	meNew.Body.Close()
	if meNew.StatusCode != http.StatusOK {
		t.Fatalf("expected /me 200 with session from new password, got %d", meNew.StatusCode)
	}
}
