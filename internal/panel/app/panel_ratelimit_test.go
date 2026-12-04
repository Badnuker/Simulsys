package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

func TestPanel_LoginRateLimiter_ExponentialBackoff_AndRecoveryOnSuccess(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	attemptLogin := func(password string) (*http.Response, httpapi.ErrorEnvelope) {
		t.Helper()
		resp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"username": h.AdminUsername,
			"password": password,
		}, nil, nil)
		var env httpapi.ErrorEnvelope
		if resp.StatusCode >= 400 {
			_ = json.NewDecoder(resp.Body).Decode(&env)
		}
		return resp, env
	}

	// Default MaxAttempts = 5: first 5 wrong passwords return 401 UNAUTHORIZED.
	for i := 1; i <= 5; i++ {
		resp, env := attemptLogin("wrong-pass")
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || env.Error.Code != httpapi.CodeUnauthorized {
			t.Fatalf("attempt %d: expected 401 UNAUTHORIZED, got status=%d env=%+v", i, resp.StatusCode, env)
		}
	}

	// 6th attempt triggers 429 RATE_LIMITED with Retry-After: 5 (BaseBackoff = 5s).
	resp6, env6 := attemptLogin("wrong-pass")
	retryAfter1, _ := strconv.Atoi(resp6.Header.Get("Retry-After"))
	resp6.Body.Close()
	if resp6.StatusCode != http.StatusTooManyRequests || env6.Error.Code != httpapi.CodeRateLimited || retryAfter1 != 5 {
		t.Fatalf("attempt 6: expected 429 RATE_LIMITED Retry-After=5, got status=%d retry=%d env=%+v", resp6.StatusCode, retryAfter1, env6)
	}

	// Advancing only 2s -> still blocked with Retry-After: 3.
	h.Clock.Advance(2 * time.Second)
	respMid, envMid := attemptLogin("wrong-pass")
	retryMid, _ := strconv.Atoi(respMid.Header.Get("Retry-After"))
	respMid.Body.Close()
	if respMid.StatusCode != http.StatusTooManyRequests || envMid.Error.Code != httpapi.CodeRateLimited || retryMid != 3 {
		t.Fatalf("at +2s: expected 429 Retry-After=3, got status=%d retry=%d env=%+v", respMid.StatusCode, retryMid, envMid)
	}

	// Advance remaining 3s (total +5s): 1 probe attempt is allowed, fails -> next immediate attempt doubles backoff to 10s!
	h.Clock.Advance(3 * time.Second)
	probeResp, _ := attemptLogin("still-wrong")
	probeResp.Body.Close()
	if probeResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on probe attempt after backoff expired, got %d", probeResp.StatusCode)
	}

	respEsc, envEsc := attemptLogin("still-wrong")
	retryAfter2, _ := strconv.Atoi(respEsc.Header.Get("Retry-After"))
	respEsc.Body.Close()
	if respEsc.StatusCode != http.StatusTooManyRequests || envEsc.Error.Code != httpapi.CodeRateLimited || retryAfter2 != 10 {
		t.Fatalf("expected doubled exponential backoff Retry-After=10, got status=%d retry=%d env=%+v", respEsc.StatusCode, retryAfter2, envEsc)
	}

	// Advance 10s and supply correct password -> 200 OK and resets backoff state.
	h.Clock.Advance(10 * time.Second)
	okResp, _ := attemptLogin(h.AdminPassword)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK after backoff elapsed with valid password, got %d", okResp.StatusCode)
	}

	// Subsequent single failed attempt should NOT immediately 429 because Reset cleared state.
	freshFail, _ := attemptLogin("wrong-again")
	freshFail.Body.Close()
	if freshFail.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 (not 429) after rate limiter reset on successful login, got %d", freshFail.StatusCode)
	}
}

type denyAllRateLimiter struct {
	retryAfter time.Duration
}

func (d denyAllRateLimiter) Allow(context.Context, string) (bool, time.Duration, error) {
	return false, d.retryAfter, nil
}

func TestPanel_CustomInjectedRateLimiterInterface(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(
		app.WithRateLimiter(denyAllRateLimiter{retryAfter: 42 * time.Second}),
	))
	var _ auth.RateLimiter = denyAllRateLimiter{}

	resp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": h.AdminUsername,
		"password": h.AdminPassword,
	}, nil, nil)
	var env httpapi.ErrorEnvelope
	_ = json.NewDecoder(resp.Body).Decode(&env)
	retryHeader := resp.Header.Get("Retry-After")
	resp.Body.Close()

	if resp.StatusCode != http.StatusTooManyRequests || env.Error.Code != httpapi.CodeRateLimited || retryHeader != "42" {
		t.Fatalf("expected 429 RATE_LIMITED Retry-After=42 from injected RateLimiter, got status=%d retry=%q env=%+v", resp.StatusCode, retryHeader, env)
	}
}
