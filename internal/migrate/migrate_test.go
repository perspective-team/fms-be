package migrate_test

import (
	"context"
	"crypto/rand"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/db"
	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

const testTimeout = 2 * time.Minute

// freshDB creates a throwaway database on the test server and returns its URL. It is dropped when the test ends.
func freshDB(t *testing.T) string {
	t.Helper()
	admin := testenv.DB(t)
	name := "fms_mig_" + strings.ToLower(rand.Text()[:12])
	ctx := t.Context()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), testTimeout)
		defer cancel()
		if _, err := admin.Exec(dropCtx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database: %v", err)
		}
	})
	u, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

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
	dbURL := freshDB(t)

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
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
