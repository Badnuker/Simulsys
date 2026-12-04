package testkit_test

import (
	"errors"
	"net/http"
	"testing"

	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func TestPanelHarness_EndToEndReusableBase(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	// Ops probes work out of the box.
	resp := h.OpsGET(t, "/readyz")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /readyz 200, got %d", resp.StatusCode)
	}

	// StartSecondPanel fails fast with ErrAdvisoryLockHeld.
	_, err := h.StartSecondPanel()
	if !errors.Is(err, store.ErrAdvisoryLockHeld) {
		t.Fatalf("expected ErrAdvisoryLockHeld, got %v", err)
	}

	// Login with bootstrapped admin and call authenticated APIs via CookieClient.
	adminClient := h.Login(t, h.AdminUsername, h.AdminPassword)
	meResp := adminClient.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("expected /me 200, got %d", meResp.StatusCode)
	}

	// RestartPanel preserves database state and releases/reacquires lock cleanly.
	h.RestartPanel(t)

	// Existing session still works after Panel restart (backed by PostgreSQL!).
	meAfterRestart := adminClient.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	meAfterRestart.Body.Close()
	if meAfterRestart.StatusCode != http.StatusOK {
		t.Fatalf("expected session to survive Panel restart, got %d", meAfterRestart.StatusCode)
	}

	// Mutating request via CookieClient automatically includes CSRF token.
	logoutResp := adminClient.DoJSON(t, http.MethodPost, "/api/v1/auth/logout", nil)
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected logout 200, got %d", logoutResp.StatusCode)
	}
}
