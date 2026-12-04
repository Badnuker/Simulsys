package blobstore_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simulsys/internal/panel/blobstore"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestLocalFS_PutStream_ShardedLayout_Verify_Quota_Open_Delete_Ready(t *testing.T) {
	root := t.TempDir()
	fsStore, err := blobstore.NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	ctx := context.Background()

	// Ready check must pass on healthy writable storage dir.
	if err := fsStore.CheckReady(ctx); err != nil {
		t.Fatalf("CheckReady on healthy root: %v", err)
	}

	payload := []byte("hello simulsys content-addressed blobstore")
	wantSHA := sha256Hex(payload)

	// 1. PutStream stores at storage/blobs/<aa>/<bb>/<sha256> and returns verified digest & size.
	res, err := fsStore.PutStream(ctx, bytes.NewReader(payload), blobstore.PutOptions{
		ExpectedSHA256: wantSHA,
		ExpectedSize:   int64(len(payload)),
		MaxSize:        1024,
	})
	if err != nil {
		t.Fatalf("PutStream valid: %v", err)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("got sha256 %q, want %q", res.SHA256, wantSHA)
	}
	if res.SizeBytes != int64(len(payload)) {
		t.Fatalf("got size %d, want %d", res.SizeBytes, len(payload))
	}

	expectedPath := filepath.Join(root, "blobs", wantSHA[:2], wantSHA[2:4], wantSHA)
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected sharded blob file at %s: %v", expectedPath, err)
	}

	// 2. Open supports Read + Seek (needed for HTTP Range).
	rc, info, err := fsStore.Open(ctx, wantSHA)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if info.SizeBytes != int64(len(payload)) {
		rc.Close()
		t.Fatalf("Open info size %d, want %d", info.SizeBytes, len(payload))
	}
	if _, err := rc.Seek(6, io.SeekStart); err != nil {
		rc.Close()
		t.Fatalf("Seek: %v", err)
	}
	sub, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatalf("ReadAll after Seek: %v", err)
	}
	if string(sub) != "simulsys content-addressed blobstore" {
		t.Fatalf("got %q after seek", string(sub))
	}

	// 3. PutStream rejects SHA-256 mismatch and leaves no target blob.
	badPayload := []byte("tampered bytes")
	_, err = fsStore.PutStream(ctx, bytes.NewReader(badPayload), blobstore.PutOptions{
		ExpectedSHA256: strings.Repeat("a", 64),
	})
	if !errors.Is(err, blobstore.ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	if _, statErr := fsStore.Stat(ctx, sha256Hex(badPayload)); !errors.Is(statErr, blobstore.ErrNotFound) {
		t.Fatalf("expected mismatched payload not to be stored, stat err=%v", statErr)
	}

	// 4. PutStream rejects byte length mismatch.
	_, err = fsStore.PutStream(ctx, bytes.NewReader(badPayload), blobstore.PutOptions{
		ExpectedSize: int64(len(badPayload) + 5),
	})
	if !errors.Is(err, blobstore.ErrSizeMismatch) {
		t.Fatalf("expected ErrSizeMismatch, got %v", err)
	}

	// 5. PutStream rejects quota overflow without storing file.
	oversized := bytes.Repeat([]byte("x"), 200)
	_, err = fsStore.PutStream(ctx, bytes.NewReader(oversized), blobstore.PutOptions{
		MaxSize: 100,
	})
	if !errors.Is(err, blobstore.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}

	// 6. Delete removes file and is idempotent on ENOENT.
	if err := fsStore.Delete(ctx, wantSHA); err != nil {
		t.Fatalf("Delete first: %v", err)
	}
	if err := fsStore.Delete(ctx, wantSHA); err != nil {
		t.Fatalf("Delete second (idempotent ENOENT): %v", err)
	}
	if _, err := fsStore.Stat(ctx, wantSHA); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after Delete, got %v", err)
	}

	// 7. CheckReady fails when tmp dir is removed or replaced with a file.
	tmpDir := filepath.Join(root, "tmp")
	if err := os.RemoveAll(tmpDir); err != nil {
		t.Fatalf("remove tmpDir: %v", err)
	}
	if err := os.WriteFile(tmpDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatalf("write file over tmpDir: %v", err)
	}
	if err := fsStore.CheckReady(ctx); err == nil {
		t.Fatal("expected CheckReady to fail when tmp directory is not writable/directory")
	}
}
