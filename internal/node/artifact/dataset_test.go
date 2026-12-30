package artifact_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"simulsys/internal/node/artifact"
)

func TestRemoteDatasetRejectsCorruptionAndPinsVerifiedFiles(t *testing.T) {
	const content = "sample"
	blob := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	manifest := fmt.Sprintf(`{"format_version":1,"entries":[{"path":"cases/1.in","sha256":"%s","size":6,"mode":"0644"}]}`, blob)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer scoped" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/data/v1/datasets/" + digest + "/manifest":
			fmt.Fprint(w, manifest)
		case "/data/v1/datasets/" + digest + "/blobs/" + blob:
			if reads.Add(1) == 1 {
				fmt.Fprint(w, "broken")
				return
			}
			fmt.Fprint(w, content)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	manager := artifact.NewManager(artifact.Config{HTTPClient: server.Client()})
	work := t.TempDir()
	acquire := func() (string, func(), error) {
		return manager.AcquireDataset(t.Context(), work, digest, server.URL, "scoped")
	}
	if _, _, err := acquire(); !errors.Is(err, artifact.ErrDigestMismatch) {
		t.Fatalf("corrupt dataset: %v", err)
	}
	if files, err := os.ReadDir(work); err != nil || len(files) != 0 {
		t.Fatalf("failed download retained partial content: %v, %v", files, err)
	}
	first, release, err := acquire()
	if err != nil {
		t.Fatal(err)
	}
	second, unpin, err := acquire()
	if err != nil || second != first || reads.Load() != 2 {
		t.Fatalf("verified dataset not reused: %q, %q, %v", first, second, err)
	}
	release()
	manager.DropIdleDatasets()
	if data, err := os.ReadFile(filepath.Join(second, "cases", "1.in")); err != nil || string(data) != content {
		t.Fatalf("in-flight reader lost file: %q, %v", data, err)
	}
	unpin()
	manager.DropIdleDatasets()
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatalf("idle dataset not removed: %v", err)
	}
}
