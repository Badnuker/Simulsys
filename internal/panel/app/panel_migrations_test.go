package app_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func TestPanel_SkipAutoMigrate_AndStandaloneIdempotentMigrate(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()

	// Start Panel with SkipAutoMigrate=true on an empty DB.
	cfg := testPanelConfig(t, tdb.DSN)
	cfg.SkipAutoMigrate = true

	p, err := app.NewPanel(cfg, app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel: %v", err)
	}
	if err := p.Start(ctx); err != nil {
		t.Fatalf("Start with SkipAutoMigrate: %v", err)
	}

	// Verify schema_migrations table was NOT created by Panel startup.
	var exists bool
	if err := tdb.Pool.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatalf("check schema_migrations: %v", err)
	}
	if exists {
		t.Fatal("expected schema_migrations NOT to exist when SkipAutoMigrate=true")
	}

	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Standalone migrate (as invoked by `simulsys-panel migrate`) applies migrations once.
	applied, err := migrations.RunWithLock(ctx, tdb.DSN, fc)
	if err != nil {
		t.Fatalf("RunWithLock #1: %v", err)
	}
	if applied != 1 {
		t.Fatalf("expected one baseline migration applied on empty DB, got %d", applied)
	}

	// Second standalone migrate is idempotent and applies 0 migrations.
	applied2, err := migrations.RunWithLock(ctx, tdb.DSN, fc)
	if err != nil {
		t.Fatalf("RunWithLock #2: %v", err)
	}
	if applied2 != 0 {
		t.Fatalf("expected 0 migrations on idempotent rerun, got %d", applied2)
	}

	// Starting Panel normally (auto-migrate enabled) on already-migrated DB succeeds idempotently.
	cfg2 := testPanelConfig(t, tdb.DSN)
	p2, err := app.NewPanel(cfg2, app.WithClock(fc))
	if err != nil {
		t.Fatalf("NewPanel #2: %v", err)
	}
	if err := p2.Start(ctx); err != nil {
		t.Fatalf("Start #2 on migrated DB: %v", err)
	}
	defer p2.Shutdown(ctx)
}

func TestPanel_PreBaselineMigrationIsRejectedWithoutReset(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	ctx := context.Background()
	_, err := tdb.Pool.Exec(ctx, `
		CREATE TABLE schema_migrations (version INT PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL);
		INSERT INTO schema_migrations VALUES (1, '0001_users_and_sessions.sql', now());
		CREATE TABLE existing_data (value TEXT NOT NULL);
		INSERT INTO existing_data VALUES ('preserved');
	`)
	if err != nil {
		t.Fatalf("prepare pre-baseline database: %v", err)
	}

	applied, err := migrations.RunWithLock(ctx, tdb.DSN, clock.NewReal())
	if err == nil || !strings.Contains(err.Error(), "migration version 1 mismatch") {
		t.Fatalf("expected migration version mismatch, got applied=%d err=%v", applied, err)
	}
	if applied != 0 {
		t.Fatalf("expected no migrations applied, got %d", applied)
	}
	var value string
	if err := tdb.Pool.QueryRow(ctx, "SELECT value FROM existing_data").Scan(&value); err != nil {
		t.Fatalf("read existing data after rejected migration: %v", err)
	}
	if value != "preserved" {
		t.Fatalf("existing data changed: %q", value)
	}
}
