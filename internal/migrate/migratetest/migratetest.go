// Package migratetest gives tests a throwaway database, optionally migrated to the latest schema with one site.
package migratetest

import (
	"context"
	"crypto/rand"
	_ "embed"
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

const (
	// Timeout bounds one migrate run and one database drop.
	Timeout = 2 * time.Minute
	// Site is the site of Migrated.
	Site = "bka"
)

// Test-only views test_account, test_role and test_role_access in the site schema: a site account can only read
// app_user, role and role_access (views on core), so test fixtures write through these instead.
//
//go:embed fixture_views.sql
var fixtureViews string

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
	return withDatabase(t, name)
}

func withDatabase(t *testing.T, name string) string {
	t.Helper()
	u, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// Migrated returns a pool of the site account of Site on a fresh database with schema core and that one site.
// The pool is closed when the test ends.
func Migrated(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := FreshDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), Timeout)
	defer cancel()
	if err := migrate.Up(ctx, dbURL, nil); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return addSite(t, dbURL, Site)
}

// AddSite adds another site to the database of pool and returns the pool of its account.
func AddSite(t *testing.T, pool *pgxpool.Pool, id string) *pgxpool.Pool {
	t.Helper()
	return addSite(t, withDatabase(t, pool.Config().ConnConfig.Database), id)
}

func addSite(t *testing.T, dbURL, id string) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), Timeout)
	defer cancel()
	if err := migrate.AddSite(ctx, dbURL, id, "Site "+id, nil); err != nil {
		t.Fatalf("add site %s: %v", id, err)
	}
	admin := open(t, dbURL, nil)
	if _, err := admin.Exec(ctx, strings.ReplaceAll(fixtureViews, "{site}", id)); err != nil {
		t.Fatalf("fixture views: %v", err)
	}
	return open(t, dbURL, func(base string) (string, error) { return database.AsRole(base, database.SiteAccount(id), id) })
}

// Core returns a pool of the core account on the database of pool.
func Core(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	return open(t, withDatabase(t, pool.Config().ConnConfig.Database), func(base string) (string, error) {
		return database.AsRole(base, database.CoreAccount, "core")
	})
}

// Admin returns a superuser pool on the database of pool, for set-up no account of the app may do.
func Admin(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	return open(t, withDatabase(t, pool.Config().ConnConfig.Database), nil)
}

// SiteAdmin is Admin with the schema of pool first, which is what seed.Load needs.
func SiteAdmin(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config().ConnConfig
	id, _, _ := strings.Cut(cfg.RuntimeParams["search_path"], ",")
	return open(t, withDatabase(t, cfg.Database), func(base string) (string, error) { return database.SchemaURL(base, id) })
}

func open(t *testing.T, dbURL string, as func(string) (string, error)) *pgxpool.Pool {
	t.Helper()
	if as != nil {
		u, err := as(dbURL)
		if err != nil {
			t.Fatal(err)
		}
		dbURL = u
	}
	pool, err := database.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatalf("open migrated database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
