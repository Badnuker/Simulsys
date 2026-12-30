package app_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

type archiveEntry struct {
	Name     string
	Body     []byte
	Typeflag byte        // tar only (0 defaults to tar.TypeReg)
	Linkname string      // tar symlink/hardlink target
	ZipMode  os.FileMode // zip file mode (0 defaults to 0644)
}

func buildPluginTarGz(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.Typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.Name,
			Mode:     0o644,
			Typeflag: tf,
			Linkname: e.Linkname,
		}
		if tf == tar.TypeReg || tf == tar.TypeRegA {
			hdr.Size = int64(len(e.Body))
		}
		if tf == tar.TypeDir {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", e.Name, err)
		}
		if (tf == tar.TypeReg || tf == tar.TypeRegA) && len(e.Body) > 0 {
			if _, err := tw.Write(e.Body); err != nil {
				t.Fatalf("write tar body %s: %v", e.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func buildPluginZip(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.Name,
			Method: zip.Deflate,
		}
		mode := e.ZipMode
		if mode == 0 {
			mode = 0o644
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", e.Name, err)
		}
		if len(e.Body) > 0 {
			if _, err := w.Write(e.Body); err != nil {
				t.Fatalf("write zip body %s: %v", e.Name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func uploadPluginPackage(t *testing.T, h *testkit.PanelHarness, client *testkit.CookieClient, filename string, archive []byte, extraFields map[string]string) *http.Response {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("package", filename)
	if err != nil {
		t.Fatalf("create multipart form file: %v", err)
	}
	if _, err := fw.Write(archive); err != nil {
		t.Fatalf("write multipart archive: %v", err)
	}
	for k, v := range extraFields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write multipart field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, h.BaseURL()+"/api/v1/admin/plugins/packages", &body)
	if err != nil {
		t.Fatalf("new multipart request: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set(httpapi.CSRFHeaderName, client.CSRFToken)
	req.AddCookie(client.SessionCookie)
	if client.CSRFCookie != nil {
		req.AddCookie(client.CSRFCookie)
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/admin/plugins/packages failed: %v", err)
	}
	return resp
}

func demoPackageManifestJSON(t *testing.T, pluginID, version string, uiSlots map[string]any) []byte {
	t.Helper()
	m := map[string]any{
		"plugin_id":          pluginID,
		"version":            version,
		"plugin_api_version": "v1",
		"execution_mode":     "single_shot",
		"display_name":       "Demo Package " + version,
		"base_capabilities":  []string{"plugin:" + pluginID + "@^1.0"},
		"problem_config_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		"answer_payload_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
			"properties": map[string]any{
				"answer": map[string]any{"type": "string"},
			},
		},
		"ui_schema": map[string]any{
			"answer_input":   map[string]any{"widget": "form", "workspace_layout": "split"},
			"problem_editor": map[string]any{"widget": "form"},
			"report_viewer":  map[string]any{"widget": "grade_report"},
		},
	}
	if uiSlots != nil {
		m["ui_slots"] = uiSlots
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal demo manifest: %v", err)
	}
	return b
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestPanel_PluginPackageUpload_SecurityChecks_Audit_AndGC(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.DisableBackgroundGC = true
	}))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Seed an instructor and a student for RBAC tests.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_pkg", "email": "inst_pkg@simulsys.local", "display_name": "Inst Pkg", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_pkg", "email": "stu_pkg@simulsys.local", "display_name": "Stu Pkg", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	instructor := h.Login(t, "inst_pkg", "InstPass123!")
	student := h.Login(t, "stu_pkg", "StuPass123!")

	manifest100 := demoPackageManifestJSON(t, "plugin.pkg_demo", "1.0.0", map[string]any{
		"report_viewer": map[string]any{
			"entry":      "report-viewer/index.html",
			"mode":       "augment",
			"needs_wasm": false,
		},
	})
	htmlBody := []byte("<!doctype html><html><body>demo-report-v100</body></html>")
	jsBody := []byte("export const demoVersion = '1.0.0';\n")
	runtimeJSON := []byte(`{"command":"./evil-not-executed","args":["--pwn"]}`)

	validTarGz := buildPluginTarGz(t, []archiveEntry{
		{Name: "manifest.json", Body: manifest100},
		{Name: "runtime.json", Body: runtimeJSON},
		{Name: "web/report-viewer/index.html", Body: htmlBody},
		{Name: "web/report-viewer/app.js", Body: jsBody},
	})

	// 1. Non-Admin (Instructor / Student) MUST be rejected with 403.
	for _, c := range []*testkit.CookieClient{instructor, student} {
		resp := uploadPluginPackage(t, h, c, "demo.tar.gz", validTarGz, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for non-admin package upload, got %d", resp.StatusCode)
		}
	}

	// 2. Security rejections on archive structure, symlinks, special files, quotas, and missing ui_slots entries.
	badCases := []struct {
		name       string
		filename   string
		archive    []byte
		wantStatus int
	}{
		{
			name:     "tar path traversal",
			filename: "trav.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/../../escape.js", Body: []byte("bad")},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "tar absolute path",
			filename: "abs.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "/etc/passwd", Body: []byte("bad")},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "tar symlink",
			filename: "sym.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/report-viewer/index.html", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "tar hardlink",
			filename: "hard.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/report-viewer/index.html", Typeflag: tar.TypeLink, Linkname: "manifest.json"},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "tar fifo special file",
			filename: "fifo.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/pipe", Typeflag: tar.TypeFifo},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "zip path traversal",
			filename: "trav.zip",
			archive: buildPluginZip(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "../outside.txt", Body: []byte("bad")},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "zip symlink",
			filename: "sym.zip",
			archive: buildPluginZip(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/report-viewer/index.html", Body: []byte("/etc/passwd"), ZipMode: os.ModeSymlink | 0o777},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "missing manifest.json",
			filename: "nomanifest.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "web/report-viewer/index.html", Body: htmlBody},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "missing declared ui_slots entry in web/",
			filename: "missing-entry.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/report-viewer/app.js", Body: jsBody},
			}),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:     "unpacked size exceeds 32 MiB",
			filename: "oversized.tar.gz",
			archive: buildPluginTarGz(t, []archiveEntry{
				{Name: "manifest.json", Body: manifest100},
				{Name: "web/report-viewer/index.html", Body: htmlBody},
				{Name: "web/report-viewer/big.bin", Body: make([]byte, 32*1024*1024+1024)},
			}),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
	}

	// Add > 500 files test case.
	tooManyEntries := make([]archiveEntry, 0, 502)
	tooManyEntries = append(tooManyEntries,
		archiveEntry{Name: "manifest.json", Body: manifest100},
		archiveEntry{Name: "web/report-viewer/index.html", Body: htmlBody},
	)
	for i := 0; i < 500; i++ {
		tooManyEntries = append(tooManyEntries, archiveEntry{
			Name: fmt.Sprintf("web/assets/f%03d.txt", i),
			Body: []byte("x"),
		})
	}
	badCases = append(badCases, struct {
		name       string
		filename   string
		archive    []byte
		wantStatus int
	}{
		name:       "file count exceeds 500",
		filename:   "toomany.tar.gz",
		archive:    buildPluginTarGz(t, tooManyEntries),
		wantStatus: http.StatusRequestEntityTooLarge,
	})

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := uploadPluginPackage(t, h, admin, tc.filename, tc.archive, nil)
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("%s: got status %d, want %d (body: %s)", tc.name, resp.StatusCode, tc.wantStatus, string(raw))
			}
		})
	}

	// 3. Valid .tar.gz upload succeeds (201) and ignores runtime.json; duplicate upload returns 409.
	resp := uploadPluginPackage(t, h, admin, "pkg_demo-1.0.0.tar.gz", validTarGz, nil)
	var imported struct {
		Plugin     service.PluginView `json:"plugin"`
		AssetCount int                `json:"asset_count"`
	}
	responseJSON(t, resp, http.StatusCreated, &imported)
	if imported.Plugin.PluginID != "plugin.pkg_demo" || imported.Plugin.Version != "1.0.0" {
		t.Fatalf("unexpected imported plugin: %+v", imported.Plugin)
	}
	if imported.AssetCount != 2 {
		t.Fatalf("expected asset_count=2 (ignoring runtime.json), got %d", imported.AssetCount)
	}

	dupResp := uploadPluginPackage(t, h, admin, "pkg_demo-1.0.0.tar.gz", validTarGz, nil)
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate package upload, got %d", dupResp.StatusCode)
	}

	// Verify Audit Log contains plugin.registered for plugin.pkg_demo@1.0.0.
	auditResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=plugin.registered", nil)
	var auditOut struct {
		AuditLogs []struct {
			Action   string         `json:"action"`
			TargetID string         `json:"target_id"`
			Metadata map[string]any `json:"metadata"`
		} `json:"audit_logs"`
	}
	responseJSON(t, auditResp, http.StatusOK, &auditOut)
	foundAudit := false
	for _, entry := range auditOut.AuditLogs {
		if entry.TargetID == "plugin.pkg_demo@1.0.0" && entry.Metadata["source"] == "package" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected Audit Log entry for plugin.pkg_demo@1.0.0 package import, got %+v", auditOut.AuditLogs)
	}

	// 4. Valid .zip upload succeeds (201).
	manifest110 := demoPackageManifestJSON(t, "plugin.pkg_demo", "1.1.0", map[string]any{
		"report_viewer": map[string]any{
			"entry":      "report-viewer/index.html",
			"mode":       "replace",
			"needs_wasm": true,
		},
	})
	zipArchive := buildPluginZip(t, []archiveEntry{
		{Name: "manifest.json", Body: manifest110},
		{Name: "runtime.json", Body: runtimeJSON},
		{Name: "web/report-viewer/index.html", Body: []byte("<!doctype html><html><body>zip-v110</body></html>")},
	})
	zipResp := uploadPluginPackage(t, h, admin, "pkg_demo-1.1.0.zip", zipArchive, nil)
	var zipImported struct {
		Plugin     service.PluginView `json:"plugin"`
		AssetCount int                `json:"asset_count"`
	}
	responseJSON(t, zipResp, http.StatusCreated, &zipImported)
	if zipImported.Plugin.Version != "1.1.0" || zipImported.AssetCount != 1 {
		t.Fatalf("unexpected zip import result: %+v", zipImported)
	}

	// 5. Verify blob_references(owner_type='plugin_asset', owner_id='plugin.pkg_demo@1.0.0') and LocalFS blobs exist,
	//    then uninstall and verify GC physically deletes the blobs after grace period.
	htmlDigest := sha256Hex(htmlBody)
	jsDigest := sha256Hex(jsBody)
	refs, err := h.Panel.BlobService().ListReferencesByOwner(context.Background(), store.BlobOwnerPluginAsset, "plugin.pkg_demo@1.0.0")
	if err != nil {
		t.Fatalf("ListReferencesByOwner: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 plugin_asset blob references, got %d", len(refs))
	}
	htmlBlobPath, err := h.Panel.BlobService().LocalFS().BlobPath(htmlDigest)
	if err != nil {
		t.Fatalf("BlobPath(html): %v", err)
	}
	jsBlobPath, err := h.Panel.BlobService().LocalFS().BlobPath(jsDigest)
	if err != nil {
		t.Fatalf("BlobPath(js): %v", err)
	}
	if _, err := os.Stat(htmlBlobPath); err != nil {
		t.Fatalf("expected html blob on disk before uninstall: %v", err)
	}

	// Uninstall plugin.pkg_demo@1.0.0.
	delResp := admin.DoJSON(t, http.MethodDelete, "/api/v1/admin/plugins/plugin.pkg_demo/1.0.0", nil)
	responseJSON(t, delResp, http.StatusOK, nil)

	// References MUST be cleared in the same transaction.
	refsAfter, err := h.Panel.BlobService().ListReferencesByOwner(context.Background(), store.BlobOwnerPluginAsset, "plugin.pkg_demo@1.0.0")
	if err != nil {
		t.Fatalf("ListReferencesByOwner after uninstall: %v", err)
	}
	if len(refsAfter) != 0 {
		t.Fatalf("expected 0 plugin_asset blob references after uninstall, got %d", len(refsAfter))
	}

	// Advance FakeClock past GCGracePeriod (default 1h) and run manual GC.
	h.Clock.Advance(2 * time.Hour)
	gcResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil)
	var gcStats blobstore.GCSweepStats
	responseJSON(t, gcResp, http.StatusOK, &gcStats)
	if gcStats.DeletedBlobs != 2 || gcStats.FailedDeletes != 0 {
		t.Fatalf("expected GC to delete 2 uninstalled plugin asset blobs, got %+v", gcStats)
	}

	// Blobs MUST now be physically removed from LocalFS!
	for _, p := range []string{htmlBlobPath, jsBlobPath} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected uninstalled plugin asset blob %s to be physically deleted by GC, got err=%v", filepath.Base(p), err)
		}
	}
}

