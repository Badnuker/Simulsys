package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func TestCLI_Migrate_BootstrapAdmin_SkipAutoMigrate_AndGracefulStop(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	ctx := context.Background()

	// 1. `simulsys-panel --skip-auto-migrate` starts without running migrations and stops cleanly on context cancel (SIGTERM).
	runCtx, cancelRun := context.WithCancel(ctx)
	startedCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- runWithHooks(runCtx, []string{
			"--skip-auto-migrate",
			"--database-url", tdb.DSN,
			"--http-addr", "127.0.0.1:0",
			"--control-addr", "127.0.0.1:0",
			"--ops-addr", "127.0.0.1:0",
			"--local-insecure-transport",
		}, func(opsAddr string) {
			startedCh <- opsAddr
		})
	}()

	var opsAddr string
	select {
	case opsAddr = <-startedCh:
	case err := <-errCh:
		t.Fatalf("panel exited unexpectedly: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for panel to start")
	}

	// Verify /readyz is 200 and schema_migrations does NOT exist yet.
	resp, err := http.Get("http://" + opsAddr + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected /readyz 200, got %d", resp.StatusCode)
	}

	var exists bool
	if err := tdb.Pool.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatalf("check schema_migrations: %v", err)
	}
	if exists {
		t.Fatal("expected --skip-auto-migrate to skip migrations")
	}

	// Concurrent second invocation MUST fail fast with ErrAdvisoryLockHeld.
	err2 := run(ctx, []string{
		"--database-url", tdb.DSN,
		"--http-addr", "127.0.0.1:0",
		"--control-addr", "127.0.0.1:0",
		"--ops-addr", "127.0.0.1:0",
		"--local-insecure-transport",
	})
	if !errors.Is(err2, store.ErrAdvisoryLockHeld) {
		t.Fatalf("expected ErrAdvisoryLockHeld on second CLI instance, got: %v", err2)
	}

	// Simulate SIGTERM via context cancellation -> clean shutdown & lock release.
	cancelRun()
	if err := <-errCh; err != nil {
		t.Fatalf("expected nil error on graceful shutdown, got: %v", err)
	}

	// 2. `simulsys-panel migrate` runs forward migrations idempotently.
	if err := run(ctx, []string{"migrate", "--database-url", tdb.DSN}); err != nil {
		t.Fatalf("migrate #1 failed: %v", err)
	}
	if err := run(ctx, []string{"migrate", "--database-url", tdb.DSN}); err != nil {
		t.Fatalf("migrate #2 (idempotent) failed: %v", err)
	}

	// 3. `simulsys-panel bootstrap-admin` creates the first admin idempotently.
	args := []string{
		"bootstrap-admin",
		"--database-url", tdb.DSN,
		"--username", "cliadmin",
		"--email", "cliadmin@simulsys.local",
		"--password", "CliAdminPass123!",
	}
	if err := run(ctx, args); err != nil {
		t.Fatalf("bootstrap-admin #1 failed: %v", err)
	}
	if err := run(ctx, args); err != nil {
		t.Fatalf("bootstrap-admin #2 (idempotent) failed: %v", err)
	}

	var adminCount int
	if err := tdb.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE global_role = 'admin'").Scan(&adminCount); err != nil {
		t.Fatalf("count admins: %v", err)
	}
	if adminCount != 1 {
		t.Fatalf("expected exactly 1 admin after idempotent bootstrap-admin, got %d", adminCount)
	}
}
