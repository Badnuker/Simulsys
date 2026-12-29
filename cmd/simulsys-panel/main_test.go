package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func TestCLI_Migrate_BootstrapAdmin_SkipAutoMigrate_AndGracefulStop(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	ctx := context.Background()

	// 1. `simulsys-panel --skip-auto-migrate` starts without running migrations and stops cleanly on context cancel (SIGTERM).
	runCtx, cancelRun := context.WithCancel(ctx)
	startedCh := make(chan string, 1)
	errCh := make(chan error, 1)
	storageDir := t.TempDir()
	go func() {
		errCh <- runWithHooks(runCtx, []string{
			"--skip-auto-migrate",
			"--database-url", tdb.DSN,
			"--http-addr", "127.0.0.1:0",
			"--control-addr", "127.0.0.1:0",
			"--ops-addr", "127.0.0.1:0",
			"--local-insecure-transport",
			"--storage-dir", storageDir,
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
		"--storage-dir", storageDir,
	})
	if !errors.Is(err2, store.ErrAdvisoryLockHeld) {
		t.Fatalf("expected ErrAdvisoryLockHeld on second CLI instance, got: %v", err2)
	}

	// Simulate SIGTERM via context cancellation -> clean shutdown & lock release.
	cancelRun()
	if err := <-errCh; err != nil {
		t.Fatalf("expected nil error on graceful shutdown, got: %v", err)
	}

	// 2. `simulsys-panel migrate` initializes the development baseline idempotently.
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

func TestCLI_ExitsWhenSingleActiveLockIsLost(t *testing.T) {
	db := testkit.NewTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	started := make(chan struct{})
	result := make(chan error, 1)
	storage := t.TempDir()
	go func() {
		result <- runWithHooks(ctx, []string{
			"--database-url", db.DSN, "--storage-dir", storage,
			"--http-addr", "127.0.0.1:0", "--control-addr", "127.0.0.1:0", "--ops-addr", "127.0.0.1:0",
			"--local-insecure-transport",
		}, func(string) { close(started) })
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("Panel exited before startup: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var terminated bool
	err := db.Pool.QueryRow(ctx, `SELECT pg_terminate_backend(pid, 1000)
		FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND ((classid::bigint << 32) | objid::bigint) = $1`, store.PanelSingleActiveLockKey).Scan(&terminated)
	if err != nil || !terminated {
		t.Fatalf("end dedicated lock session: terminated=%v err=%v", terminated, err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, app.ErrAdvisoryLockLost) || ctx.Err() != nil {
			t.Fatalf("CLI did not fail on lock loss before signal/cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("CLI remained alive after losing the single-active lock")
	}
}

func TestCLI_RebuildDatasets_RestoresHardlinkViewFromPGAndBlobs(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	ctx := context.Background()
	storageDir := t.TempDir()
	t.Cleanup(func() { blobstore.MakeTreeWritable(storageDir) })

	if _, err := migrations.Run(ctx, tdb.Pool, clock.NewReal()); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}
	lfs, err := blobstore.NewLocalFS(storageDir)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	svc := blobstore.NewService(tdb.Pool, lfs, clock.NewReal(), blobstore.DefaultQuotas())
	ds, err := svc.CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "cases/01.in", Mode: 0o644, Reader: bytes.NewReader([]byte("10 20\n"))},
		{Path: "cases/01.out", Mode: 0o644, Reader: bytes.NewReader([]byte("30\n"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatalf("CreateDatasetFromFiles: %v", err)
	}

	// Wipe storage/datasets completely to simulate disaster recovery from backup (PG + storage/blobs).
	datasetsDir := filepath.Join(storageDir, "datasets")
	if err := blobstore.RemoveTreeWritable(datasetsDir); err != nil {
		t.Fatalf("RemoveAll datasets: %v", err)
	}

	if err := run(ctx, []string{
		"rebuild-datasets",
		"--database-url", tdb.DSN,
		"--storage-dir", storageDir,
	}); err != nil {
		t.Fatalf("rebuild-datasets CLI failed: %v", err)
	}

	for _, entry := range ds.Manifest.Entries {
		blobPath, err := lfs.BlobPath(entry.SHA256)
		if err != nil {
			t.Fatalf("BlobPath: %v", err)
		}
		rebuiltPath := filepath.Join(datasetsDir, ds.DatasetDigest, filepath.FromSlash(entry.Path))
		fiBlob, err := os.Stat(blobPath)
		if err != nil {
			t.Fatalf("stat blob: %v", err)
		}
		fiRebuilt, err := os.Stat(rebuiltPath)
		if err != nil {
			t.Fatalf("stat rebuilt dataset file %s: %v", rebuiltPath, err)
		}
		if !os.SameFile(fiBlob, fiRebuilt) {
			t.Fatalf("expected rebuilt %s to be hardlinked to blob", entry.Path)
		}
	}
}
