package ops

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNodeOpsHandler_MetricsBearerAuthAndUnauthenticatedProbes(t *testing.T) {
	h := NewHandler(ReadinessDeps{
		IsStreamConnected: func() bool { return true },
		IsDraining:        func() bool { return false },
		WorkDir:           t.TempDir(),
		MinFreeDiskBytes:  1,
		FreeDiskFn:        func(string) (uint64, error) { return 1024 * 1024, nil },
		OpsBearerToken:    "node-ops-secret-456",
		MetricsHandler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("simulsys_node_test 1\n"))
		}),
	})

	// /healthz and /readyz stay unauthenticated.
	for _, path := range []string{"/healthz", "/readyz"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s without token expected 200, got %d", path, rr.Code)
		}
	}

	// /metrics without token -> 401.
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics without token expected 401, got %d", rr.Code)
	}

	// /metrics with wrong token -> 401.
	reqBad := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, reqBad)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("GET /metrics with wrong token expected 401, got %d", rr.Code)
	}

	// /metrics with valid token -> 200.
	reqOK := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reqOK.Header.Set("Authorization", "Bearer node-ops-secret-456")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, reqOK)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /metrics with valid token expected 200, got %d", rr.Code)
	}
	if rr.Body.String() != "simulsys_node_test 1\n" {
		t.Fatalf("unexpected /metrics body: %q", rr.Body.String())
	}
}
