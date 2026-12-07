package httpapi

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/service"
)

const (
	// Allow compressed upload slightly larger than 32 MiB unpacked limit so incompressible 32+ MiB payloads
	// reach the package extractor and return a deterministic QUOTA_EXCEEDED error rather than abrupt EOF.
	maxPluginPackageMultipartBodyBytes int64 = 40 * 1024 * 1024
	pluginPackageMultipartMemoryBytes  int64 = 4 * 1024 * 1024
)

// PluginAssetHandler serves Plugin Package uploads (Admin), version-resolved UI descriptors
// (all authenticated users), and immutable /plugin-assets/ static files with strict CSP/CORS.
type PluginAssetHandler struct {
	plugins        *service.PluginService
	blobSvc        *blobstore.Service
	middleware     *AuthMiddleware
	publicBaseURL  string
	trustedProxies []netip.Prefix
}

func NewPluginAssetHandler(
	plugins *service.PluginService,
	blobSvc *blobstore.Service,
	middleware *AuthMiddleware,
	publicBaseURL string,
	trustedProxies []netip.Prefix,
) *PluginAssetHandler {
	return &PluginAssetHandler{
		plugins:        plugins,
		blobSvc:        blobSvc,
		middleware:     middleware,
		publicBaseURL:  strings.TrimSpace(publicBaseURL),
		trustedProxies: trustedProxies,
	}
}

func (h *PluginAssetHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/admin/plugins/packages", h.middleware.RequireAdmin(http.HandlerFunc(h.handleUploadPackage)))
	mux.Handle("GET /api/v1/plugins/{plugin_id}/ui-descriptor", h.middleware.RequireAuth(http.HandlerFunc(h.handleGetUIDescriptor)))
	mux.HandleFunc("GET /plugin-assets/{plugin_id}/{version}/{path...}", h.handleServePluginAsset)
}

func (h *PluginAssetHandler) handleGetUIDescriptor(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	pluginID := strings.TrimSpace(r.PathValue("plugin_id"))
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if version == "" {
		WriteError(w, r, http.StatusBadRequest, CodeValidationError, "query parameter 'version' is required", nil)
		return
	}

	desc, err := h.plugins.ResolveUIDescriptor(r.Context(), pluginID, version)
	if err != nil {
		writeServiceError(w, r, "plugin", err)
		return
	}
	WriteJSON(w, http.StatusOK, desc)
}

func (h *PluginAssetHandler) handleServePluginAsset(w http.ResponseWriter, r *http.Request) {
	if h.blobSvc == nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "blob storage unavailable", nil)
		return
	}

	if hasSuspiciousRawPath(r.URL.RawPath) {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid plugin asset path", nil)
		return
	}

	pluginID := strings.TrimSpace(r.PathValue("plugin_id"))
	version := strings.TrimSpace(r.PathValue("version"))
	assetPath := r.PathValue("path")

	asset, manifest, err := h.plugins.GetPluginAsset(r.Context(), pluginID, version, assetPath)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid plugin asset path", nil)
		case errors.Is(err, service.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "plugin asset not found", nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to load plugin asset", nil)
		}
		return
	}

	rc, _, info, err := h.blobSvc.OpenBlob(r.Context(), asset.BlobSHA256)
	if err != nil {
		switch {
		case errors.Is(err, blobstore.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, CodeNotFound, "plugin asset blob not found", nil)
		case errors.Is(err, blobstore.ErrBlobDeleting):
			w.Header().Set("Retry-After", "1")
			WriteError(w, r, http.StatusConflict, CodeBlobDeletingRetry, err.Error(), nil)
		default:
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to open plugin asset blob", nil)
		}
		return
	}
	defer rc.Close()

	contentType := asset.ContentType
	if contentType == "" {
		contentType = service.DetectAssetContentType(asset.AssetPath)
	}

	hdr := w.Header()
	hdr.Set("Content-Type", contentType)
	hdr.Set("Cache-Control", "public, max-age=31536000, immutable")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Access-Control-Allow-Origin", "*")
	hdr.Del("Access-Control-Allow-Credentials")
	hdr.Set("ETag", `"`+asset.BlobSHA256+`"`)

	if isHTMLAsset(contentType, asset.AssetPath) {
		needsWASM := false
		if slots, slotErr := manifest.ParsedUISlots(); slotErr == nil {
			needsWASM = slots.NeedsWASMForEntry(asset.AssetPath)
		}
		origin := resolveAssetOrigin(r, h.publicBaseURL, h.trustedProxies)
		hdr.Set("Content-Security-Policy", buildPluginAssetCSP(origin, asset.PluginID, asset.Version, needsWASM))
	}

	http.ServeContent(w, r, asset.AssetPath, info.ModTime, rc)
}

func isHTMLAsset(contentType, assetPath string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "text/html") {
		return true
	}
	lower := strings.ToLower(assetPath)
	return strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm")
}