func TestPluginService_ImportPackage_FailClosedWhenAuditNil(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()
	if _, err := migrations.Run(ctx, tdb.Pool, fc); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}
	lfs, err := blobstore.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	blobSvc := blobstore.NewService(tdb.Pool, lfs, fc, blobstore.DefaultQuotas())
	liveAudit := auth.NewAuditService(tdb.Pool, fc)
	liveUsers := auth.NewUserAdminService(tdb.Pool, nil, liveAudit, nil, fc)
	users, err := liveUsers.BatchImport(ctx, nil, []auth.BatchUserInput{
		{Username: "pkg_audit_admin", Email: "pkg_audit@simulsys.local", DisplayName: "Admin", Password: "AdminPassword123!", GlobalRole: rbac.RoleAdmin},
	}, "json", "127.0.0.1")
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	adminPrincipal := &auth.Principal{Type: auth.PrincipalHumanSession, User: users[0]}

	nilPluginSvc := service.NewPluginService(tdb.Pool, nil, fc)
	nilPluginSvc.SetBlobService(blobSvc)

	manifest := demoPackageManifestJSON(t, "plugin.nil_audit", "1.0.0", map[string]any{
		"report_viewer": map[string]any{"entry": "index.html", "mode": "augment"},
	})
	archive := buildPluginTarGz(t, []archiveEntry{
		{Name: "manifest.json", Body: manifest},
		{Name: "web/index.html", Body: []byte("<html>hi</html>")},
	})

	_, err = nilPluginSvc.ImportPackage(ctx, adminPrincipal, bytes.NewReader(archive), int64(len(archive)), true, "127.0.0.1")
	if !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable when auditSvc is nil, got %v", err)
	}
	if _, _, err := nilPluginSvc.GetByIDVersion(ctx, "plugin.nil_audit", "1.0.0"); !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("plugin must not be persisted when audit fails closed, got err=%v", err)
	}
	refs, err := blobSvc.ListReferencesByOwner(ctx, store.BlobOwnerPluginAsset, "plugin.nil_audit@1.0.0")
	if err != nil {
		t.Fatalf("ListReferencesByOwner: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("expected 0 blob references after failed-closed tx rollback, got %d", len(refs))
	}
}

