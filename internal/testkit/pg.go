package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultTestDatabaseURL = "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"

// TestDB represents an isolated per-test PostgreSQL 16+ database.
type TestDB struct {
	AdminDSN string
	Name     string
	DSN      string
	Pool     *pgxpool.Pool
}

// NewTestDB creates a fresh isolated PostgreSQL database for the test and drops it on cleanup.
// Under `go test -short`, PostgreSQL-backed integration tests are skipped automatically so
// fast unit-test loops (`.\scripts\check.ps1 -Short`) do not require database round-trips.
func NewTestDB(t testing.TB) *TestDB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping PostgreSQL integration test in -short mode")
	}

	adminDSN := os.Getenv("TEST_DATABASE_URL")
	if strings.TrimSpace(adminDSN) == "" {
		adminDSN = defaultTestDatabaseURL
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	adminConn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("testkit: failed to connect to PostgreSQL using TEST_DATABASE_URL (%s): %v", redactDSN(adminDSN), err)
	}
	defer adminConn.Close(ctx)

	var versionNum int
	if err := adminConn.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&versionNum); err != nil {
		t.Fatalf("testkit: failed to query PostgreSQL server_version_num: %v", err)
	}
	if versionNum < 160000 {
		t.Fatalf("testkit: PostgreSQL 16+ required, got server_version_num=%d", versionNum)
	}

	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatalf("testkit: rand.Read failed: %v", err)
	}
	dbName := "simulsys_test_" + hex.EncodeToString(rnd[:])

	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
		t.Fatalf("testkit: CREATE DATABASE %s failed: %v", dbName, err)
	}

	dbDSN, err := replaceDatabaseInDSN(adminDSN, dbName)
	if err != nil {
		t.Fatalf("testkit: build isolated DSN failed: %v", err)
	}

	pool, err := pgxpool.New(ctx, dbDSN)
	if err != nil {
		t.Fatalf("testkit: open pgxpool failed: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("testkit: ping isolated DB failed: %v", err)
	}

	tdb := &TestDB{
		AdminDSN: adminDSN,
		Name:     dbName,
		DSN:      dbDSN,
		Pool:     pool,
	}

	t.Cleanup(func() {
		tdb.Pool.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer dropCancel()
		_ = tdb.DropNow(dropCtx)
	})

	return tdb
}

// DropNow forcefully terminates all connections to this test DB and drops it.
func (d *TestDB) DropNow(ctx context.Context) error {
	conn, err := pgx.Connect(ctx, d.AdminDSN)
	if err != nil {
		return fmt.Errorf("connect admin db: %w", err)
	}
	defer conn.Close(ctx)

	_, err = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{d.Name}.Sanitize()+" WITH (FORCE)")
	return err
}

func replaceDatabaseInDSN(dsn, dbName string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func redactDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "<invalid-dsn>"
	}
	if u.User != nil {
		u.User = url.UserPassword(u.User.Username(), "***")
	}
	return u.String()
}
