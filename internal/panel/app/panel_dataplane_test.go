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

	registerRealObjectiveManifest(t, admin)
	f := scheduleFixtureFor(h, admin)
	node := f.node(t, "data-plane-node")
	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Data-plane dataset", "statement_md": "What is 2 + 2?", "visibility": "public", "plugin_id": "builtin.objective",
		"plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4"),
	}), http.StatusCreated)
	problem := created["problem"].(map[string]any)["id"].(string)
	dataset := scheduleJSON(t, doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+problem+"/dataset",
		buildTestTar(t, map[string]string{"01.in": "0123456789abcdef"}), map[string]string{
			httpapi.CSRFHeaderName: admin.CSRFToken, "Content-Type": "application/x-tar",
		}, []*http.Cookie{admin.SessionCookie}), http.StatusCreated)
	if dataset["dataset_digest"] != dsA.DatasetDigest {
		t.Fatalf("published dataset does not match the range fixture: %v", dataset)
	}
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problem+"/publish", nil), http.StatusCreated)
	evaluation, _ := scheduleSubmit(t, student, problem)
	dispatch := scheduleReceive(t, f.dispatches)
	nodeToken := dispatch.GetDataAccessToken()
	nodeURL := h.BaseURL() + "/data/v1/nodes/" + node.NodeID().String()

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
	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/uploads/attachments/"+attachSHA, nil, map[string]string{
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
	if r.StatusCode != http.StatusForbidden || code != httpapi.CodeForbidden {
		t.Fatalf("expected 403 FORBIDDEN without disclosing an artifact for an unauthorized submission, got %d %s", r.StatusCode, code)
	}

	// 6. Node Staging Commit & Node Remote Upload (PUT/HEAD) + Cross-Node Denial.
	nodeStageDir := filepath.Join(h.StorageDir, "staging", node.NodeID().String())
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
		"staged_path":     "../escape.bin",
		"expected_sha256": stagedSHA,
	})
	r = doRawDataReq(t, http.MethodPost, nodeURL+"/staging/commit", badStageBody, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on staging path traversal, got %d", r.StatusCode)
	}

	// Valid staging commit for node-1 under default single-node Panel config (zero-copy, no copy fallback).
	commitBody2, _ := json.Marshal(map[string]any{
		"staged_path":     "artifact.log",
		"expected_sha256": stagedSHA,
		"expected_size":   len(stagedBytes),
		"media_type":      "text/plain",
	})
	r = doRawDataReq(t, http.MethodPost, nodeURL+"/staging/commit", commitBody2, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	var stageResp struct {
		SHA256         string `json:"sha256"`
		SizeBytes      int64  `json:"size_bytes"`
		FellBackToCopy bool   `json:"fell_back_to_copy"`
	}
	_ = json.NewDecoder(r.Body).Decode(&stageResp)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on valid staging commit, got %d", r.StatusCode)
	}
	if stageResp.SHA256 != stagedSHA || stageResp.SizeBytes != int64(len(stagedBytes)) {
		t.Fatalf("unexpected staging commit response: %+v", stageResp)
	}
	if stageResp.FellBackToCopy {
		t.Fatalf("expected same-volume zero-copy staging by default (fell_back_to_copy=false), got true")
	}

	// Remote node PUT + HEAD with quota check (MaxReportAttachment = 256 in this test).
	remotePayload := []byte("remote-node-blob-bytes")
	remoteSHA := testSHA256(remotePayload)

	r = doRawDataReq(t, http.MethodHead, nodeURL+"/blobs/"+remoteSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on HEAD before upload, got %d", r.StatusCode)
	}

	oversizedReport := bytes.Repeat([]byte("Z"), 300)
	r = doRawDataReq(t, http.MethodPut, nodeURL+"/blobs/"+testSHA256(oversizedReport), oversizedReport, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusRequestEntityTooLarge || code != httpapi.CodeQuotaExceeded {
		t.Fatalf("expected 413 QUOTA_EXCEEDED on oversized report blob PUT, got %d %s", r.StatusCode, code)
	}

	r = doRawDataReq(t, http.MethodPut, nodeURL+"/blobs/"+remoteSHA, remotePayload, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on valid node PUT, got %d", r.StatusCode)
	}

	r = doRawDataReq(t, http.MethodHead, nodeURL+"/blobs/"+remoteSHA, nil, map[string]string{
		"Authorization": "Bearer " + nodeToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on HEAD after upload, got %d", r.StatusCode)
	}

	// The still-unexpired token stops working when its exact Work Unit is canceled.
	cancel := admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evaluation+"/cancel", nil)
	cancel.Body.Close()
	if cancel.StatusCode != http.StatusOK {
		t.Fatalf("cancel evaluation: %d", cancel.StatusCode)
	}
	for _, endpoint := range []string{nodeURL + "/blobs/" + remoteSHA, h.BaseURL() + "/data/v1/datasets/" + dsA.DatasetDigest + "/manifest"} {
		r = doRawDataReq(t, http.MethodHead, endpoint, nil, map[string]string{"Authorization": "Bearer " + nodeToken}, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("canceled lease token stayed authorized: %d", r.StatusCode)
		}
	}

	// 7. Token expiration via FakeClock: advancing past sim_data_* TTL causes 401 on /data/v1/ endpoints.
	_, _ = scheduleSubmit(t, student, problem)
	dispatch2 := scheduleReceive(t, f.dispatches)
	expiringToken := dispatch2.GetDataAccessToken()

	r = doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsA.DatasetDigest+"/manifest", nil, map[string]string{
		"Authorization": "Bearer " + expiringToken,
	}, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 before data token expiry, got %d", r.StatusCode)
	}

	h.Clock.Advance(11 * time.Minute)
	for _, tc := range []struct {
		method string
		url    string
	}{
		{http.MethodGet, h.BaseURL() + "/data/v1/datasets/" + dsA.DatasetDigest + "/manifest"},
		{http.MethodHead, nodeURL + "/blobs/" + remoteSHA},
	} {
		r = doRawDataReq(t, tc.method, tc.url, nil, map[string]string{
			"Authorization": "Bearer " + expiringToken,
		}, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 after sim_data_* token expiry on %s %s, got %d", tc.method, tc.url, r.StatusCode)
		}
	}
}

