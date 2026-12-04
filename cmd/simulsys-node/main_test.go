package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"simulsys/internal/testkit"
)

func TestNodeCLI_Enroll_Readyz_AndGracefulSIGTERM(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	tokResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "cli-node-test",
	})
	var issued struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&issued); err != nil {
		tokResp.Body.Close()
		t.Fatalf("decode enrollment token: %v", err)
	}
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("issue enrollment token failed: %d", tokResp.StatusCode)
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	startedCh := make(chan string, 1)
	errCh := make(chan error, 1)

	go func() {
		errCh <- runWithHooks(runCtx, []string{
			"--panel-addr", h.ControlAddr(),
			"--ops-addr", "127.0.0.1:0",
			"--work-dir", t.TempDir(),
			"--node-name", "cli-judge-node",
			"--enrollment-token", issued.EnrollmentToken,
			"--local-insecure-transport",
			"--min-free-disk-bytes", "1024",
		}, func(opsAddr string) {
			startedCh <- opsAddr
		})
	}()

	var opsAddr string
	select {
	case opsAddr = <-startedCh:
	case err := <-errCh:
		t.Fatalf("simulsys-node exited unexpectedly: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for simulsys-node to start")
	}

	// Wait until /readyz returns 200 OK.
	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + opsAddr + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		cancelRun()
		t.Fatal("simulsys-node /readyz did not become 200 OK")
	}

	// Verify /healthz returns 200 OK.
	hz, err := http.Get("http://" + opsAddr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	hz.Body.Close()
	if hz.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", hz.StatusCode)
	}

	// Simulate SIGTERM via context cancellation -> clean drain & exit.
	cancelRun()
	if err := <-errCh; err != nil {
		t.Fatalf("expected nil error on graceful SIGTERM drain, got: %v", err)
	}
}
