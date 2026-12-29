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
	all, err := migrations.List()
	if err != nil {
		t.Fatal(err)
	}
	if applied != len(all) {
		t.Fatalf("expected all %d migrations applied on empty DB, got %d", len(all), applied)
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

func TestPanel_BaselineMismatchRequiresManualRebuild(t *testing.T) {
	ctx := context.Background()
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	const legacy = `CREATE TABLE schema_migrations (version INT PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL);`
	for _, tc := range []struct {
		name        string
		initialized bool
		change      string
	}{
		{"missing history", false, ""},
		{"old migration name", false, legacy + `INSERT INTO schema_migrations VALUES (1, '0001_users_and_sessions.sql', now())`},
		{"same name without fingerprint", false, legacy + `INSERT INTO schema_migrations VALUES (1, '0001_baseline.sql', now())`},
		{"old two-file database", false, legacy + `INSERT INTO schema_migrations VALUES (1, '0001_baseline.sql', now()), (2, '0002_subjective_answers.sql', now())`},
		{"changed baseline", true, `UPDATE schema_migrations SET sql_sha256 = repeat('0', 64)`},
		{"unknown version", true, `UPDATE schema_migrations SET version = 2`},
		{"missing column", true, `ALTER TABLE blob_references DROP COLUMN upload_scope`},
		{"missing constraint", true, `ALTER TABLE evaluations DROP CONSTRAINT evaluations_self_check`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testkit.NewTestDB(t)
			var fixture, query string
			if tc.initialized {
				if _, err := migrations.RunWithLock(ctx, db.DSN, fc); err != nil {
					t.Fatal(err)
				}
				fixture = `UPDATE system_settings SET value_json = 'true' WHERE key = 'self_registration_enabled';`
				query = `SELECT value_json::text FROM system_settings WHERE key = 'self_registration_enabled'`
			} else {
				fixture = `CREATE TABLE existing_data (value TEXT); INSERT INTO existing_data VALUES ('true');`
				query = `SELECT value FROM existing_data`
			}
			if _, err := db.Pool.Exec(ctx, fixture+tc.change); err != nil {
				t.Fatal(err)
			}
			const hint = "rebuild the development database manually"
			if applied, err := migrations.RunWithLock(ctx, db.DSN, fc); applied != 0 || err == nil || !strings.Contains(err.Error(), hint) {
				t.Fatalf("expected rebuild instruction without applying SQL, got applied=%d err=%v", applied, err)
			}
			for _, skip := range []bool{false, true} {
				cfg := testPanelConfig(t, db.DSN)
				cfg.SkipAutoMigrate = skip
				p, err := app.NewPanel(cfg, app.WithClock(fc))
				if err != nil {
					t.Fatal(err)
				}
				if err := p.Start(ctx); err == nil {
					_ = p.Shutdown(ctx)
					t.Fatalf("started on incompatible database (skip=%v)", skip)
				} else if !strings.Contains(err.Error(), hint) {
					t.Fatalf("missing rebuild instruction (skip=%v): %v", skip, err)
				}
			}
			var value string
			if err := db.Pool.QueryRow(ctx, query).Scan(&value); err != nil || value != "true" {
				t.Fatalf("existing data not preserved: value=%q err=%v", value, err)
			}
		})
	}
}
