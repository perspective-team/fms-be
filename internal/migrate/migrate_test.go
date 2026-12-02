package migrate_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/db"
	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
)

func appliedCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM schema_migrations").Scan(&n); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	return n
}

func TestUpOnEmptyDB(t *testing.T) {
	files, err := fs.Glob(db.FS, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded migrations: %d files, err %v", len(files), err)
	}
	dbURL := migratetest.FreshDB(t)

	ctx, cancel := context.WithTimeout(t.Context(), migratetest.Timeout)
	defer cancel()
	if err := migrate.Up(ctx, dbURL); err != nil {
		t.Fatalf("first Up: %v", err)
	}
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	defer pool.Close()
	if got := appliedCount(t, pool); got != len(files) {
		t.Fatalf("schema_migrations rows = %d, want %d", got, len(files))
	}

	if err := migrate.Up(ctx, dbURL); err != nil {
		t.Fatalf("second Up should be a no-op: %v", err)
	}
	if got := appliedCount(t, pool); got != len(files) {
		t.Fatalf("after second Up rows = %d, want %d", got, len(files))
	}
}

// hangingServer accepts TCP connections and never answers, like a database that is up but stuck.
func hangingServer(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	return "postgres://fms:x@" + ln.Addr().String() + "/fms?sslmode=disable"
}

func TestUpAndStatusReturnWhenContextEndsDuringHungConnect(t *testing.T) {
	dbURL := hangingServer(t)
	calls := map[string]func(context.Context) error{
		"Up":     func(ctx context.Context) error { return migrate.Up(ctx, dbURL) },
		"Status": func(ctx context.Context) error { _, err := migrate.Status(ctx, dbURL, io.Discard); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- call(ctx) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want deadline exceeded", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("still blocked 3s after the context ended")
			}
		})
	}
}
