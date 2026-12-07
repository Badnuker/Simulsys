package webui_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/webui"
)

func TestHandler_ServesStaticAssetsAndSPAFallback(t *testing.T) {
	assets := fstest.MapFS{
		"index.html": {
			Data: []byte("<!doctype html><html><head><title>Simulsys</title></head><body><div id=\"root\"></div></body></html>"),
		},
		"assets/app-abc123.js": {
			Data: []byte("console.log('simulsys');"),
		},
		"assets/app-abc123.css": {
			Data: []byte("body { font-size: 15px; }"),
		},
		"placeholder.txt": {
			Data: []byte("placeholder"),
		},
	}

	h := webui.NewHandler(assets)

	t.Run("root serves index.html with no-cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("GET / Content-Type = %q, want text/html*", ct)
		}
		if !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("GET / body missing SPA root mount: %q", rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
			t.Fatalf("GET / Cache-Control = %q, want no-cache", cc)
		}
	})

	t.Run("SPA route falls back to index.html", func(t *testing.T) {
		for _, path := range []string{"/login", "/register", "/profile", "/problems/12345/report"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Fatalf("GET %s Content-Type = %q, want text/html*", path, ct)
			}
		}
	})

	t.Run("hashed static asset serves with accurate MIME and immutable cache", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/app-abc123.js status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("Content-Type = %q, want javascript", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("Cache-Control = %q, want immutable", cc)
		}
		if !strings.Contains(rec.Body.String(), "simulsys") {
			t.Fatalf("unexpected JS body: %q", rec.Body.String())
		}
	})

	t.Run("HEAD on SPA route succeeds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, "/profile", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD /profile status = %d, want 200", rec.Code)
		}
	})

	t.Run("POST on non-reserved route returns 405 not HTML", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/profile", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST /profile status = %d, want 405", rec.Code)
		}
	})

	t.Run("reserved prefixes always return JSON 404 never HTML", func(t *testing.T) {
		reserved := []string{
			"/api",
			"/api/",
			"/api/v1/does-not-exist",
			"/data",
			"/data/",
			"/data/v1/missing",
			"/plugin-assets",
			"/plugin-assets/",
			"/plugin-assets/plugin.oi_coding/1.0.0/missing.js",
			"/healthz",
			"/readyz",
			"/metrics",
		}
		for _, path := range reserved {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("GET %s Content-Type = %q, want application/json*", path, ct)
			}
			var env httpapi.ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("GET %s invalid JSON error envelope: %v (body=%q)", path, err, rec.Body.String())
			}
			if env.Error.Code != httpapi.CodeNotFound {
				t.Fatalf("GET %s error.code = %q, want %q", path, env.Error.Code, httpapi.CodeNotFound)
			}
		}
	})

	t.Run("placeholder file is not served directly as static asset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/placeholder.txt", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("GET /placeholder.txt should fall back to index.html, got status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
		}
	})
}

func TestHandler_FallbackPlaceholderWhenDistHasNoIndexHTML(t *testing.T) {
	emptyDist := fstest.MapFS{
		"placeholder.txt": {Data: []byte("no vite build")},
	}
	h := webui.NewHandlerWithFallback(emptyDist)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html*", ct)
	}
	if !strings.Contains(rec.Body.String(), "Simulsys") {
		t.Fatalf("fallback HTML missing Simulsys title/copy: %q", rec.Body.String())
	}
}
