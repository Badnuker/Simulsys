package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func bootstrapAdminConfig() config.BootstrapAdminConfig {
	return config.BootstrapAdminConfig{
		Username:    "admin",
		Email:       "admin@simulsys.local",
		DisplayName: "System Administrator",
		Password:    "S3cureAdminPass!",
	}
}

func doJSON(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	var reqBody *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reqBody = bytes.NewReader(b)
	} else {
		reqBody = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, reqBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	return resp
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestPanel_BootstrapAdmin_IdempotentRestart_Login_CSRF_Logout_AndTrustedProxies(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()

	// First startup bootstraps the initial Admin.
	cfg1 := testPanelConfig(t, tdb.DSN)
	cfg1.BootstrapAdmin = bootstrapAdminConfig()
	p1, err := app.NewPanel(cfg1, app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel #1: %v", err)
	}
	if err := p1.Start(ctx); err != nil {
		t.Fatalf("Start #1: %v", err)
	}
	if err := p1.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown #1: %v", err)
	}

	// Second startup with identical bootstrap config MUST be idempotent (no error, no duplicate).
	cfg2 := testPanelConfig(t, tdb.DSN)
	cfg2.BootstrapAdmin = bootstrapAdminConfig()
	p2, err := app.NewPanel(cfg2, app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel #2: %v", err)
	}
	if err := p2.Start(ctx); err != nil {
		t.Fatalf("Start #2 (idempotent bootstrap): %v", err)
	}
	defer p2.Shutdown(ctx)

	baseURL := "http://" + p2.HTTPAddr()
	client := &http.Client{Timeout: 5 * time.Second}

	// Wrong password returns unified 401 envelope.
	badResp := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "wrong-password",
	}, nil, nil)
	var badEnv httpapi.ErrorEnvelope
	if err := json.NewDecoder(badResp.Body).Decode(&badEnv); err != nil {
		badResp.Body.Close()
		t.Fatalf("decode error envelope: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized || badEnv.Error.Code != httpapi.CodeUnauthorized || badEnv.RequestID == "" {
		t.Fatalf("expected 401 UNAUTHORIZED with request_id, got status=%d env=%+v", badResp.StatusCode, badEnv)
	}

	// Valid login over plain HTTP with spoofed X-Forwarded-Proto (TRUSTED_PROXIES empty -> Secure must remain false).
	loginResp := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": bootstrapAdminConfig().Password,
	}, map[string]string{
		"X-Forwarded-Proto": "https",
	}, nil)
	var loginBody struct {
		User struct {
			ID          string `json:"id"`
			Username    string `json:"username"`
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
			GlobalRole  string `json:"global_role"`
		} `json:"user"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(loginResp.Body).Decode(&loginBody); err != nil {
		loginResp.Body.Close()
		t.Fatalf("decode login body: %v", err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected login 200, got %d", loginResp.StatusCode)
	}
	if loginBody.User.Username != "admin" || loginBody.User.GlobalRole != "admin" || loginBody.CSRFToken == "" {
		t.Fatalf("unexpected login response: %+v", loginBody)
	}
	uid, err := uuid.Parse(loginBody.User.ID)
	if err != nil || uid.Version() != 7 {
		t.Fatalf("expected UUIDv7 user id, got %q (err=%v)", loginBody.User.ID, err)
	}

	sessCookie := findCookie(loginResp.Cookies(), "simulsys_session")
	csrfCookie := findCookie(loginResp.Cookies(), "simulsys_csrf")
	if sessCookie == nil || csrfCookie == nil {
		t.Fatalf("expected simulsys_session and simulsys_csrf cookies, got %+v", loginResp.Cookies())
	}
	if !sessCookie.HttpOnly || sessCookie.SameSite != http.SameSiteLaxMode || sessCookie.Path != "/" || sessCookie.Secure {
		t.Fatalf("unexpected session cookie attrs (untrusted proxy): %+v", sessCookie)
	}
	if csrfCookie.HttpOnly || csrfCookie.SameSite != http.SameSiteLaxMode || csrfCookie.Value != loginBody.CSRFToken || csrfCookie.Secure {
		t.Fatalf("unexpected csrf cookie attrs: %+v", csrfCookie)
	}

	// GET /api/v1/auth/me succeeds with session cookie (no CSRF header needed on GET).
	meResp := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sessCookie})
	meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("expected GET /api/v1/auth/me 200, got %d", meResp.StatusCode)
	}

	// Principal Isolation: Node credential prefix on /api/v1/* must be rejected with 401 PRINCIPAL_ISOLATION_VIOLATION.
	isoResp := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, map[string]string{
		"Authorization": "Bearer sim_node_secret123",
	}, nil)
	var isoEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(isoResp.Body).Decode(&isoEnv)
	isoResp.Body.Close()
	if isoResp.StatusCode != http.StatusUnauthorized || isoEnv.Error.Code != httpapi.CodePrincipalIsolation {
		t.Fatalf("expected 401 PRINCIPAL_ISOLATION_VIOLATION, got status=%d env=%+v", isoResp.StatusCode, isoEnv)
	}

	// Mutating request (POST /api/v1/auth/logout) WITHOUT CSRF token -> 403 CSRF_INVALID.
	noCSRF := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/logout", nil, nil, []*http.Cookie{sessCookie})
	var csrfEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(noCSRF.Body).Decode(&csrfEnv)
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden || csrfEnv.Error.Code != httpapi.CodeCSRFInvalid {
		t.Fatalf("expected 403 CSRF_INVALID without X-CSRF-Token, got status=%d env=%+v", noCSRF.StatusCode, csrfEnv)
	}

	// Logout WITH valid CSRF token succeeds and immediately invalidates the old cookie.
	logoutResp := doJSON(t, client, http.MethodPost, baseURL+"/api/v1/auth/logout", nil, map[string]string{
		"X-CSRF-Token": loginBody.CSRFToken,
	}, []*http.Cookie{sessCookie})
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK && logoutResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected logout 200/204, got %d", logoutResp.StatusCode)
	}

	afterLogout := doJSON(t, client, http.MethodGet, baseURL+"/api/v1/auth/me", nil, nil, []*http.Cookie{sessCookie})
	afterLogout.Body.Close()
	if afterLogout.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old cookie to fail with 401 immediately after logout, got %d", afterLogout.StatusCode)
	}

	// Verify TRUSTED_PROXIES honors X-Forwarded-Proto: https to mark cookies Secure=true.
	if err := p2.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown p2: %v", err)
	}
	cfg3 := testPanelConfig(t, tdb.DSN)
	cfg3.TrustedProxies = []string{"127.0.0.1/32"}
	p3, err := app.NewPanel(cfg3, app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel p3: %v", err)
	}
	if err := p3.Start(ctx); err != nil {
		t.Fatalf("Start p3: %v", err)
	}
	defer p3.Shutdown(ctx)

	proxiedLogin := doJSON(t, client, http.MethodPost, "http://"+p3.HTTPAddr()+"/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": bootstrapAdminConfig().Password,
	}, map[string]string{
		"X-Forwarded-Proto": "https",
	}, nil)
	proxiedLogin.Body.Close()
	if proxiedLogin.StatusCode != http.StatusOK {
		t.Fatalf("expected proxied login 200, got %d", proxiedLogin.StatusCode)
	}
	pSess := findCookie(proxiedLogin.Cookies(), "simulsys_session")
	pCSRF := findCookie(proxiedLogin.Cookies(), "simulsys_csrf")
	if pSess == nil || !pSess.Secure || pCSRF == nil || !pCSRF.Secure {
		t.Fatalf("expected Secure=true cookies when behind TRUSTED_PROXIES with X-Forwarded-Proto: https, got sess=%+v csrf=%+v", pSess, pCSRF)
	}
}
