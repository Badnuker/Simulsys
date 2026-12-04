package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/dataplane"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func testSHA256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func doRawDataReq(t *testing.T, method, url string, body []byte, headers map[string]string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, url, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do %s %s: %v", method, url, err)
	}
	return resp
}

func decodeErrCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	var env httpapi.ErrorEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	return env.Error.Code
}

func TestDataPlane_AuthIsolation_StreamingVerify_Range_Dedup_Quotas_AndStaging(t *testing.T) {
	tightQuotas := blobstore.Quotas{
		MaxDatasetFiles:         5000,
		MaxDatasetTotalBytes:    2 * 1024 * 1024 * 1024,
		MaxSubmissionAttachment: 128, // tight for fast quota test
		MaxReportAttachment:     256,
	}
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(app.WithBlobQuotas(tightQuotas)))
	ctx := context.Background()

	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Create a student user for RBAC & attachment tests.
	impResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "stu1", "email": "stu1@simulsys.local", "display_name": "Student 1", "password": "StudentPass123!", "global_role": "student"},
		},
	})
	impResp.Body.Close()
	if impResp.StatusCode != http.StatusOK && impResp.StatusCode != http.StatusCreated {
		t.Fatalf("import student failed: status %d", impResp.StatusCode)
	}
	student := h.Login(t, "stu1", "StudentPass123!")

	// Seed two datasets to verify strict dataset & blob scoping.
	dsA, err := h.Panel.BlobService().CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "01.in", Mode: 0o644, Reader: bytes.NewReader([]byte("0123456789abcdef"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatalf("CreateDataset A: %v", err)
	}
	dsB, err := h.Panel.BlobService().CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "secret.in", Mode: 0o644, Reader: bytes.NewReader([]byte("top-secret-dataset-B"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatalf("CreateDataset B: %v", err)
	}

	// Issue a scoped data token bound ONLY to node-1 and dataset A.
	nodeToken, err := h.Panel.DataTokenEngine().Issue(dataplane.TokenClaims{
		NodeID:               "node-1",
		AllowedDatasetDigest: dsA.DatasetDigest,
		AllowStagingCommit:   true,
		AllowBlobUpload:      true,
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue data token: %v", err)
	}

	// 1. Principal Isolation & Unauthenticated Rejection.
	r := doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, nil, nil)
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated /data/v1/..., got %d", r.StatusCode)
	}
	r.Body.Close()

	// Raw sim_node_* credential MUST be rejected on /data/v1/*.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, map[string]string{
		"Authorization": "Bearer sim_node_raw_secret_should_fail",
	}, nil)
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized || code != httpapi.CodePrincipalIsolation {
		t.Fatalf("expected 401 PRINCIPAL_ISOLATION_VIOLATION for sim_node_* on /data/v1, got %d %s", r.StatusCode, code)
	}

	// Scoped sim_data_* token MUST be rejected on human /api/v1/*.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/api/v1/auth/me", nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized || code != httpapi.CodePrincipalIsolation {
		t.Fatalf("expected 401 PRINCIPAL_ISOLATION_VIOLATION for sim_data_* on /api/v1, got %d %s", r.StatusCode, code)
	}

	// 2. Scoped Node Token Dataset Download + HTTP Range + Cross-Dataset / Cross-Blob Traversal Denial.
	blobASHA := dsA.Manifest.Entries[0].SHA256
	blobBSHA := dsB.Manifest.Entries[0].SHA256

	// Allowed dataset A manifest succeeds.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	manifestBody, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || !bytes.Equal(manifestBody, dsA.ManifestJSON) || testSHA256(manifestBody) != dsA.DatasetDigest {
		t.Fatalf("expected 200 canonical manifest A with matching digest, got status=%d sha=%s want=%s", r.StatusCode, testSHA256(manifestBody), dsA.DatasetDigest)
	}

	// Allowed dataset A blob with HTTP Range: bytes=2-6 -> 206 Partial Content ("23456").
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/blobs/"+blobASHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Range":         "bytes=2-6",
	}, nil)
	rangeBody, _ := io.ReadAll(r.Body)
	contentRange := r.Header.Get("Content-Range")
	r.Body.Close()
	if r.StatusCode != http.StatusPartialContent || string(rangeBody) != "23456" || contentRange != "bytes 2-6/16" {
		t.Fatalf("expected 206 bytes=2-6 '23456', got status=%d body=%q content-range=%q", r.StatusCode, string(rangeBody), contentRange)
	}

	// Out-of-bounds HTTP Range -> 416 Range Not Satisfiable.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/blobs/"+blobASHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Range":         "bytes=500-600",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416 on out-of-bounds Range, got %d", r.StatusCode)
	}

	// Cross-dataset denial (dataset B manifest & blob B via dataset A URL).
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsB.DatasetDigest+"/manifest", nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-dataset access, got %d", r.StatusCode)
	}
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/blobs/"+blobBSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for blob not in dataset A manifest, got %d", r.StatusCode)
	}

	// 3. Human Raw Dataset Download: Student denied (403), Admin allowed + Audit Log recorded.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, nil, []*http.Cookie{student.SessionCookie})
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student raw dataset download, got %d", r.StatusCode)
	}

	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, nil, []*http.Cookie{admin.SessionCookie})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin raw dataset download, got %d", r.StatusCode)
	}
	logs, err := h.Panel.AuditService().Query(ctx, store.AuditQueryFilter{Action: "problem.dataset_downloaded"})
	if err != nil || len(logs) == 0 {
		t.Fatalf("expected problem.dataset_downloaded audit log entry, got len=%d err=%v", len(logs), err)
	}

	// 4. Human Attachment Upload: CSRF enforced, SHA-256/Length verified, Dedup instant upload, 50MB quota enforced.
	attachPayload := []byte("student essay attachment")
	attachSHA := testSHA256(attachPayload)

	// Missing CSRF on Cookie POST -> 403 CSRF_INVALID.
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", attachPayload, map[string]string{
		"Content-Type": "text/plain",
	}, []*http.Cookie{student.SessionCookie})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden || code != httpapi.CodeCSRFInvalid {
		t.Fatalf("expected 403 CSRF_INVALID on cookie upload without CSRF, got %d %s", r.StatusCode, code)
	}

	// SHA-256 mismatch -> 400 VALIDATION_ERROR.
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", attachPayload, map[string]string{
		httpapi.CSRFHeaderName: student.CSRFToken,
		"X-Content-SHA256":     testSHA256([]byte("other")),
	}, []*http.Cookie{student.SessionCookie})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || code != httpapi.CodeValidationError {
		t.Fatalf("expected 400 VALIDATION_ERROR on sha256 mismatch, got %d %s", r.StatusCode, code)
	}

	// Oversized submission attachment (> 128B test quota) -> 413 QUOTA_EXCEEDED.
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", bytes.Repeat([]byte("A"), 200), map[string]string{
		httpapi.CSRFHeaderName: student.CSRFToken,
	}, []*http.Cookie{student.SessionCookie})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusRequestEntityTooLarge || code != httpapi.CodeQuotaExceeded {
		t.Fatalf("expected 413 QUOTA_EXCEEDED on oversized attachment, got %d %s", r.StatusCode, code)
	}

	// Valid upload -> 201 Created, then repeat upload -> 200 OK deduplicated=true.
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", attachPayload, map[string]string{
		httpapi.CSRFHeaderName: student.CSRFToken,
		"Content-Type":         "text/plain",
		"X-Content-SHA256":     attachSHA,
		"X-Content-Length":     strconv.Itoa(len(attachPayload)),
	}, []*http.Cookie{student.SessionCookie})
	var up1 struct {
		SHA256       string `json:"sha256"`
		SizeBytes    int64  `json:"size_bytes"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.NewDecoder(r.Body).Decode(&up1)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated || up1.SHA256 != attachSHA || up1.Deduplicated {
		t.Fatalf("upload #1 unexpected: status=%d body=%+v", r.StatusCode, up1)
	}

	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", attachPayload, map[string]string{
		httpapi.CSRFHeaderName: student.CSRFToken,
		"Content-Type":         "text/plain",
	}, []*http.Cookie{student.SessionCookie})
	var up2 struct {
		SHA256       string `json:"sha256"`
		Deduplicated bool   `json:"deduplicated"`
	}
	_ = json.NewDecoder(r.Body).Decode(&up2)
	r.Body.Close()
	if r.StatusCode != http.StatusOK || !up2.Deduplicated || up2.SHA256 != attachSHA {
		t.Fatalf("upload #2 dedup unexpected: status=%d body=%+v", r.StatusCode, up2)
	}

	// Student can download their own uploaded public attachment with HTTP Range support.
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/submissions/sub-own/artifacts/"+attachSHA, nil, map[string]string{
		"Range": "bytes=0-6",
	}, []*http.Cookie{student.SessionCookie})
	subRange, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusPartialContent || string(subRange) != "student" {
		t.Fatalf("expected 206 'student' on student attachment Range GET, got %d %q", r.StatusCode, string(subRange))
	}

	// 5. Internal report_overflow artifact MUST ALWAYS be blocked on /data/v1/submissions/{id}/artifacts/{sha256}.
	overflowRes, err := h.Panel.BlobService().PutBlobWithReference(ctx, bytes.NewReader([]byte(`{"huge":"report"}`)), blobstore.PutOptions{
		MediaType: "application/json",
	}, blobstore.ReferenceSpec{
		OwnerType: store.BlobOwnerReportOverflow,
		OwnerID:   "sub-999",
	})
	if err != nil {
		t.Fatalf("seed report_overflow: %v", err)
	}
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/submissions/sub-999/artifacts/"+overflowRes.SHA256, nil, nil, []*http.Cookie{admin.SessionCookie})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden || code != httpapi.CodeAccessDenied {
		t.Fatalf("expected 403 ACCESS_DENIED for report_overflow direct download even as Admin, got %d %s", r.StatusCode, code)
	}

	// 6. Node Staging Commit & Node Remote Upload (PUT/HEAD) + Cross-Node Denial.
	nodeStageDir := filepath.Join(h.StorageDir, "staging", "node-1")
	_ = os.MkdirAll(nodeStageDir, 0o755)
	stagedBytes := []byte("report-attachment-from-staging")
	stagedSHA := testSHA256(stagedBytes)
	_ = os.WriteFile(filepath.Join(nodeStageDir, "artifact.log"), stagedBytes, 0o644)

	// Cross-node staging commit denied (token is for node-1, path is node-2).
	commitBody, _ := json.Marshal(map[string]any{
		"staged_path":     "artifact.log",
		"expected_sha256": stagedSHA,
	})
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/nodes/node-2/staging/commit", commitBody, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-node staging commit, got %d", r.StatusCode)
	}

	// Path traversal in staging commit MUST be rejected 400.
	badStageBody, _ := json.Marshal(map[string]any{
		"staged_path": "../escape.bin",
	})
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/nodes/node-1/staging/commit", badStageBody, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on staging path traversal, got %d", r.StatusCode)
	}

	// Valid staging commit for node-1.
	commitBody2, _ := json.Marshal(map[string]any{
		"staged_path":     "artifact.log",
		"expected_sha256": stagedSHA,
		"expected_size":   len(stagedBytes),
		"media_type":      "text/plain",
		"owner_type":      store.BlobOwnerReportAttachment,
		"owner_id":        "eval-staging-1",
		"visibility":      store.BlobVisibilityPublic,
	})
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/nodes/node-1/staging/commit", commitBody2, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on valid staging commit, got %d", r.StatusCode)
	}

	// Remote node PUT + HEAD with quota check (MaxReportAttachment = 256 in this test).
	remotePayload := []byte("remote-node-blob-bytes")
	remoteSHA := testSHA256(remotePayload)

	r = doRawDataReq(t, http.MethodHead, h.BaseURL()+"/data/v1/nodes/node-1/blobs/"+remoteSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on HEAD before upload, got %d", r.StatusCode)
	}

	oversizedReport := bytes.Repeat([]byte("Z"), 300)
	r = doRawDataReq(t, http.MethodPut, h.BaseURL()+"/data/v1/nodes/node-1/blobs/"+testSHA256(oversizedReport), oversizedReport, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusRequestEntityTooLarge || code != httpapi.CodeQuotaExceeded {
		t.Fatalf("expected 413 QUOTA_EXCEEDED on oversized report blob PUT, got %d %s", r.StatusCode, code)
	}

	r = doRawDataReq(t, http.MethodPut, h.BaseURL()+"/data/v1/nodes/node-1/blobs/"+remoteSHA, remotePayload, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on valid node PUT, got %d", r.StatusCode)
	}

	r = doRawDataReq(t, http.MethodHead, h.BaseURL()+"/data/v1/nodes/node-1/blobs/"+remoteSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on HEAD after upload, got %d", r.StatusCode)
	}

	// 7. Token expiration via FakeClock.
	h.Clock.Advance(6 * time.Minute)
	r = doRawDataReq(t, http.MethodHead, h.BaseURL()+"/data/v1/nodes/node-1/blobs/"+remoteSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after scoped data token expiry, got %d", r.StatusCode)
	}
}

func TestDataPlane_GCDeletingRaceOverHTTP_PanelRestartCrashRecovery_AndAdminPrune(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.DisableBackgroundGC = true
	}))
	ctx := context.Background()
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Upload an orphan blob via node PUT.
	orphanBytes := []byte("http-gc-deleting-race-payload")
	orphanSHA := testSHA256(orphanBytes)

	issueUploadToken := func() string {
		tok, err := h.Panel.DataTokenEngine().Issue(dataplane.TokenClaims{
			NodeID:          "node-gc",
			AllowBlobUpload: true,
		}, 10*time.Minute)
		if err != nil {
			t.Fatalf("Issue token: %v", err)
		}
		return tok
	}

	r := doRawDataReq(t, http.MethodPut, h.BaseURL()+"/data/v1/nodes/node-gc/blobs/"+orphanSHA, orphanBytes, map[string]string{
		"Authorization": "Bearer " + issueUploadToken(),
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 orphan PUT, got %d", r.StatusCode)
	}

	// Advance past 1h grace period and execute Phase 1 ONLY (status='deleting', file still on disk).
	h.Clock.Advance(2 * time.Hour)
	marked, err := h.Panel.BlobGC().RunMarkPhase(ctx)
	if err != nil || len(marked) != 1 || marked[0] != orphanSHA {
		t.Fatalf("expected [%s] marked deleting, got marked=%v err=%v", orphanSHA, marked, err)
	}

	// Concurrent HTTP PUT, HEAD, and human attachment upload of the SAME sha256 MUST return 409 BLOB_DELETING_RETRY!
	tok2 := issueUploadToken()
	r = doRawDataReq(t, http.MethodPut, h.BaseURL()+"/data/v1/nodes/node-gc/blobs/"+orphanSHA, orphanBytes, map[string]string{
		"Authorization": "Bearer " + tok2,
	}, nil)
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || code != httpapi.CodeBlobDeletingRetry {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY on concurrent node PUT, got %d %s", r.StatusCode, code)
	}

	r = doRawDataReq(t, http.MethodHead, h.BaseURL()+"/data/v1/nodes/node-gc/blobs/"+orphanSHA, nil, map[string]string{
		"Authorization": "Bearer " + tok2,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on HEAD during deleting, got %d", r.StatusCode)
	}

	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", orphanBytes, map[string]string{
		httpapi.CSRFHeaderName: admin.CSRFToken,
	}, []*http.Cookie{admin.SessionCookie})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || code != httpapi.CodeBlobDeletingRetry {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY on concurrent attachment upload, got %d %s", r.StatusCode, code)
	}

	// Simulate Panel crash BEFORE Phase 2 disk deletion by restarting Panel against the exact same DB & StorageDir!
	h.RestartPanel(t)
	admin = h.Login(t, h.AdminUsername, h.AdminPassword)

	// Trigger GC via Admin HTTP API -> must automatically resume the 'deleting' row and sweep disk + DB.
	gcResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil)
	var gcStats blobstore.GCSweepStats
	_ = json.NewDecoder(gcResp.Body).Decode(&gcStats)
	gcResp.Body.Close()
	if gcResp.StatusCode != http.StatusOK || gcStats.DeletedBlobs != 1 {
		t.Fatalf("expected resumed deleting row swept after restart, status=%d stats=%+v", gcResp.StatusCode, gcStats)
	}

	// Verify file is physically gone and re-upload now succeeds!
	if _, err := h.Panel.BlobService().Backend().Stat(ctx, orphanSHA); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected physical blob file deleted, got %v", err)
	}
	r = doRawDataReq(t, http.MethodPut, h.BaseURL()+"/data/v1/nodes/node-gc/blobs/"+orphanSHA, orphanBytes, map[string]string{
		"Authorization": "Bearer " + issueUploadToken(),
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected re-upload after GC recovery to succeed 201, got %d", r.StatusCode)
	}

	// Admin prune-reports endpoint sets pruned_at tombstone and enables GC reclamation.
	bigReport, err := h.Panel.BlobService().PutBlobWithReference(ctx, bytes.NewReader(bytes.Repeat([]byte("L"), 512)), blobstore.PutOptions{}, blobstore.ReferenceSpec{
		OwnerType: store.BlobOwnerReportAttachment,
		OwnerID:   "eval-prune-http",
	})
	if err != nil {
		t.Fatalf("seed big report: %v", err)
	}
	h.Clock.Advance(2 * time.Hour)
	pruneResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/prune-reports", map[string]any{
		"min_size_bytes":     256,
		"older_than_seconds": 3600,
	})
	var pruneBody struct {
		PrunedCount int64 `json:"pruned_count"`
	}
	_ = json.NewDecoder(pruneResp.Body).Decode(&pruneBody)
	pruneResp.Body.Close()
	if pruneResp.StatusCode != http.StatusOK || pruneBody.PrunedCount != 1 {
		t.Fatalf("expected 1 report pruned, status=%d body=%+v", pruneResp.StatusCode, pruneBody)
	}

	gcResp2 := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil)
	gcResp2.Body.Close()
	if gcResp2.StatusCode != http.StatusOK {
		t.Fatalf("expected GC 200 after prune, got %d", gcResp2.StatusCode)
	}
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, bigReport.SHA256); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected pruned report blob swept, got %v", err)
	}
}

func TestPanel_BackgroundGCWorker_SweepsOrphansAutomaticallyOnClockAdvance(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.GCInterval = 10 * time.Minute
		cfg.GCGracePeriod = time.Hour
	}))
	ctx := context.Background()

	orphan, err := h.Panel.BlobService().PutBlob(ctx, bytes.NewReader([]byte("background-gc-orphan")), blobstore.PutOptions{})
	if err != nil {
		t.Fatalf("PutBlob orphan: %v", err)
	}

	// Advancing by 50 minutes fires background ticks, but orphan is still under 1h grace period -> MUST survive.
	h.Clock.Advance(50 * time.Minute)
	time.Sleep(50 * time.Millisecond)
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, orphan.SHA256); err != nil {
		t.Fatalf("expected orphan alive before 1h grace period, got %v", err)
	}

	// Advancing past 1h grace period fires the next background GC tick -> automatically sweeps orphan!
	h.Clock.Advance(20 * time.Minute)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := h.Panel.BlobService().CheckBlobStatus(ctx, orphan.SHA256)
		if errors.Is(err, blobstore.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for background GC worker to sweep expired orphan; last err=%v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