func TestPanel_PluginUIDescriptor_SemVerResolution_StudentReadable_NoAdminLeak(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "stu_desc", "email": "stu_desc@simulsys.local", "display_name": "Stu Desc", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import student failed: %d", imp.StatusCode)
	}
	student := h.Login(t, "stu_desc", "StuPass123!")

	registerVersion := func(ver string, enabled bool) {
		t.Helper()
		m := demoPackageManifestJSON(t, "plugin.desc_demo", ver, map[string]any{
			"report_viewer": map[string]any{"entry": "report/index.html", "mode": "augment"},
		})
		pkg := buildPluginTarGz(t, []archiveEntry{
			{Name: "manifest.json", Body: m},
			{Name: "web/report/index.html", Body: []byte("<html>" + ver + "</html>")},
		})
		extra := map[string]string{"enabled": "true"}
		if !enabled {
			extra["enabled"] = "false"
		}
		resp := uploadPluginPackage(t, h, admin, "desc-"+ver+".tar.gz", pkg, extra)
		responseJSON(t, resp, http.StatusCreated, nil)
	}

	registerVersion("1.0.0", true)
	registerVersion("1.2.0", true)
	registerVersion("1.3.0", false) // disabled -> must NOT be selected
	registerVersion("2.0.0", true)  // next major -> must NOT match ^1.0.0

	// 1. Unauthenticated caller -> 401.
	unauth := h.RawRequest(t, http.MethodGet, "/api/v1/plugins/plugin.desc_demo/ui-descriptor?version=1.0.0", nil, nil, nil)
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated ui-descriptor, got %d", unauth.StatusCode)
	}

	// 2. Student resolves ^1.0.0 -> 1.2.0, with strictly whitelisted keys and zero admin metadata.
	resp := student.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.desc_demo/ui-descriptor?version=1.0.0", nil)
	var rawMap map[string]any
	responseJSON(t, resp, http.StatusOK, &rawMap)

	allowedKeys := map[string]bool{
		"plugin_id":             true,
		"requested_version":     true,
		"resolved_version":      true,
		"display_name":          true,
		"execution_mode":        true,
		"answer_payload_schema": true,
		"ui_schema":             true,
		"ui_slots":              true,
		"assets_base_url":       true,
	}
	for k := range rawMap {
		if !allowedKeys[k] {
			t.Fatalf("ui-descriptor leaked unexpected/admin key %q: %+v", k, rawMap)
		}
	}
	if rawMap["plugin_id"] != "plugin.desc_demo" {
		t.Fatalf("plugin_id = %v, want plugin.desc_demo", rawMap["plugin_id"])
	}
	if rawMap["requested_version"] != "1.0.0" {
		t.Fatalf("requested_version = %v, want 1.0.0", rawMap["requested_version"])
	}
	if rawMap["resolved_version"] != "1.2.0" {
		t.Fatalf("resolved_version = %v, want 1.2.0", rawMap["resolved_version"])
	}
	if rawMap["display_name"] != "Demo Package 1.2.0" {
		t.Fatalf("display_name = %v, want Demo Package 1.2.0", rawMap["display_name"])
	}
	if rawMap["execution_mode"] != "single_shot" {
		t.Fatalf("execution_mode = %v, want single_shot", rawMap["execution_mode"])
	}
	if rawMap["assets_base_url"] != "/plugin-assets/plugin.desc_demo/1.2.0/" {
		t.Fatalf("assets_base_url = %v, want /plugin-assets/plugin.desc_demo/1.2.0/", rawMap["assets_base_url"])
	}
	if rawMap["answer_payload_schema"] == nil || rawMap["ui_schema"] == nil || rawMap["ui_slots"] == nil {
		t.Fatalf("expected answer_payload_schema, ui_schema, and ui_slots to be populated: %+v", rawMap)
	}

	// 3. Requesting 2.0.0 resolves to 2.0.0.
	resp2 := student.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.desc_demo/ui-descriptor?version=2.0.0", nil)
	var desc2 map[string]any
	responseJSON(t, resp2, http.StatusOK, &desc2)
	if desc2["resolved_version"] != "2.0.0" {
		t.Fatalf("expected resolved_version=2.0.0, got %v", desc2["resolved_version"])
	}

	// 4. Requesting 1.3.0 (disabled) -> 404; unknown plugin -> 404.
	rDisabled := student.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.desc_demo/ui-descriptor?version=1.3.0", nil)
	rDisabled.Body.Close()
	if rDisabled.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when no enabled version matches ^1.3.0, got %d", rDisabled.StatusCode)
	}
	rUnknown := student.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.unknown/ui-descriptor?version=1.0.0", nil)
	rUnknown.Body.Close()
	if rUnknown.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown plugin, got %d", rUnknown.StatusCode)
	}

	// 5. Missing or invalid semver -> 400.
	for _, q := range []string{"", "?version=bad", "?version=1.0"} {
		rBad := student.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.desc_demo/ui-descriptor"+q, nil)
		rBad.Body.Close()
		if rBad.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for query %q, got %d", q, rBad.StatusCode)
		}
	}
}

