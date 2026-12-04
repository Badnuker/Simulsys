package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/testkit"
)

func TestPanel_BlobStoreReadyz_AndDedupUpload(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	ctx := context.Background()

	// 1. /readyz MUST report postgres, advisory_lock, and blobstore all ok.
	resp := h.OpsGET(t, "/readyz")
	var readyBody struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&readyBody); err != nil {
		resp.Body.Close()
		t.Fatalf("decode /readyz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /readyz 200, got %d (%+v)", resp.StatusCode, readyBody)
	}
	if readyBody.Checks["blobstore"] != "ok" {
		t.Fatalf("expected /readyz checks.blobstore == ok, got %+v", readyBody.Checks)
	}

	// 2. Upload blob via Panel BlobService -> stored once, second upload deduplicates.
	payload := []byte("dedup content for simulsys")
	first, err := h.Panel.BlobService().PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{
		MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("PutBlob #1: %v", err)
	}
	if first.Deduplicated {
		t.Fatalf("expected first upload Deduplicated=false")
	}

	second, err := h.Panel.BlobService().PutBlob(ctx, bytes.NewReader(payload), blobstore.PutOptions{
		MediaType: "text/plain",
	})
	if err != nil {
		t.Fatalf("PutBlob #2: %v", err)
	}
	if !second.Deduplicated {
		t.Fatalf("expected second identical upload Deduplicated=true")
	}
	if second.SHA256 != first.SHA256 {
		t.Fatalf("expected matching sha256 on dedup, got %s vs %s", second.SHA256, first.SHA256)
	}

	// 3. Sabotage LocalFS storage/tmp -> /readyz MUST return 503 while /healthz stays 200.
	tmpDir := filepath.Join(h.StorageDir, "tmp")
	if err := os.RemoveAll(tmpDir); err != nil {
		t.Fatalf("remove tmpDir: %v", err)
	}
	if err := os.WriteFile(tmpDir, []byte("blocked"), 0o600); err != nil {
		t.Fatalf("replace tmpDir with file: %v", err)
	}

	healthResp := h.OpsGET(t, "/healthz")
	healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", healthResp.StatusCode)
	}

	readyResp2 := h.OpsGET(t, "/readyz")
	var readyBody2 struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	_ = json.NewDecoder(readyResp2.Body).Decode(&readyBody2)
	readyResp2.Body.Close()
	if readyResp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 when LocalFS is unwritable, got %d (%+v)", readyResp2.StatusCode, readyBody2)
	}
	if readyBody2.Checks["blobstore"] == "ok" {
		t.Fatalf("expected blobstore check failure in /readyz, got %+v", readyBody2.Checks)
	}
}