func TestDataPlane_GCDeletingRaceOverHTTP_PanelRestartCrashRecovery_AndAdminPrune(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.DisableBackgroundGC = true
	}))
	ctx := context.Background()
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Stage an unreferenced object and drive the operator/human HTTP boundaries.
	orphanBytes := []byte("http-gc-deleting-race-payload")
	orphanSHA := testSHA256(orphanBytes)
	if _, err := h.Panel.BlobService().PutBlob(ctx, bytes.NewReader(orphanBytes), blobstore.PutOptions{}); err != nil {
		t.Fatal(err)
	}

	// Advance past 1h grace period and execute Phase 1 ONLY (status='deleting', file still on disk).
	h.Clock.Advance(2 * time.Hour)
	marked, err := h.Panel.BlobGC().RunMarkPhase(ctx)
	if err != nil || len(marked) != 1 || marked[0] != orphanSHA {
		t.Fatalf("expected [%s] marked deleting, got marked=%v err=%v", orphanSHA, marked, err)
	}

	// Obtain a live node lease token to test Node HTTP PUT and HEAD against the deleting blob.
	admin = h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	f := scheduleFixtureFor(h, admin)
	gcNode := f.node(t, "gc-race-node")
	gcProblem := f.publish(t, admin)
	_, _ = scheduleSubmit(t, admin, gcProblem)
	gcDispatch := scheduleReceive(t, f.dispatches)
	gcNodeToken := gcDispatch.GetDataAccessToken()
	gcNodeURL := h.BaseURL() + "/data/v1/nodes/" + gcNode.NodeID().String()

	// Node HTTP PUT against a deleting blob MUST return 409 BLOB_DELETING_RETRY.
	r := doRawDataReq(t, http.MethodPut, gcNodeURL+"/blobs/"+orphanSHA, orphanBytes, map[string]string{
		"Authorization": "Bearer " + gcNodeToken,
	}, nil)
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || code != httpapi.CodeBlobDeletingRetry {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY on node PUT during deleting, got %d %s", r.StatusCode, code)
	}

	// Node HTTP HEAD against a deleting blob MUST return 409 BLOB_DELETING_RETRY with Retry-After.
	r = doRawDataReq(t, http.MethodHead, gcNodeURL+"/blobs/"+orphanSHA, nil, map[string]string{
		"Authorization": "Bearer " + gcNodeToken,
	}, nil)
	headCode := r.Header.Get("X-Error-Code")
	headRetryAfter := r.Header.Get("Retry-After")
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || headCode != httpapi.CodeBlobDeletingRetry || headRetryAfter == "" {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY with Retry-After on node HEAD during deleting, got status=%d X-Error-Code=%q Retry-After=%q", r.StatusCode, headCode, headRetryAfter)
	}

	// Node staging/commit against a deleting blob MUST return 409 BLOB_DELETING_RETRY with Retry-After: 1
	// AND preserve the staged file on disk so retrying with the same staged_path succeeds after GC finishes.
	gcStageDir := filepath.Join(h.StorageDir, "staging", gcNode.NodeID().String())
	if err := os.MkdirAll(gcStageDir, 0o755); err != nil {
		t.Fatalf("mkdir gc staging dir: %v", err)
	}
	gcStagedFile := filepath.Join(gcStageDir, "retry-stage.bin")
	if err := os.WriteFile(gcStagedFile, orphanBytes, 0o644); err != nil {
		t.Fatalf("write gc staged file: %v", err)
	}
	stageRetryBody, _ := json.Marshal(map[string]any{
		"staged_path":     "retry-stage.bin",
		"expected_sha256": orphanSHA,
		"expected_size":   len(orphanBytes),
		"media_type":      "application/octet-stream",
	})
	r = doRawDataReq(t, http.MethodPost, gcNodeURL+"/staging/commit", stageRetryBody, map[string]string{
		"Authorization": "Bearer " + gcNodeToken,
		"Content-Type":  "application/json",
	}, nil)
	stageRetryAfter := r.Header.Get("Retry-After")
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || code != httpapi.CodeBlobDeletingRetry || stageRetryAfter != "1" {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY with Retry-After: 1 on staging/commit during deleting, got status=%d code=%s Retry-After=%q", r.StatusCode, code, stageRetryAfter)
	}
	if _, err := os.Stat(gcStagedFile); err != nil {
		t.Fatalf("expected staged file preserved on disk after 409 BLOB_DELETING_RETRY, stat err=%v", err)
	}

	// A human attachment upload of the same digest must not revive a deleting blob.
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
	r = doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", orphanBytes, map[string]string{
		httpapi.CSRFHeaderName: admin.CSRFToken,
	}, []*http.Cookie{admin.SessionCookie})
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