func buildPluginAssetCSP(origin, pluginID, version string, needsWASM bool) string {
	prefix := fmt.Sprintf("%s/plugin-assets/%s/%s/", origin, pluginID, version)
	scriptSrc := prefix
	if needsWASM {
		scriptSrc += " 'wasm-unsafe-eval'"
	}
	return fmt.Sprintf(
		"default-src 'none'; script-src %s; style-src %s 'unsafe-inline'; img-src %s data: blob:; font-src %s; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'",
		scriptSrc, prefix, prefix, prefix,
	)
}

func resolveAssetOrigin(r *http.Request, publicBaseURL string, trustedProxies []netip.Prefix) string {
	if origin := parseOriginFromURL(publicBaseURL); origin != "" {
		return origin
	}
	trusted := isTrustedProxyPeer(r, trustedProxies)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if trusted {
		if xfp := strings.ToLower(firstCSVToken(r.Header.Get("X-Forwarded-Proto"))); xfp == "https" || xfp == "http" {
			scheme = xfp
		}
	}
	host := sanitizeHostHeader(r.Host)
	if trusted {
		if xfh := sanitizeHostHeader(firstCSVToken(r.Header.Get("X-Forwarded-Host"))); xfh != "" {
			host = xfh
		}
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func parseOriginFromURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return ""
	}
	host := sanitizeHostHeader(u.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func isTrustedProxyPeer(r *http.Request, trustedProxies []netip.Prefix) bool {
	if len(trustedProxies) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range trustedProxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func firstCSVToken(raw string) string {
	if raw == "" {
		return ""
	}
	first, _, _ := strings.Cut(raw, ",")
	return strings.TrimSpace(first)
}

func sanitizeHostHeader(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f {
			return ""
		}
		switch c {
		case '/', '\\', ';', '\'', '"', ',', '@', '?', '#':
			return ""
		}
	}
	return s
}

func hasSuspiciousRawPath(rawPath string) bool {
	if rawPath == "" {
		return false
	}
	lower := strings.ToLower(rawPath)
	return strings.Contains(lower, "%2e%2e") ||
		strings.Contains(lower, "%5c") ||
		strings.Contains(lower, "%00") ||
		strings.Contains(lower, "\\")
}

func (h *PluginAssetHandler) handleUploadPackage(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPluginPackageMultipartBodyBytes)
	if err := r.ParseMultipartForm(pluginPackageMultipartMemoryBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteError(w, r, http.StatusRequestEntityTooLarge, CodeQuotaExceeded, "plugin package upload exceeds maximum size", nil)
			return
		}
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid multipart/form-data upload", nil)
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	fh := pickUploadedPackageFile(r)
	if fh == nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "multipart form must include a plugin package file field ('package' or 'file')", nil)
		return
	}
	f, err := fh.Open()
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "failed to open uploaded plugin package", nil)
		return
	}
	defer f.Close()

	// Spill into a bounded temporary file so both gzip-tar and zip (ReaderAt + exact size) work uniformly.
	tmpFile, err := os.CreateTemp("", "simulsys-plugin-pkg-*")
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "failed to stage plugin package upload", nil)
		return
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	written, err := io.Copy(tmpFile, io.LimitReader(f, maxPluginPackageMultipartBodyBytes+1))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "failed to read uploaded plugin package", nil)
		return
	}
	if written > maxPluginPackageMultipartBodyBytes {
		WriteError(w, r, http.StatusRequestEntityTooLarge, CodeQuotaExceeded, "plugin package upload exceeds maximum size", nil)
		return
	}

	enabled := true
	if rawEnabled := strings.TrimSpace(r.FormValue("enabled")); rawEnabled != "" {
		switch strings.ToLower(rawEnabled) {
		case "true", "1":
			enabled = true
		case "false", "0":
			enabled = false
		default:
			WriteError(w, r, http.StatusBadRequest, CodeValidationError, "invalid boolean field 'enabled'", nil)
			return
		}
	}

	ip := ExtractClientIP(r, h.trustedProxies)
	res, err := h.plugins.ImportPackage(r.Context(), p, tmpFile, written, enabled, ip)
	if err != nil {
		writeServiceError(w, r, "plugin", err)
		return
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"plugin":            res.Plugin,
		"asset_count":       res.AssetCount,
		"total_asset_bytes": res.TotalAssetBytes,
	})
}

func pickUploadedPackageFile(r *http.Request) *multipart.FileHeader {
	if r.MultipartForm == nil || len(r.MultipartForm.File) == 0 {
		return nil
	}
	for _, key := range []string{"package", "file", "archive"} {
		if files := r.MultipartForm.File[key]; len(files) > 0 {
			return files[0]
		}
	}
	for _, files := range r.MultipartForm.File {
		if len(files) > 0 {
			return files[0]
		}
	}
	return nil
}