func TestPanel_PluginAssets_MIME_CORS_ImmutableCache_CSP_AndTraversalProtection(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.PublicBaseURL = "https://judge.example.edu/panel-prefix"
	}))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	manifest := demoPackageManifestJSON(t, "plugin.csp_demo", "1.0.0", map[string]any{
		"report_viewer": map[string]any{
			"entry":      "report/index.html",
			"mode":       "augment",
			"needs_wasm": false,
		},
		"answer_input": map[string]any{
			"entry":      "wasm-slot/index.html",
			"needs_wasm": true,
		},
	})
	wasmBytes := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	pkg := buildPluginTarGz(t, []archiveEntry{
		{Name: "manifest.json", Body: manifest},
		{Name: "runtime.json", Body: []byte(`{"command":"./hidden"}`)},
		{Name: "web/report/index.html", Body: []byte("<!doctype html><html><body>report</body></html>")},
		{Name: "web/report/app.js", Body: []byte("export const x = 1;")},
		{Name: "web/report/helper.mjs", Body: []byte("export const y = 2;")},
		{Name: "web/report/style.css", Body: []byte("body{margin:0}")},
		{Name: "web/wasm-slot/index.html", Body: []byte("<!doctype html><html><body>wasm</body></html>")},
		{Name: "web/wasm-slot/kernel.wasm", Body: wasmBytes},
	})
	resp := uploadPluginPackage(t, h, admin, "csp_demo.tar.gz", pkg, nil)
	responseJSON(t, resp, http.StatusCreated, nil)

	// 1. Verify exact MIME types, immutable Cache-Control, nosniff, and Opaque Origin CORS (NO Allow-Credentials).
	assetChecks := []struct {
		path     string
		wantMIME string
		wantBody []byte
	}{
		{"/plugin-assets/plugin.csp_demo/1.0.0/report/index.html", "text/html; charset=utf-8", []byte("<!doctype html><html><body>report</body></html>")},
		{"/plugin-assets/plugin.csp_demo/1.0.0/report/app.js", "text/javascript; charset=utf-8", []byte("export const x = 1;")},
		{"/plugin-assets/plugin.csp_demo/1.0.0/report/helper.mjs", "text/javascript; charset=utf-8", []byte("export const y = 2;")},
		{"/plugin-assets/plugin.csp_demo/1.0.0/report/style.css", "text/css; charset=utf-8", []byte("body{margin:0}")},
		{"/plugin-assets/plugin.csp_demo/1.0.0/wasm-slot/kernel.wasm", "application/wasm", wasmBytes},
	}

	for _, tc := range assetChecks {
		r := h.RawRequest(t, http.MethodGet, tc.path, nil, nil, nil)
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200 (body: %s)", tc.path, r.StatusCode, string(body))
		}
		if !bytes.Equal(body, tc.wantBody) {
			t.Fatalf("GET %s: body mismatch", tc.path)
		}
		if got := r.Header.Get("Content-Type"); got != tc.wantMIME {
			t.Errorf("GET %s: Content-Type = %q, want %q", tc.path, got, tc.wantMIME)
		}
		if got := r.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("GET %s: Cache-Control = %q, want immutable 1y", tc.path, got)
		}
		if got := r.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s: X-Content-Type-Options = %q, want nosniff", tc.path, got)
		}
		if got := r.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("GET %s: Access-Control-Allow-Origin = %q, want *", tc.path, got)
		}
		if got := r.Header.Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("GET %s: Access-Control-Allow-Credentials MUST NOT be set, got %q", tc.path, got)
		}
	}

	// 2. Verify exact version-prefixed CSP on HTML entries (needs_wasm=false vs needs_wasm=true) using PUBLIC_BASE_URL origin.
	prefix := "https://judge.example.edu/plugin-assets/plugin.csp_demo/1.0.0/"
	wantNoWASM := "default-src 'none'; script-src " + prefix + "; style-src " + prefix + " 'unsafe-inline'; img-src " + prefix + " data: blob:; font-src " + prefix + "; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	wantWithWASM := "default-src 'none'; script-src " + prefix + " 'wasm-unsafe-eval'; style-src " + prefix + " 'unsafe-inline'; img-src " + prefix + " data: blob:; font-src " + prefix + "; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

	rNoWasm := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.csp_demo/1.0.0/report/index.html", nil, nil, nil)
	rNoWasm.Body.Close()
	if got := rNoWasm.Header.Get("Content-Security-Policy"); got != wantNoWASM {
		t.Fatalf("needs_wasm=false CSP mismatch:\n got: %s\nwant: %s", got, wantNoWASM)
	}

	rWasm := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.csp_demo/1.0.0/wasm-slot/index.html", nil, nil, nil)
	rWasm.Body.Close()
	if got := rWasm.Header.Get("Content-Security-Policy"); got != wantWithWASM {
		t.Fatalf("needs_wasm=true CSP mismatch:\n got: %s\nwant: %s", got, wantWithWASM)
	}

	// 3. runtime.json MUST NOT be hosted; unknown/traversal paths MUST be rejected.
	for _, badPath := range []string{
		"/plugin-assets/plugin.csp_demo/1.0.0/runtime.json",
		"/plugin-assets/plugin.csp_demo/1.0.0/manifest.json",
		"/plugin-assets/plugin.csp_demo/1.0.0/does-not-exist.js",
		"/plugin-assets/plugin.csp_demo/1.0.0/%2e%2e/runtime.json",
		"/plugin-assets/plugin.csp_demo/1.0.0/report/%5cindex.html",
	} {
		r := h.RawRequest(t, http.MethodGet, badPath, nil, nil, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s: expected 400 or 404, got %d", badPath, r.StatusCode)
		}
	}

	// 4. Without PUBLIC_BASE_URL: TRUSTED_PROXIES-verified headers derive CSP origin; untrusted proxies are ignored.
	h.RestartPanel(t, func(cfg *config.PanelConfig) {
		cfg.PublicBaseURL = ""
		cfg.TrustedProxies = []string{"127.0.0.1"}
	})
	rTrusted := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.csp_demo/1.0.0/report/index.html", nil, map[string]string{
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "oj.campus.edu",
	}, nil)
	rTrusted.Body.Close()
	trustedPrefix := "https://oj.campus.edu/plugin-assets/plugin.csp_demo/1.0.0/"
	wantTrusted := "default-src 'none'; script-src " + trustedPrefix + "; style-src " + trustedPrefix + " 'unsafe-inline'; img-src " + trustedPrefix + " data: blob:; font-src " + trustedPrefix + "; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	if got := rTrusted.Header.Get("Content-Security-Policy"); got != wantTrusted {
		t.Fatalf("trusted proxy CSP mismatch:\n got: %s\nwant: %s", got, wantTrusted)
	}

	h.RestartPanel(t, func(cfg *config.PanelConfig) {
		cfg.PublicBaseURL = ""
		cfg.TrustedProxies = nil
	})
	rUntrusted := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.csp_demo/1.0.0/report/index.html", nil, map[string]string{
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "evil.attacker",
	}, nil)
	rUntrusted.Body.Close()
	untrustedPrefix := h.BaseURL() + "/plugin-assets/plugin.csp_demo/1.0.0/"
	wantUntrusted := "default-src 'none'; script-src " + untrustedPrefix + "; style-src " + untrustedPrefix + " 'unsafe-inline'; img-src " + untrustedPrefix + " data: blob:; font-src " + untrustedPrefix + "; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	if got := rUntrusted.Header.Get("Content-Security-Policy"); got != wantUntrusted {
		t.Fatalf("untrusted proxy MUST ignore X-Forwarded-* headers:\n got: %s\nwant: %s", got, wantUntrusted)
	}
}