func TestDataPlane_StagingCommitRetryAfterDeletingSweepPreservesSourceFile(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.DisableBackgroundGC = true
	}))
	ctx := context.Background()
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Seed an orphan blob and mark it 'deleting' (Phase 1 only).
	payload := []byte("http-staging-commit-retry-after-deleting")
	digest := testSHA256(payload)
	if _, err := h.Panel.BlobService().PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{}); err != nil {
		t.Fatalf("seed blob: %v", err)
	}
	h.Clock.Advance(2 * time.Hour)
	marked, err := h.Panel.BlobGC().RunMarkPhase(ctx)
	if err != nil || len(marked) != 1 || marked[0] != digest {
		t.Fatalf("expected [%s] marked deleting, got marked=%v err=%v", digest, marked, err)
	}

	// Obtain a live node lease token.
	admin = h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	f := scheduleFixtureFor(h, admin)
	node := f.node(t, "staging-retry-node")
	problem := f.publish(t, admin)
	_, _ = scheduleSubmit(t, admin, problem)
	dispatch := scheduleReceive(t, f.dispatches)
	nodeToken := dispatch.GetDataAccessToken()
	nodeURL := h.BaseURL() + "/data/v1/nodes/" + node.NodeID().String()

	// Stage the file in storage/staging/<node_id>/artifact.bin.
	stageDir := filepath.Join(h.StorageDir, "staging", node.NodeID().String())
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatalf("mkdir staging dir: %v", err)
	}
	stagedFile := filepath.Join(stageDir, "artifact.bin")
	if err := os.WriteFile(stagedFile, payload, 0o644); err != nil {
		t.Fatalf("write staged file: %v", err)
	}

	reqBody, _ := json.Marshal(map[string]any{
		"staged_path":     "artifact.bin",
		"expected_sha256": digest,
		"expected_size":   len(payload),
		"media_type":      "application/octet-stream",
	})

	// 1. First staging/commit while digest is 'deleting' -> 409 BLOB_DELETING_RETRY with Retry-After: 1.
	r := doRawDataReq(t, http.MethodPost, nodeURL+"/staging/commit", reqBody, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	retryAfter := r.Header.Get("Retry-After")
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || code != httpapi.CodeBlobDeletingRetry || retryAfter != "1" {
		t.Fatalf("expected 409 BLOB_DELETING_RETRY with Retry-After: 1, got status=%d code=%s Retry-After=%q", r.StatusCode, code, retryAfter)
	}

	// Staged source file MUST still exist on disk.
	if _, err := os.Stat(stagedFile); err != nil {
		t.Fatalf("staged source file missing after 409 BLOB_DELETING_RETRY: %v", err)
	}

	// 2. Finish GC sweep so the 'deleting' row and old disk file are cleaned up.
	gcResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil)
	var gcStats blobstore.GCSweepStats
	_ = json.NewDecoder(gcResp.Body).Decode(&gcStats)
	gcResp.Body.Close()
	if gcResp.StatusCode != http.StatusOK || gcStats.DeletedBlobs != 1 {
		t.Fatalf("expected GC sweep to delete 1 blob, status=%d stats=%+v", gcResp.StatusCode, gcStats)
	}

	// 3. Retry staging/commit with the EXACT same staged_path -> succeeds zero-copy (201, fell_back_to_copy=false).
	r = doRawDataReq(t, http.MethodPost, nodeURL+"/staging/commit", reqBody, map[string]string{
		"Authorization": "Bearer " + nodeToken,
		"Content-Type":  "application/json",
	}, nil)
	var stageResp struct {
		SHA256         string `json:"sha256"`
		SizeBytes      int64  `json:"size_bytes"`
		FellBackToCopy bool   `json:"fell_back_to_copy"`
	}
	_ = json.NewDecoder(r.Body).Decode(&stageResp)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on staging/commit retry after GC sweep, got %d", r.StatusCode)
	}
	if stageResp.SHA256 != digest || stageResp.SizeBytes != int64(len(payload)) || stageResp.FellBackToCopy {
		t.Fatalf("unexpected staging/commit retry response: %+v", stageResp)
	}
	if _, err := os.Stat(stagedFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged file removed after successful retry, stat err=%v", err)
	}

	// 4. Verify blob is readable with matching SHA-256.
	rc, _, _, err := h.Panel.BlobService().OpenBlob(ctx, digest)
	if err != nil {
		t.Fatalf("OpenBlob after staging retry: %v", err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	if !bytes.Equal(got, payload) || testSHA256(got) != digest {
		t.Fatalf("blob content mismatch after staging retry: got %q sha=%s want=%s", string(got), testSHA256(got), digest)
	}
}

func TestDataPlane_DatasetExportFailsClosedWithoutAudit(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	ctx := context.Background()
	const datasetContents = "audited dataset bytes"
	dataset, err := h.Panel.BlobService().CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "input.txt", Mode: 0o644, Reader: bytes.NewBufferString(datasetContents)},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatal(err)
	}
	base := h.BaseURL() + "/data/v1/datasets/" + dataset.DatasetDigest
	if _, err := h.DB.Pool.Exec(ctx, `ALTER TABLE audit_logs ADD CHECK (action <> 'problem.dataset_downloaded') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/manifest", "/blobs/" + dataset.Manifest.Entries[0].SHA256} {
		r := doRawDataReq(t, http.MethodGet, base+suffix, nil, nil, []*http.Cookie{admin.SessionCookie})
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.StatusCode != http.StatusInternalServerError ||
			bytes.Contains(body, []byte(datasetContents)) || bytes.Contains(body, dataset.ManifestJSON) {
			t.Fatalf("export with unavailable audit: status=%d err=%v body=%q", r.StatusCode, err, body)
		}
	}
}

func TestPanel_BackgroundGCWorker_SweepsOrphansAutomaticallyOnClockAdvance(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.GCInterval = 10 * time.Minute
		cfg.GCGracePeriod = time.Hour
	}))
	h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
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
