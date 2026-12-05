package httpapi

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// ReadyChecker verifies a single dependency required for Panel readiness.
type ReadyChecker interface {
	Name() string
	Check(ctx context.Context) error
}

// ReadyCheckFunc adapts a function into a ReadyChecker.
type ReadyCheckFunc struct {
	CheckName string
	Fn        func(ctx context.Context) error
}

func (f ReadyCheckFunc) Name() string                      { return f.CheckName }
func (f ReadyCheckFunc) Check(ctx context.Context) error   { return f.Fn(ctx) }

// OpsHandler serves the local-only ops listener (default 127.0.0.1:2079): /healthz and /readyz.
// Note (ADR-0010 deferral): Prometheus /metrics export on the ops listener is explicitly
// deferred to Slice 4 per .scratch/slice-1-2-core-loop/spec.md:327.
type OpsHandler struct {
	mu       sync.RWMutex
	checkers []ReadyChecker
	mux      *http.ServeMux
}

// NewOpsHandler constructs an OpsHandler with initial ReadyCheckers.
func NewOpsHandler(checkers ...ReadyChecker) *OpsHandler {
	h := &OpsHandler{
		checkers: append([]ReadyChecker(nil), checkers...),
		mux:      http.NewServeMux(),
	}
	h.mux.HandleFunc("GET /healthz", h.handleHealthz)
	h.mux.HandleFunc("GET /readyz", h.handleReadyz)
	return h
}

// RegisterReadyChecker adds a ReadyChecker dynamically (used by downstream modules like BlobStore).
func (h *OpsHandler) RegisterReadyChecker(c ReadyChecker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checkers = append(h.checkers, c)
}

func (h *OpsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *OpsHandler) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}

func (h *OpsHandler) handleReadyz(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	checkers := append([]ReadyChecker(nil), h.checkers...)
	h.mu.RUnlock()

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	checks := make(map[string]string, len(checkers))
	ready := true
	for _, c := range checkers {
		if err := c.Check(ctx); err != nil {
			ready = false
			checks[c.Name()] = "fail: " + err.Error()
		} else {
			checks[c.Name()] = "ok"
		}
	}

	if !ready {
		WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"code":   CodeNotReady,
			"checks": checks,
		})
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"checks": checks,
	})
}
