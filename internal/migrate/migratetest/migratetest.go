// Package migratetest gives tests a throwaway database, optionally migrated to the latest schema.
package migratetest

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

// Timeout bounds one migrate run and one database drop.
const Timeout = 2 * time.Minute

// FreshDB creates a throwaway database on the test server and returns its URL. It is dropped when the test ends.
func FreshDB(t *testing.T) string {
	t.Helper()
	admin := testenv.DB(t)
	name := "fms_mig_" + strings.ToLower(rand.Text()[:12])
	ctx := t.Context()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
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

// Migrated returns a pool on a fresh database after migrate.Up. The pool is closed when the test ends.
func Migrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := FreshDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), Timeout)
	defer cancel()
	if err := migrate.Up(ctx, dbURL); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	pool, err := database.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
