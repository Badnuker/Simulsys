// Package store provides uniform SQL-first typed pgx/v5 PostgreSQL repositories for the Panel control plane.
package store

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// PanelSingleActiveLockKey enforces single-active Panel per PostgreSQL database.
	PanelSingleActiveLockKey int64 = 0x53494D554C535953
	// MigrationLockKey serializes standalone `simulsys-panel migrate` runs.
	MigrationLockKey int64 = 0x53494D554C4D4947
	// BlobGCLockKey serializes background BlobStore Mark-and-Sweep GC sweeps.
	BlobGCLockKey int64 = 0x53494D554C424743
)

// ErrAdvisoryLockHeld is returned when another Panel instance already holds the single-active lock.
var ErrAdvisoryLockHeld = errors.New("postgresql advisory lock is already held by another active Panel instance")

// ErrNotFound is returned when a requested entity does not exist.
var ErrNotFound = errors.New("record not found")

// ErrConflict is returned when a unique constraint or state conflict occurs.
var ErrConflict = errors.New("record conflict")

// IsUniqueViolation reports whether err wraps a PostgreSQL unique_violation (23505).
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// OpenPool opens a pgxpool.Pool and verifies connectivity.
func OpenPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return OpenPoolWithTracer(ctx, dsn, nil)
}

// OpenPoolWithTracer opens a pgxpool.Pool with an optional pgx QueryTracer installed on every connection.
// When tracer also implements pgxpool.AcquireTracer, pool acquisition timing is traced as well.
func OpenPoolWithTracer(ctx context.Context, dsn string, tracer pgx.QueryTracer) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if tracer != nil {
		cfg.ConnConfig.Tracer = tracer
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pgxpool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// WithTx executes fn inside a PostgreSQL transaction, committing on nil error and rolling back otherwise.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()
	if err := fn(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// AdvisoryLock owns a dedicated persistent PostgreSQL connection holding a session-level advisory lock.
type AdvisoryLock struct {
	mu       sync.Mutex
	conn     *pgx.Conn
	key      int64
	released bool
}

// AcquireAdvisoryLock opens a dedicated connection and immediately tries to acquire a session-level
// advisory lock via pg_try_advisory_lock. It fails fast with ErrAdvisoryLockHeld if already held.
func AcquireAdvisoryLock(ctx context.Context, dsn string, key int64) (*AdvisoryLock, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect for advisory lock: %w", err)
	}

	var acquired bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired); err != nil {
		_ = conn.Close(ctx)
		return nil, fmt.Errorf("pg_try_advisory_lock: %w", err)
	}
	if !acquired {
		_ = conn.Close(ctx)
		return nil, ErrAdvisoryLockHeld
	}

	return &AdvisoryLock{
		conn: conn,
		key:  key,
	}, nil
}

// Ping checks that the dedicated connection is alive and still holds the advisory lock in pg_locks.
func (l *AdvisoryLock) Ping(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.released || l.conn == nil || l.conn.IsClosed() {
		return errors.New("advisory lock connection is closed")
	}

	var held bool
	err := l.conn.QueryRow(
		ctx,
		`SELECT EXISTS (
			SELECT 1
			FROM pg_locks
			WHERE locktype = 'advisory'
			  AND pid = pg_backend_pid()
			  AND granted = TRUE
			  AND ((classid::bigint << 32) | (objid::bigint & 4294967295)) = $1
		)`,
		l.key,
	).Scan(&held)
	if err != nil {
		return fmt.Errorf("check advisory lock health: %w", err)
	}
	if !held {
		return errors.New("advisory lock is no longer held by session")
	}
	return nil
}

// Release unlocks the session-level advisory lock and closes the dedicated connection.
func (l *AdvisoryLock) Release(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.released {
		return nil
	}
	l.released = true
	if l.conn == nil {
		return nil
	}
	_, unlockErr := l.conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", l.key)
	closeErr := l.conn.Close(ctx)
	l.conn = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
