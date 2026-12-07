package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpsHandler_MetricsBearerAuthAndUnauthenticatedProbes(t *testing.T) {
	h := NewOpsHandler()
	h.SetMetricsHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("simulsys_test_metric 1\n"))
	}), "secret-ops-token-123")

	// /healthz and /readyz remain unauthenticated even when SIMULSYS_OPS_BEARER_TOKEN is set.
	for _, path := range []string{"/healthz", "/readyz"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s without token expected 200, got %d", path, rr.Code)
		}
	}

	// /metrics without Authorization -> 401.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics without token expected 401, got %d", rr.Code)
	}

	// /metrics with wrong token -> 401.
	reqWrong := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqWrong.Header.Set("Authorization", "Bearer wrong-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, reqWrong)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics with wrong token expected 401, got %d", rr.Code)
	}

	// /metrics with valid token -> 200.
	reqOK := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqOK.Header.Set("Authorization", "Bearer secret-ops-token-123")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, reqOK)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /metrics with valid token expected 200, got %d", rr.Code)
	}
	if rr.Body.String() != "simulsys_test_metric 1\n" {
		t.Fatalf("unexpected /metrics body: %q", rr.Body.String())
	}
}
