package ops

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ReadinessDeps provides live checks for Judge Node's /readyz probe and /metrics endpoint.
type ReadinessDeps struct {
	IsStreamConnected func() bool
	IsDraining        func() bool
	SidecarHealthy    func() bool // Optional: set when Tier 1 go-judge sidecar is enabled.
	WorkDir           string
	ExtraReadDirs     []string
	MinFreeDiskBytes  uint64
	FreeDiskFn        func(dir string) (uint64, error)
	MetricsHandler    http.Handler
	OpsBearerToken    string
}

// Handler serves Judge Node's local-only ops listener (default 127.0.0.1:2080): /healthz, /readyz, and /metrics.
type Handler struct {
	deps        ReadinessDeps
	bearerToken string
	mux         *http.ServeMux
}

func NewHandler(deps ReadinessDeps) *Handler {
	if deps.FreeDiskFn == nil {
		deps.FreeDiskFn = FreeDiskBytes
	}
	h := &Handler{
		deps:        deps,
		bearerToken: strings.TrimSpace(deps.OpsBearerToken),
		mux:         http.NewServeMux(),
	}
	h.mux.HandleFunc("GET /healthz", h.handleHealthz)
	h.mux.HandleFunc("GET /readyz", h.handleReadyz)
	h.mux.HandleFunc("GET /metrics", h.handleMetrics)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

func (h *Handler) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}

func (h *Handler) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	checks := make(map[string]string, 4)
	ready := true

	// 1. Control plane stream connectivity.
	if h.deps.IsStreamConnected == nil || !h.deps.IsStreamConnected() {
		ready = false
		checks["control_stream"] = "fail: disconnected from panel"
	} else {
		checks["control_stream"] = "ok"
	}

	// 2. Draining status.
	if h.deps.IsDraining != nil && h.deps.IsDraining() {
		ready = false
		checks["draining"] = "fail: node is draining"
	} else {
		checks["draining"] = "ok"
	}

	// 3. Local directories accessibility.
	if err := checkLocalDirs(h.deps.WorkDir, h.deps.ExtraReadDirs); err != nil {
		ready = false
		checks["local_dirs"] = "fail: " + err.Error()
	} else {
		checks["local_dirs"] = "ok"
	}

	// 4. Disk free space threshold.
	if err := checkDiskSpace(h.deps.WorkDir, h.deps.MinFreeDiskBytes, h.deps.FreeDiskFn); err != nil {
		ready = false
		checks["disk_space"] = "fail: " + err.Error()
	} else {
		checks["disk_space"] = "ok"
	}

	// 5. Optional Tier 1 go-judge sidecar health (only enforced when configured).
	if h.deps.SidecarHealthy != nil {
		if !h.deps.SidecarHealthy() {
			ready = false
			checks["sidecar"] = "fail: go-judge sidecar unhealthy"
		} else {
			checks["sidecar"] = "ok"
		}
	}

	if !ready {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"code":   "NOT_READY",
			"checks": checks,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"checks": checks,
	})
}

func (h *Handler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if h.bearerToken != "" {
		got, ok := extractBearerToken(r)
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(h.bearerToken)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{
					"code":    "UNAUTHORIZED",
					"message": "valid ops bearer token required",
				},
			})
			return
		}
	}
	if h.deps.MetricsHandler == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{
				"code":    "NOT_FOUND",
				"message": "metrics endpoint not configured",
			},
		})
		return
	}
	h.deps.MetricsHandler.ServeHTTP(w, r)
}

func extractBearerToken(r *http.Request) (string, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if hdr == "" {
		return "", false
	}
	parts := strings.SplitN(hdr, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

func checkLocalDirs(workDir string, extraReadDirs []string) error {
	if strings.TrimSpace(workDir) == "" {
		return errors.New("work_dir is empty")
	}
	info, err := os.Stat(workDir)
	if err != nil {
		return fmt.Errorf("work_dir inaccessible: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("work_dir %q is not a directory", workDir)
	}
	probeFile := filepath.Join(workDir, ".readyz_probe")
	f, err := os.CreateTemp(workDir, ".readyz_probe_*")
	if err != nil {
		return fmt.Errorf("work_dir not writable: %w", err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	_ = probeFile

	for _, d := range extraReadDirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		di, err := os.Stat(d)
		if err != nil {
			return fmt.Errorf("dir %q inaccessible: %w", d, err)
		}
		if !di.IsDir() {
			return fmt.Errorf("dir %q is not a directory", d)
		}
	}
	return nil
}

func checkDiskSpace(dir string, minFree uint64, fn func(string) (uint64, error)) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("work_dir is empty")
	}
	freeBytes, err := fn(dir)
	if err != nil {
		return err
	}
	if minFree > 0 && freeBytes < minFree {
		return fmt.Errorf("free disk %d bytes below minimum %d bytes", freeBytes, minFree)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

var _ = context.Background
