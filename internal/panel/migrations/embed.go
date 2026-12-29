package migrations

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
)

//go:embed *.sql
var sqlFiles embed.FS

// Migration represents an embedded SQL file, starting with the development baseline.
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

// Ignore checkout-specific line endings, but never stamp an old database with new SQL.
func (m Migration) checksum() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ReplaceAll(m.SQL, "\r\n", "\n"))))
}

// Fingerprint definitions, not object IDs, data or sequence positions. This also
// detects out-of-band DDL when the recorded SQL still matches the binary.
const schemaHash = `(
	SELECT sha256(convert_to(string_agg(definition, E'\n' ORDER BY definition COLLATE "C"), 'UTF8'))
	FROM (
		SELECT json_build_array('column', c.relname, a.attnum, a.attname,
			format_type(a.atttypid, a.atttypmod), a.attnotnull, a.attidentity,
			pg_get_expr(d.adbin, d.adrelid))::text AS definition
		FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid
		LEFT JOIN pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum
		WHERE c.relnamespace = current_schema()::regnamespace AND c.relkind IN ('r', 'p')
			AND a.attnum > 0 AND NOT a.attisdropped
		UNION ALL
		SELECT json_build_array('constraint', conrelid::regclass::text, conname, pg_get_constraintdef(oid))::text
		FROM pg_constraint WHERE connamespace = current_schema()::regnamespace
		UNION ALL
		SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema()
		UNION ALL
		SELECT json_build_array('sequence', sequencename, start_value, min_value, max_value, increment_by, cycle)::text
		FROM pg_sequences WHERE schemaname = current_schema()
	) definitions
)`

func mismatch(reason string) error {
	return fmt.Errorf("database baseline mismatch (%s); rebuild the development database manually using the current baseline", reason)
}

// pending validates the entire applied prefix before running any DDL. A fresh
// database gets its ledger atomically with the rest of the first SQL file.
func pending(ctx context.Context, pool *pgxpool.Pool) ([]Migration, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	var ledger, populated bool
	err = pool.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL,
		EXISTS (SELECT FROM pg_class WHERE relnamespace = current_schema()::regnamespace AND relkind IN ('r', 'p', 'S'))`).Scan(&ledger, &populated)
	if err != nil {
		return nil, fmt.Errorf("inspect database baseline: %w", err)
	}
	if !ledger {
		if populated {
			return nil, mismatch("missing migration history")
		}
		return all, nil
	}

	rows, err := pool.Query(ctx, `SELECT version, name, sql_sha256, schema_hash = `+schemaHash+` FROM schema_migrations ORDER BY version`)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42703" {
			return nil, mismatch("missing baseline fingerprint")
		}
		return nil, fmt.Errorf("query schema_migrations: %w", err)
	}
	defer rows.Close()
	var applied int
	var schemaMatches bool
	for rows.Next() {
		var version int
		var name, checksum string
		if err := rows.Scan(&version, &name, &checksum, &schemaMatches); err != nil {
			return nil, fmt.Errorf("scan schema_migrations: %w", err)
		}
		if applied >= len(all) || version != all[applied].Version || name != all[applied].Name || checksum != all[applied].checksum() {
			return nil, mismatch(fmt.Sprintf("unexpected or changed migration %d: %s", version, name))
		}
		applied++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}
	// Only the most recently applied file describes the live schema.
	if !schemaMatches {
		return nil, mismatch("missing or changed schema")
	}
	return all[applied:], nil
}

// VerifyExisting checks an existing database without initializing an empty one.
func VerifyExisting(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pending(ctx, pool)
	return err
}

// Run executes unapplied SQL files in order. Callers must hold either
// PanelSingleActiveLockKey or MigrationLockKey.
func Run(ctx context.Context, pool *pgxpool.Pool, clk clock.Clock) (int, error) {
	if clk == nil {
		clk = clock.NewReal()
	}
	remaining, err := pending(ctx, pool)
	if err != nil {
		return 0, err
	}
	appliedCount := 0
	for _, m := range remaining {
		err := store.WithTx(ctx, pool, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, m.SQL); err != nil {
				return fmt.Errorf("apply migration %s: %w", m.Name, err)
			}
			if _, err := tx.Exec(
				ctx,
				`INSERT INTO schema_migrations (version, name, sql_sha256, schema_hash, applied_at)
				 VALUES ($1, $2, $3, `+schemaHash+`, $4)`,
				m.Version, m.Name, m.checksum(), clk.Now(),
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
