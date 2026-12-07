package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

func TestPanel_AuthConfig_PublicAndLiveToggle(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	// 1. Public unauthenticated GET /api/v1/auth/config defaults to false.
	resp := h.RawRequest(t, http.MethodGet, "/api/v1/auth/config", nil, nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/v1/auth/config status = %d, want 200 (body=%s)", resp.StatusCode, string(body))
	}
	var cfgResp struct {
		SelfRegistrationEnabled bool `json:"self_registration_enabled"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cfgResp); err != nil {
		t.Fatalf("decode auth config: %v", err)
	}
	if cfgResp.SelfRegistrationEnabled {
		t.Fatalf("expected self_registration_enabled=false by default")
	}

	// 2. Admin enables self-registration -> public config reflects it immediately.
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	patchResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/settings", map[string]any{
		"self_registration_enabled": true,
	})
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /api/v1/admin/settings status = %d, want 200", patchResp.StatusCode)
	}

	resp2 := h.RawRequest(t, http.MethodGet, "/api/v1/auth/config", nil, nil, nil)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/config after toggle status = %d, want 200", resp2.StatusCode)
	}
	if err := json.NewDecoder(resp2.Body).Decode(&cfgResp); err != nil {
		t.Fatalf("decode auth config after toggle: %v", err)
	}
	if !cfgResp.SelfRegistrationEnabled {
		t.Fatalf("expected self_registration_enabled=true after admin toggle")
	}
}

func TestPanel_WebUI_SPAFallbackAndStrictReserved404Boundary(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	// 1. SPA routes (root and client-side paths) return HTML 200 without authentication.
	for _, path := range []string{"/", "/login", "/register", "/profile", "/problems/123"} {
		resp := h.RawRequest(t, http.MethodGet, path, nil, nil, nil)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%q)", path, resp.StatusCode, string(body))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html*", path, ct)
		}
		if !strings.Contains(string(body), "Simulsys") {
			t.Fatalf("GET %s body missing Simulsys marker: %q", path, string(body))
		}
	}

	// 2. Unknown /api/*, /data/*, /plugin-assets/* MUST return strict JSON 404 (never HTML).
	reservedCases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api"},
		{http.MethodGet, "/api/"},
		{http.MethodGet, "/api/v1/nonexistent-endpoint"},
		{http.MethodPost, "/api/v1/nonexistent-endpoint"},
		{http.MethodGet, "/data"},
		{http.MethodGet, "/data/"},
		{http.MethodGet, "/data/v1/nonexistent-blob"},
		{http.MethodGet, "/plugin-assets"},
		{http.MethodGet, "/plugin-assets/"},
		{http.MethodGet, "/plugin-assets/plugin.oi_coding/1.0.0/missing.js"},
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/metrics"},
	}
	for _, tc := range reservedCases {
		resp := h.RawRequest(t, tc.method, tc.path, nil, nil, nil)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404 (body=%q)", tc.method, tc.path, resp.StatusCode, string(body))
		}
		ct := resp.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "text/html") || !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s %s Content-Type = %q, want application/json* (never HTML)", tc.method, tc.path, ct)
		}
		var env httpapi.ErrorEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("%s %s invalid ErrorEnvelope JSON: %v (body=%q)", tc.method, tc.path, err, string(body))
		}
		if env.Error.Code != httpapi.CodeNotFound {
			t.Fatalf("%s %s error.code = %q, want %q", tc.method, tc.path, env.Error.Code, httpapi.CodeNotFound)
		}
		if env.RequestID == "" {
			t.Fatalf("%s %s missing request_id in error envelope", tc.method, tc.path)
		}
	}

	// 3. Existing API route invoked with wrong method still returns 405 Method Not Allowed (not shadowed by SPA).
	wrongMethodResp := h.RawRequest(t, http.MethodGet, "/api/v1/auth/login", nil, nil, nil)
	wrongMethodResp.Body.Close()
	if wrongMethodResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v1/auth/login status = %d, want 405", wrongMethodResp.StatusCode)
	}
}