func TestPanel_RetiredBuiltinCannotAuthorProblems(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.BootstrapPluginsDir = t.TempDir()
	}))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	// Model an enabled manifest left in a development database, without a migration.
	const retired = "builtin.short_answer"
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]json.RawMessage{
		"manifest": demoPackageManifestJSON(t, retired, "1.0.0", nil),
	}), http.StatusCreated, nil)
	var catalog struct {
		Plugins []struct {
			PluginID string `json:"plugin_id"`
		} `json:"plugins"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/plugins?enabled=true", nil), http.StatusOK, &catalog)
	for _, plugin := range catalog.Plugins {
		if plugin.PluginID == retired {
			t.Error("retired plugin is still selectable for new problems")
		}
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Essay", "plugin_id": retired, "plugin_version": "1.0.0",
	}), http.StatusBadRequest, nil)
}

func writePluginWithAsset(t *testing.T, root, id, version, asset string) string {
	t.Helper()
	dir := filepath.Join(root, id, version)
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := demoPackageManifestJSON(t, id, version, map[string]any{
		"report_viewer": map[string]any{"entry": "index.html", "mode": "augment"},
	})
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "web", "index.html"), []byte(asset), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPanel_BundledPluginsServeImageAndUserAssetsIndependently(t *testing.T) {
	bundled, user := t.TempDir(), t.TempDir()
	writePluginWithAsset(t, bundled, "plugin.image", "1.0.0", "image")
	old := writePluginWithAsset(t, user, "plugin.image", "1.0.0", "stale")
	writePluginWithAsset(t, user, "plugin.image", "1.1.0", "stale higher minor")
	writePluginWithAsset(t, user, "plugin.custom", "1.0.0", "custom")
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.BundledPluginsDir = bundled
		cfg.BootstrapPluginsDir = user
	}))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	var desc struct {
		ResolvedVersion string `json:"resolved_version"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.image/ui-descriptor?version=1.0.0", nil), http.StatusOK, &desc)
	if desc.ResolvedVersion != "1.0.0" {
		t.Fatalf("old volume shadowed bundled UI: resolved %s", desc.ResolvedVersion)
	}
	for id, want := range map[string]string{"plugin.image": "image", "plugin.custom": "custom"} {
		r := h.RawRequest(t, http.MethodGet, "/plugin-assets/"+id+"/1.0.0/index.html", nil, nil, nil)
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("%s: status=%d body=%q, want %q: %v", id, r.StatusCode, body, want, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(old, "web", "index.html")); err != nil || string(b) != "stale" {
		t.Fatalf("old package was modified: %q, %v", b, err)
	}
}

func TestPanel_BundledPluginsRejectChangedRegistrationWithoutOverwriting(t *testing.T) {
	root := t.TempDir()
	dir := writePluginWithAsset(t, root, "plugin.image", "1.0.0", "first")
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.BundledPluginsDir = root
	}))
	h.RestartPanel(t)
	if err := h.Panel.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.Panel = nil

	manifest := filepath.Join(dir, "manifest.json")
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, file string
		content    []byte
	}{
		{"manifest", manifest, bytes.Replace(original, []byte("Demo Package"), []byte("Edited Package"), 1)},
		{"asset contents", filepath.Join(dir, "web", "index.html"), []byte("other")},
		{"new asset", filepath.Join(dir, "web", "extra.js"), []byte("'extra'")},
		{"removed asset", filepath.Join(dir, "web", "index.html"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.content == nil {
				if err := os.Remove(tc.file); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(tc.file, tc.content, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Remove(tc.file); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				writePluginWithAsset(t, root, "plugin.image", "1.0.0", "first")
			})
			p, err := h.StartSecondPanel()
			if err == nil {
				_ = p.Shutdown(t.Context())
				t.Fatal("accepted different content under an already registered bundled plugin version")
			}
			if !strings.Contains(err.Error(), "plugin.image@1.0.0") || !strings.Contains(err.Error(), "new plugin version") {
				t.Fatalf("missing actionable version conflict: %v", err)
			}
		})
	}
	h.RestartPanel(t)
	r := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.image/1.0.0/index.html", nil, nil, nil)
	defer r.Body.Close()
	if b, err := io.ReadAll(r.Body); err != nil || string(b) != "first" {
		t.Fatalf("failed startup changed the registered asset: %q, %v", b, err)
	}
}

