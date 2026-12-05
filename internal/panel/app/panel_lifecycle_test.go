package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func testPanelConfig(t *testing.T, dsn string) config.PanelConfig {
	t.Helper()
	cfg := config.DefaultPanelConfig()
	cfg.DatabaseURL = dsn
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.ControlAddr = "127.0.0.1:0"
	cfg.OpsAddr = "127.0.0.1:0"
	cfg.LocalInsecureTransport = true
	cfg.StorageDir = t.TempDir()
	return cfg
}

func TestPanel_SingleActiveAdvisoryLock_AndGracefulTakeover(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))

	p1, err := app.NewPanel(testPanelConfig(t, tdb.DSN), app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel p1: %v", err)
	}
	ctx := context.Background()
	if err := p1.Start(ctx); err != nil {
		t.Fatalf("Start p1: %v", err)
	}
	p1Stopped := false
	t.Cleanup(func() {
		if !p1Stopped {
			_ = p1.Shutdown(context.Background())
		}
	})

	// Second Panel instance against the same DB MUST fail fast with ErrAdvisoryLockHeld.
	p2, err := app.NewPanel(testPanelConfig(t, tdb.DSN), app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel p2: %v", err)
	}
	start := time.Now()
	err = p2.Start(ctx)
	if !errors.Is(err, store.ErrAdvisoryLockHeld) {
		t.Fatalf("expected ErrAdvisoryLockHeld when starting second panel, got: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("expected fast fail on advisory lock contention, took %v", time.Since(start))
	}

	// First instance must remain healthy and ready.
	resp, err := http.Get("http://" + p1.OpsAddr() + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz on p1: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected p1 /readyz 200, got %d", resp.StatusCode)
	}

	// Graceful shutdown of p1 releases the lock and stops accepting new requests.
	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p1.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown p1: %v", err)
	}
	p1Stopped = true

	// A new Panel instance can immediately take over the same database.
	p3, err := app.NewPanel(testPanelConfig(t, tdb.DSN), app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel p3: %v", err)
	}
	if err := p3.Start(ctx); err != nil {
		t.Fatalf("Start p3 after p1 shutdown failed: %v", err)
	}
	defer p3.Shutdown(context.Background())

	resp3, err := http.Get("http://" + p3.OpsAddr() + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz on p3: %v", err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected p3 /readyz 200, got %d", resp3.StatusCode)
	}
}
func TestPanel_StopsServingAfterSingleActiveConnectionLoss(t *testing.T) {
	db := testkit.NewTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := testPanelConfig(t, db.DSN)
	p, err := app.NewPanel(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })
	addrs := []string{p.HTTPAddr(), p.ControlAddr(), p.OpsAddr()}

	// End only the dedicated lock session; pooled SQL and the database stay available.
	var terminated bool
	err = db.Pool.QueryRow(ctx, `SELECT pg_terminate_backend(pid, 1000)
		FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND ((classid::bigint << 32) | objid::bigint) = $1`, store.PanelSingleActiveLockKey).Scan(&terminated)
	if err != nil || !terminated {
		t.Fatalf("terminate Panel lock session: terminated=%v err=%v", terminated, err)
	}
	for _, addr := range addrs {
		for {
			conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
			if err != nil {
				break
			}
			conn.Close()
			select {
			case <-ctx.Done():
				t.Fatalf("listener %s still accepting connections after lock loss", addr)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- p.Shutdown(ctx) }()
	}
	for range 2 {
		if err := <-done; !errors.Is(err, app.ErrAdvisoryLockLost) {
			t.Fatalf("Shutdown lost the fatal lock error: %v", err)
		}
	}
	replacement, err := app.NewPanel(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := replacement.Start(ctx); err != nil {
		t.Fatalf("replacement Panel could not take over: %v", err)
	}
	t.Cleanup(func() { _ = replacement.Shutdown(context.Background()) })
}

func TestPanel_ThreePortIsolation_AndReadinessProbes(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))

	p, err := app.NewPanel(testPanelConfig(t, tdb.DSN), app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel: %v", err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Shutdown(context.Background())

	// All 3 listener addresses must be distinct.
	httpAddr := p.HTTPAddr()
	ctrlAddr := p.ControlAddr()
	opsAddr := p.OpsAddr()
	if httpAddr == "" || ctrlAddr == "" || opsAddr == "" {
		t.Fatalf("expected all 3 ports bound, got http=%q ctrl=%q ops=%q", httpAddr, ctrlAddr, opsAddr)
	}
	if httpAddr == ctrlAddr || httpAddr == opsAddr || ctrlAddr == opsAddr {
		t.Fatalf("expected 3 physically separate ports, got http=%q ctrl=%q ops=%q", httpAddr, ctrlAddr, opsAddr)
	}

	// Control port is reachable via TCP.
	conn, err := net.DialTimeout("tcp", ctrlAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("expected control port %s to accept connections: %v", ctrlAddr, err)
	}
	conn.Close()

	// Ops /healthz returns 200 OK.
	resp, err := http.Get("http://" + opsAddr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200, got %d", resp.StatusCode)
	}

	// Ops /readyz returns 200 OK with postgres & advisory_lock checks.
	resp, err = http.Get("http://" + opsAddr + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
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
		t.Fatalf("expected /readyz 200, got %d", resp.StatusCode)
	}
	if readyBody.Checks["postgres"] != "ok" || readyBody.Checks["advisory_lock"] != "ok" {
		t.Fatalf("expected postgres and advisory_lock checks ok, got %+v", readyBody.Checks)
	}

	// Isolation: /readyz and /healthz MUST NOT be exposed on Business HTTP port.
	resp, err = http.Get("http://" + httpAddr + "/readyz")
	if err != nil {
		t.Fatalf("GET business /readyz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected business port /readyz to return 404, got %d", resp.StatusCode)
	}

	// Isolation: /api/v1/auth/me MUST NOT be exposed on Ops port.
	resp, err = http.Get("http://" + opsAddr + "/api/v1/auth/me")
	if err != nil {
		t.Fatalf("GET ops /api/v1/auth/me: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected ops port /api/v1/auth/me to return 404, got %d", resp.StatusCode)
	}

	// Simulate PostgreSQL query pool unavailability while the dedicated advisory lock stays intact:
	// /healthz MUST remain 200 (process alive), while /readyz actively probes PostgreSQL and returns 503.
	p.Pool().Close()

	resp, err = http.Get("http://" + opsAddr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz with unavailable DB pool: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /healthz 200 when DB pool fails, got %d", resp.StatusCode)
	}

	resp, err = http.Get("http://" + opsAddr + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz with unavailable DB pool: %v", err)
	}
	var degraded struct {
		Status string            `json:"status"`
		Code   string            `json:"code"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&degraded); err != nil {
		resp.Body.Close()
		t.Fatalf("decode degraded /readyz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 when PostgreSQL pool check fails, got %d body=%+v", resp.StatusCode, degraded)
	}
	if degraded.Status != "not_ready" || !strings.HasPrefix(degraded.Checks["postgres"], "fail:") || degraded.Checks["advisory_lock"] != "ok" {
		t.Fatalf("expected postgres check unhealthy and advisory_lock ok, got %+v", degraded)
	}
}
