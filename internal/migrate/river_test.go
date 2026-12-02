package migrate_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
)

func riverMigrationCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM river_migration").Scan(&n); err != nil {
		t.Fatalf("count river_migration: %v", err)
	}
	return n
}

func TestConcurrentUpAllSucceed(t *testing.T) {
	dbURL := migratetest.FreshDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), migratetest.Timeout)
	defer cancel()
	const n = 4
	errs := make(chan error, n)
	for range n {
		go func() { errs <- migrate.Up(ctx, dbURL) }()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("concurrent Up: %v", err)
		}
	}
}

func TestUpCreatesRiverTables(t *testing.T) {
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

	var reg *string
	if err := pool.QueryRow(ctx, "SELECT to_regclass('public.river_job')::text").Scan(&reg); err != nil {
		t.Fatalf("to_regclass: %v", err)
	}
	if reg == nil {
		t.Fatal("public.river_job does not exist after Up")
	}
	before := riverMigrationCount(t, pool)
	if before < 1 {
		t.Fatalf("river_migration rows = %d, want at least 1", before)
	}

	if err := migrate.Up(ctx, dbURL); err != nil {
		t.Fatalf("second Up should be a no-op: %v", err)
	}
	if after := riverMigrationCount(t, pool); after != before {
		t.Fatalf("river_migration rows after second Up = %d, want %d", after, before)
	}
}
