// Command pgready checks the PostgreSQL connection used by local integration tests.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot connect using TEST_DATABASE_URL")
		os.Exit(1)
	}
	_ = conn.Close(ctx)
}
