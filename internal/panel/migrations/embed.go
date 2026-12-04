package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
)

//go:embed *.sql
var sqlFiles embed.FS

// Migration represents a single embedded forward-only SQL migration.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// List returns all embedded SQL migrations sorted by ascending numeric version.
func List() ([]Migration, error) {
	entries, err := fs.ReadDir(sqlFiles, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	var list []Migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		name := entry.Name()
		parts := strings.SplitN(name, "_", 2)
		if len(parts) < 2 {
			return nil, fmt.Errorf("invalid migration filename %q: expected NNNN_slug.sql", name)
		}
		ver, err := strconv.Atoi(parts[0])
		if err != nil || ver <= 0 {
			return nil, fmt.Errorf("invalid migration version in %q: %w", name, err)
		}
		body, err := sqlFiles.ReadFile(name)
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", name, err)
		}
		list = append(list, Migration{
			Version: ver,
			Name:    name,
			SQL:     string(body),
		})
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].Version < list[j].Version
	})
	for i := 1; i < len(list); i++ {
		if list[i].Version == list[i-1].Version {
			return nil, fmt.Errorf("duplicate migration version %d (%s and %s)", list[i].Version, list[i-1].Name, list[i].Name)
		}
	}
	return list, nil
}

// Run executes all unapplied forward-only migrations idempotently using the provided pool.
// Callers must hold either PanelSingleActiveLockKey or MigrationLockKey.
func Run(ctx context.Context, pool *pgxpool.Pool, clk clock.Clock) (int, error) {
	if clk == nil {
		clk = clock.NewReal()
	}

	const createSchemaMigrations = `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INT PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL
		);`
	if _, err := pool.Exec(ctx, createSchemaMigrations); err != nil {
		return 0, fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	all, err := List()
	if err != nil {
		return 0, err
	}

	applied := make(map[int]string)
	rows, err := pool.Query(ctx, "SELECT version, name FROM schema_migrations")
	if err != nil {
		return 0, fmt.Errorf("query applied migrations: %w", err)
	}
	for rows.Next() {
		var ver int
		var name string
		if err := rows.Scan(&ver, &name); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan schema_migrations: %w", err)
		}
		applied[ver] = name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate schema_migrations: %w", err)
	}

	appliedCount := 0
	for _, m := range all {
		if existingName, ok := applied[m.Version]; ok {
			if existingName != m.Name {
				return appliedCount, fmt.Errorf("migration version %d mismatch: db has %q, binary has %q", m.Version, existingName, m.Name)
			}
			continue
		}

		err := store.WithTx(ctx, pool, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.SQL); err != nil {
				return fmt.Errorf("apply migration %s: %w", m.Name, err)
			}
			if _, err := tx.Exec(
				ctx,
				"INSERT INTO schema_migrations (version, name, applied_at) VALUES ($1, $2, $3)",
				m.Version, m.Name, clk.Now(),
			); err != nil {
				return fmt.Errorf("record migration %s: %w", m.Name, err)
			}
			return nil
		})
		if err != nil {
			return appliedCount, err
		}
		appliedCount++
	}
	return appliedCount, nil
}

// RunWithLock acquires MigrationLockKey on a dedicated PG connection, runs all unapplied migrations,
// and releases the lock. Intended for the standalone `simulsys-panel migrate` CLI subcommand.
func RunWithLock(ctx context.Context, dsn string, clk clock.Clock) (int, error) {
	lock, err := store.AcquireAdvisoryLock(ctx, dsn, store.MigrationLockKey)
	if err != nil {
		return 0, err
	}
	defer lock.Release(ctx)

	pool, err := store.OpenPool(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer pool.Close()

	return Run(ctx, pool, clk)
}
