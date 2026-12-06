package artifact_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/artifact"
)

type fakeDataPlane struct {
	mu           sync.Mutex
	blobs        map[string][]byte
	stagingRoot  string
	headCount    int
	putCount     int
	getCount     int
	stagingCount int
	wantToken    string
}

func newFakeDataPlane(t *testing.T, stagingRoot, token string) (*fakeDataPlane, *httptest.Server) {
	t.Helper()
	f := &fakeDataPlane{
		blobs:       make(map[string][]byte),
		stagingRoot: stagingRoot,
		wantToken:   token,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.wantToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/staging/commit") && r.Method == http.MethodPost:
			var req struct {
				StagedPath     string `json:"staged_path"`
				ExpectedSHA256 string `json:"expected_sha256"`
				ExpectedSize   int64  `json:"expected_size"`
				MediaType      string `json:"media_type"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/data/v1/nodes/"), "/")
			nodeID := parts[0]
			stagedFile := filepath.Join(f.stagingRoot, nodeID, filepath.FromSlash(req.StagedPath))
			raw, err := os.ReadFile(stagedFile)
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			sum := sha256.Sum256(raw)
			gotSHA := hex.EncodeToString(sum[:])
			if gotSHA != req.ExpectedSHA256 || int64(len(raw)) != req.ExpectedSize {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = os.Remove(stagedFile)
			f.mu.Lock()
			f.stagingCount++
			f.blobs[gotSHA] = raw
			f.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha256":            gotSHA,
				"size_bytes":        len(raw),
				"media_type":        req.MediaType,
				"deduplicated":      false,
				"fell_back_to_copy": false,
			})

		case strings.Contains(r.URL.Path, "/blobs/"):
			idx := strings.LastIndex(r.URL.Path, "/blobs/")
			digest := r.URL.Path[idx+len("/blobs/"):]
			switch r.Method {
			case http.MethodHead:
				f.mu.Lock()
				f.headCount++
				raw, ok := f.blobs[digest]
				f.mu.Unlock()
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
				w.Header().Set("X-Content-SHA256", digest)
				w.WriteHeader(http.StatusOK)

			case http.MethodPut:
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				sum := sha256.Sum256(raw)
				gotSHA := hex.EncodeToString(sum[:])
				if gotSHA != digest {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				f.mu.Lock()
				f.putCount++
				_, existed := f.blobs[gotSHA]
				f.blobs[gotSHA] = raw
				f.mu.Unlock()
				status := http.StatusCreated
				if existed {
					status = http.StatusOK
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"sha256":       gotSHA,
					"size_bytes":   len(raw),
					"media_type":   r.Header.Get("Content-Type"),
					"deduplicated": existed,
				})

			case http.MethodGet:
				f.mu.Lock()
				f.getCount++
				raw, ok := f.blobs[digest]
				f.mu.Unlock()
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
				w.Header().Set("X-Content-SHA256", digest)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestManager_ExportArtifact_HTTPHeadDedupAndPut_AndQuotas(t *testing.T) {
	ctx := context.Background()
	dp, srv := newFakeDataPlane(t, "", "sim_data_tok1")

	mgr := artifact.NewManager(artifact.Config{
		Quotas: artifact.Quotas{
			MaxReportAttachmentBytes:            128,
			MaxIntermediateBytes:                512,
			MaxEvaluationIntermediateTotalBytes: 700,
		},
	})

	taskWorkDir := t.TempDir()
	session := artifact.TaskSession{
		TaskToken:       "tok-1",
		NodeID:          "node-a",
		EvaluationID:    "eval-1",
		TaskWorkDir:     taskWorkDir,
		DataBaseURL:     srv.URL,
		DataAccessToken: "sim_data_tok1",
	}
	mgr.RegisterTask(session)
	defer mgr.UnregisterTask("tok-1")

	// 1. Export blob via HTTP: HEAD (404) -> PUT (201).
	binPath := filepath.Join(taskWorkDir, "solution.bin")
	payload := bytes.Repeat([]byte("B"), 400)
	if err := os.WriteFile(binPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	resp1, err := mgr.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-1",
		Name:       "solution.bin",
		SourcePath: binPath,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	})
	if err != nil {
		t.Fatalf("ExportArtifact #1: %v", err)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	if resp1.GetArtifact().GetSha256() != wantSHA || resp1.GetArtifact().GetSizeBytes() != 400 {
		t.Fatalf("unexpected artifact ref: %+v", resp1.GetArtifact())
	}
	if dp.headCount != 1 || dp.putCount != 1 {
		t.Fatalf("expected HEAD=1 PUT=1, got HEAD=%d PUT=%d", dp.headCount, dp.putCount)
	}

	// 2. Re-exporting identical blob within same lease hits HEAD (200) and skips PUT!
	resp2, err := mgr.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-1",
		Name:       "solution-copy.bin",
		SourcePath: binPath,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	})
	if err != nil {
		t.Fatalf("ExportArtifact #2 (HEAD dedup): %v", err)
	}
	if resp2.GetArtifact().GetSha256() != wantSHA {
		t.Fatalf("sha mismatch on dedup: %s", resp2.GetArtifact().GetSha256())
	}
	if dp.headCount != 2 || dp.putCount != 1 {
		t.Fatalf("expected HEAD=2 PUT=1 (skipped PUT on HEAD 200), got HEAD=%d PUT=%d", dp.headCount, dp.putCount)
	}

	// 3. Report attachment > MaxReportAttachmentBytes (128) is rejected BEFORE upload.
	bigReport := filepath.Join(taskWorkDir, "big.log")
	if err := os.WriteFile(bigReport, bytes.Repeat([]byte("R"), 200), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-1",
		Name:       "big.log",
		SourcePath: bigReport,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
	}); !errors.Is(err, artifact.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for oversized report_attachment, got %v", err)
	}

	// 4. Cumulative intermediate bytes exceeding 700 (400 + 350 > 700) is rejected with ErrQuotaExceeded.
	secondInterm := filepath.Join(taskWorkDir, "extra.bin")
	if err := os.WriteFile(secondInterm, bytes.Repeat([]byte("X"), 350), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-1",
		Name:       "extra.bin",
		SourcePath: secondInterm,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	}); !errors.Is(err, artifact.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for cumulative intermediate bytes, got %v", err)
	}

	// 5. Path traversal outside task_work_dir is rejected.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-1",
		Name:       "secret.txt",
		SourcePath: outside,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	}); !errors.Is(err, artifact.ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for path outside task_work_dir, got %v", err)
	}
}

func TestManager_ExportArtifact_SharedStagingZeroCopy_AndMaterializeDualMode(t *testing.T) {
	ctx := context.Background()
	stagingRoot := t.TempDir()
	blobsRoot := t.TempDir()
	dp, srv := newFakeDataPlane(t, stagingRoot, "sim_data_tok2")

	// Node A has shared staging volume.
	mgrA := artifact.NewManager(artifact.Config{
		StagingDir: stagingRoot,
	})
	workDirA := t.TempDir()
	mgrA.RegisterTask(artifact.TaskSession{
		TaskToken:       "tok-a",
		NodeID:          "node-a",
		EvaluationID:    "eval-2",
		TaskWorkDir:     workDirA,
		DataBaseURL:     srv.URL,
		DataAccessToken: "sim_data_tok2",
	})
	defer mgrA.UnregisterTask("tok-a")

	// Prepare a blob and a directory on Node A.
	blobFile := filepath.Join(workDirA, "compiled.out")
	if err := os.WriteFile(blobFile, []byte("ELF-mock-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirSrc := filepath.Join(workDirA, "build_out")
	if err := os.MkdirAll(filepath.Join(dirSrc, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirSrc, "sub", "data.txt"), []byte("hello-dir-archive"), 0o644); err != nil {
		t.Fatal(err)
	}

	blobResp, err := mgrA.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-a",
		Name:       "compiled.out",
		SourcePath: blobFile,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	})
	if err != nil {
		t.Fatalf("ExportArtifact blob via staging: %v", err)
	}
	dirResp, err := mgrA.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-a",
		Name:       "build_out",
		SourcePath: dirSrc,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	})
	if err != nil {
		t.Fatalf("ExportArtifact dir_archive via staging: %v", err)
	}
	if dp.stagingCount != 2 || dp.putCount != 0 {
		t.Fatalf("expected 2 staging commits and 0 HTTP PUTs, got staging=%d put=%d", dp.stagingCount, dp.putCount)
	}

	resolvedInputs := map[string]*simulsysv1.ArtifactRef{
		"bin": blobResp.GetArtifact(),
		"dir": dirResp.GetArtifact(),
	}

	// Node B has NO local BlobsDir -> must fetch via HTTP GET, verify SHA-256, and unpack safely.
	mgrB := artifact.NewManager(artifact.Config{})
	workDirB := t.TempDir()
	t.Cleanup(func() { _ = artifact.RemoveTree(workDirB) })
	matB, err := mgrB.MaterializeInputs(ctx, artifact.TaskSession{
		TaskToken:       "tok-b",
		NodeID:          "node-b",
		EvaluationID:    "eval-2",
		TaskWorkDir:     workDirB,
		DataBaseURL:     srv.URL,
		DataAccessToken: "sim_data_tok2",
	}, resolvedInputs)
	if err != nil {
		t.Fatalf("MaterializeInputs HTTP: %v", err)
	}
	if matB.LocalHits != 0 || matB.HTTPDownloads != 2 || dp.getCount != 2 {
		t.Fatalf("expected LocalHits=0 HTTPDownloads=2 getCount=2, got %+v getCount=%d", matB, dp.getCount)
	}
	gotBin, err := os.ReadFile(matB.Paths["bin"])
	if err != nil || string(gotBin) != "ELF-mock-binary" {
		t.Fatalf("read materialized bin: %q err=%v", string(gotBin), err)
	}
	gotDirFile, err := os.ReadFile(filepath.Join(matB.Paths["dir"], "sub", "data.txt"))
	if err != nil || string(gotDirFile) != "hello-dir-archive" {
		t.Fatalf("read materialized dir file: %q err=%v", string(gotDirFile), err)
	}

	// Node C has local :ro BlobsDir populated -> ZERO HTTP GET requests!
	for _, ref := range resolvedInputs {
		sha := ref.GetSha256()
		target := filepath.Join(blobsRoot, sha[:2], sha[2:4], sha)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, dp.blobs[sha], 0o444); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = artifact.RemoveTree(blobsRoot) })

	mgrC := artifact.NewManager(artifact.Config{BlobsDir: blobsRoot})
	workDirC := t.TempDir()
	t.Cleanup(func() { _ = artifact.RemoveTree(workDirC) })
	matC, err := mgrC.MaterializeInputs(ctx, artifact.TaskSession{
		TaskToken:       "tok-c",
		NodeID:          "node-c",
		EvaluationID:    "eval-2",
		TaskWorkDir:     workDirC,
		DataBaseURL:     srv.URL,
		DataAccessToken: "sim_data_tok2",
	}, resolvedInputs)
	if err != nil {
		t.Fatalf("MaterializeInputs local :ro: %v", err)
	}
	if matC.LocalHits != 2 || matC.HTTPDownloads != 0 || dp.getCount != 2 {
		t.Fatalf("expected LocalHits=2 HTTPDownloads=0 getCount unchanged=2, got %+v getCount=%d", matC, dp.getCount)
	}
	// Single-file blob MUST point directly to the :ro CAS file path (zero-copy!).
	wantROPath := filepath.Join(blobsRoot, blobResp.GetArtifact().GetSha256()[:2], blobResp.GetArtifact().GetSha256()[2:4], blobResp.GetArtifact().GetSha256())
	if matC.Paths["bin"] != wantROPath {
		t.Fatalf("expected zero-copy :ro path %s, got %s", wantROPath, matC.Paths["bin"])
	}

	// Malicious dir_archive downloaded over HTTP MUST be rejected with ErrInvalidArchive.
	evilBytes := buildMaliciousTarZst(t, []tar.Header{{Name: "../evil.txt", Typeflag: tar.TypeReg}}, map[string][]byte{"../evil.txt": []byte("pwn")})
	evilSum := sha256.Sum256(evilBytes)
	evilSHA := hex.EncodeToString(evilSum[:])
	dp.mu.Lock()
	dp.blobs[evilSHA] = evilBytes
	dp.mu.Unlock()
	_, err = mgrB.MaterializeInputs(ctx, artifact.TaskSession{
		TaskToken:       "tok-evil",
		NodeID:          "node-b",
		EvaluationID:    "eval-2",
		TaskWorkDir:     t.TempDir(),
		DataBaseURL:     srv.URL,
		DataAccessToken: "sim_data_tok2",
	}, map[string]*simulsysv1.ArtifactRef{
		"evil": {
			Name:      "evil.tar.zst",
			Sha256:    evilSHA,
			SizeBytes: int64(len(evilBytes)),
			Kind:      simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE,
			Purpose:   simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		},
	})
	if !errors.Is(err, artifact.ErrInvalidArchive) {
		t.Fatalf("expected ErrInvalidArchive for malicious dir_archive, got %v", err)
	}
}