func TestPanel_BootstrapPluginsDir_IdempotentBuiltinsAndAssets(t *testing.T) {
	bootDir := t.TempDir()
	writePkg := func(pluginID, version, htmlContent string) {
		t.Helper()
		verDir := filepath.Join(bootDir, pluginID, version)
		webDir := filepath.Join(verDir, "web", "report-viewer")
		if err := os.MkdirAll(webDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", webDir, err)
		}
		m := demoPackageManifestJSON(t, pluginID, version, map[string]any{
			"report_viewer": map[string]any{
				"entry":      "report-viewer/index.html",
				"mode":       "augment",
				"needs_wasm": false,
			},
		})
		if err := os.WriteFile(filepath.Join(verDir, "manifest.json"), m, 0o644); err != nil {
			t.Fatalf("write manifest.json: %v", err)
		}
		// Must be hard-ignored on Panel.
		if err := os.WriteFile(filepath.Join(verDir, "runtime.json"), []byte(`{"command":"./never-read"}`), 0o644); err != nil {
			t.Fatalf("write runtime.json: %v", err)
		}
		if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte(htmlContent), 0o644); err != nil {
			t.Fatalf("write index.html: %v", err)
		}
		if err := os.WriteFile(filepath.Join(webDir, "app.js"), []byte("export const v = '"+version+"';"), 0o644); err != nil {
			t.Fatalf("write app.js: %v", err)
		}
	}

	writePkg("plugin.boot_demo", "1.0.0", "<!doctype html><html><body>boot-v100</body></html>")

	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.BootstrapPluginsDir = bootDir
	}))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// The retired identity must not be available to authors, even by direct request.
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Essay", "plugin_id": "builtin.short_answer", "plugin_version": "1.0.0",
	}), http.StatusBadRequest, nil)

	// 1. Builtins and directory plugin.boot_demo@1.0.0 are registered & enabled.
	for _, tc := range []struct {
		id         string
		wantWidget string
	}{
		{"builtin.objective", "form"},
		{"builtin.subjective", "markdown_editor"},
		{"plugin.boot_demo", "form"},
	} {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/plugins/"+tc.id+"/ui-descriptor?version=1.0.0", nil)
		var desc struct {
			PluginID        string                    `json:"plugin_id"`
			ResolvedVersion string                    `json:"resolved_version"`
			UISchema        map[string]map[string]any `json:"ui_schema"`
		}
		responseJSON(t, resp, http.StatusOK, &desc)
		if desc.PluginID != tc.id || desc.ResolvedVersion != "1.0.0" {
			t.Fatalf("unexpected bootstrapped descriptor for %s: %+v", tc.id, desc)
		}
		if desc.UISchema["answer_input"]["widget"] != tc.wantWidget {
			t.Fatalf("%s answer_input.widget = %v, want %q", tc.id, desc.UISchema["answer_input"]["widget"], tc.wantWidget)
		}
	}

	// Verify static assets from web/ are hosted and runtime.json is 404.
	rHTML := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.boot_demo/1.0.0/report-viewer/index.html", nil, nil, nil)
	bodyHTML, _ := io.ReadAll(rHTML.Body)
	rHTML.Body.Close()
	if rHTML.StatusCode != http.StatusOK || string(bodyHTML) != "<!doctype html><html><body>boot-v100</body></html>" {
		t.Fatalf("unexpected bootstrapped asset response: status=%d body=%q", rHTML.StatusCode, string(bodyHTML))
	}
	rRuntime := h.RawRequest(t, http.MethodGet, "/plugin-assets/plugin.boot_demo/1.0.0/runtime.json", nil, nil, nil)
	rRuntime.Body.Close()
	if rRuntime.StatusCode != http.StatusNotFound {
		t.Fatalf("runtime.json MUST NOT be hosted, got %d", rRuntime.StatusCode)
	}

	countRegisteredAudits := func(c *testkit.CookieClient) int {
		t.Helper()
		resp := c.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=plugin.registered", nil)
		var out struct {
			AuditLogs []map[string]any `json:"audit_logs"`
		}
		responseJSON(t, resp, http.StatusOK, &out)
		return len(out.AuditLogs)
	}
	if got := countRegisteredAudits(admin); got != 3 {
		t.Fatalf("expected 3 plugin.registered audit entries on first bootstrap, got %d", got)
	}

	// 2. Restart Panel with the same BootstrapPluginsDir -> MUST succeed idempotently with zero errors & no duplicate audits.
	h.RestartPanel(t)
	admin = h.Login(t, h.AdminUsername, h.AdminPassword)
	if got := countRegisteredAudits(admin); got != 3 {
		t.Fatalf("expected still 3 plugin.registered audit entries after idempotent restart, got %d", got)
	}

	// 3. Add a new version 1.1.0 to the bootstrap directory and restart -> imports ONLY 1.1.0 and ^1.0.0 resolves to 1.1.0.
	writePkg("plugin.boot_demo", "1.1.0", "<!doctype html><html><body>boot-v110</body></html>")
	h.RestartPanel(t)
	admin = h.Login(t, h.AdminUsername, h.AdminPassword)
	if got := countRegisteredAudits(admin); got != 4 {
		t.Fatalf("expected 4 plugin.registered audit entries after adding 1.1.0, got %d", got)
	}
	respUp := admin.DoJSON(t, http.MethodGet, "/api/v1/plugins/plugin.boot_demo/ui-descriptor?version=1.0.0", nil)
	var descUp struct {
		ResolvedVersion string `json:"resolved_version"`
	}
	responseJSON(t, respUp, http.StatusOK, &descUp)
	if descUp.ResolvedVersion != "1.1.0" {
		t.Fatalf("expected ^1.0.0 to resolve to newly bootstrapped 1.1.0, got %q", descUp.ResolvedVersion)
	}
}
