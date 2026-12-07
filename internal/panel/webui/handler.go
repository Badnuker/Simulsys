package webui

import (
	"bytes"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"simulsys/internal/panel/httpapi"
)

const placeholderFileName = "placeholder.txt"

// Handler serves embedded Web SPA static assets with client-side route fallback
// while enforcing a strict JSON 404 boundary on reserved backend prefixes.
type Handler struct {
	assets    fs.FS
	indexHTML []byte
	modTime   time.Time
}

// NewEmbeddedHandler constructs a Handler backed by the go:embed SPA dist directory,
// falling back seamlessly to the minimal offline placeholder HTML when no Vite build
// output is embedded.
func NewEmbeddedHandler() *Handler {
	return NewHandlerWithFallback(EmbeddedDistFS())
}

// NewHandler constructs a Handler using the provided fs.FS (which must contain index.html).
func NewHandler(assets fs.FS) *Handler {
	return NewHandlerWithFallback(assets)
}

// NewHandlerWithFallback constructs a Handler using assets when it contains index.html,
// or falling back to the minimal embedded placeholder HTML otherwise.
func NewHandlerWithFallback(assets fs.FS) *Handler {
	var indexBytes []byte
	var modTime time.Time

	if assets != nil {
		if data, err := fs.ReadFile(assets, "index.html"); err == nil && len(data) > 0 {
			indexBytes = data
			if info, statErr := fs.Stat(assets, "index.html"); statErr == nil {
				modTime = info.ModTime()
			}
		}
	}
	if len(indexBytes) == 0 {
		indexBytes = embeddedFallbackIndex
		assets = nil
	}

	return &Handler{
		assets:    assets,
		indexHTML: indexBytes,
		modTime:   modTime,
	}
}

// IsReservedBackendPath reports whether p targets a reserved backend or ops-only namespace
// (/api, /data, /plugin-assets, /healthz, /readyz, /metrics) that must never fall back to the SPA index.html.
func IsReservedBackendPath(p string) bool {
	return hasReservedPrefix(p, "/api") ||
		hasReservedPrefix(p, "/data") ||
		hasReservedPrefix(p, "/plugin-assets") ||
		hasReservedPrefix(p, "/healthz") ||
		hasReservedPrefix(p, "/readyz") ||
		hasReservedPrefix(p, "/metrics")
}

func hasReservedPrefix(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if IsReservedBackendPath(r.URL.Path) {
		httpapi.WriteError(w, r, http.StatusNotFound, httpapi.CodeNotFound, "endpoint not found", nil)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpapi.WriteError(w, r, http.StatusMethodNotAllowed, httpapi.CodeBadRequest, "method not allowed", nil)
		return
	}

	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath != "" && cleanPath != "." && cleanPath != "index.html" && cleanPath != placeholderFileName && h.assets != nil {
		if h.tryServeAsset(w, r, cleanPath) {
			return
		}
	}

	h.serveIndex(w, r)
}

func (h *Handler) tryServeAsset(w http.ResponseWriter, r *http.Request, relPath string) bool {
	f, err := h.assets.Open(relPath)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return false
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	if ct := contentTypeForPath(relPath); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(relPath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), bytes.NewReader(data))
	return true
}

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "index.html", h.modTime, bytes.NewReader(h.indexHTML))
}

func contentTypeForPath(relPath string) string {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	default:
		return mime.TypeByExtension(path.Ext(relPath))
	}
}
