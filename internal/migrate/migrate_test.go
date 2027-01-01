package migrate_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/db"
	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
)

func appliedCount(t *testing.T, pool *pgxpool.Pool, schema string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM "+schema+".schema_migrations").Scan(&n); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	return n
}

func fileCount(t *testing.T, dir string) int {
	t.Helper()
	files, err := fs.Glob(db.FS, dir+"/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("embedded migrations in %s: %d files, err %v", dir, len(files), err)
	}
	return len(files)
}

// Two sites get the same schema and a Redis number each, and a second run (Up and AddSite) changes nothing.
func TestTwoSites(t *testing.T) {
	bka := migratetest.Migrated(t)
	migratetest.AddSite(t, bka, "wbn")
	admin := migratetest.Admin(t, bka)
	dbURL := admin.Config().ConnString()
	check := func(when string) {
		t.Helper()
		for schema, dir := range map[string]string{"core": "core", "bka": "migrations", "wbn": "migrations"} {
			if got, want := appliedCount(t, admin, schema), fileCount(t, dir); got != want {
				t.Errorf("%s: %s has %d migrations, want %d", when, schema, got, want)
			}
		}
		var sites string
		if err := admin.QueryRow(t.Context(), "SELECT string_agg(id || ':' || redis_db, ',' ORDER BY sort) FROM core.site").Scan(&sites); err != nil {
			t.Fatal(err)
		}
		if sites != "bka:1,wbn:2" {
			t.Errorf("%s: sites = %s", when, sites)
		}
	}
	check("after add")
	ctx, cancel := context.WithTimeout(t.Context(), migratetest.Timeout)
	defer cancel()
	if err := migrate.Up(ctx, dbURL, nil); err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if err := migrate.AddSite(ctx, dbURL, "bka", "Nama lain", nil); err != nil {
		t.Fatalf("second AddSite: %v", err)
	}
	check("after a second run")
	var out bytes.Buffer
	n, err := migrate.Status(ctx, dbURL, nil, &out)
	if err != nil || n != 0 || !strings.Contains(out.String(), "== site wbn") {
		t.Errorf("status = %d pending, %v\n%s", n, err, out.String())
	}
	// both schemas have the same tables, and every one of them belongs to the account of its site
	var other string
	if err := admin.QueryRow(ctx, `SELECT coalesce(string_agg(relname, ','), '') FROM (
		SELECT relname FROM pg_class WHERE relkind = 'r' AND relnamespace = 'bka'::regnamespace
		EXCEPT SELECT c.relname FROM pg_class c JOIN pg_roles r ON r.oid = c.relowner
		WHERE relkind = 'r' AND relnamespace = 'wbn'::regnamespace AND r.rolname = 'fms_site_wbn') x`).Scan(&other); err != nil || other != "" {
		t.Errorf("tables missing in wbn or not its own: %s %v", other, err)
	}
}

// A site account reads its own schema and its own accounts, never core.account or another site.
func TestSiteAccountIsolation(t *testing.T) {
	bka := migratetest.Migrated(t)
	wbn := migratetest.AddSite(t, bka, "wbn")
	ctx := t.Context()
	for pool, id := range map[*pgxpool.Pool]string{bka: "disp_bka", wbn: "disp_wbn"} {
		if _, err := pool.Exec(ctx, "INSERT INTO test_account (id, full_name, role, password_hash) VALUES ($1, 'D', 'dispatcher', 'x')", id); err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		"SELECT * FROM core.account", "SELECT * FROM core.account_site", "SELECT * FROM core.site", "SELECT * FROM core.app_setting",
		"SELECT * FROM core.audit_log", "SELECT * FROM wbn.unit", "SELECT * FROM wbn.app_user", "SELECT * FROM wbn.site_self",
		"INSERT INTO wbn.audit_log (actor, action) VALUES ('x', 'y')", "UPDATE core.role SET full_access = true",
		"INSERT INTO role_access (role_id, access_key) VALUES ('safety', 'access')", "UPDATE role SET full_access = true",
		"CREATE TABLE public.x (id int)", "CREATE TABLE wbn.x (id int)",
		"CREATE TABLE bka.x (id text REFERENCES core.account (id))",
	} {
		_, err := bka.Exec(ctx, sql)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != pgerrcodeInsufficientPrivilege {
			t.Errorf("%s: %v, want permission denied", sql, err)
		}
	}
	for pool, want := range map[*pgxpool.Pool]string{bka: "disp_bka bka 1", wbn: "disp_wbn wbn 2"} {
		var got string
		if err := pool.QueryRow(ctx, `SELECT (SELECT string_agg(id, ',') FROM app_user) || ' ' ||
			(SELECT string_agg(id || ' ' || redis_db, ',') FROM site_self)`).Scan(&got); err != nil || got != want {
			t.Errorf("own rows = %q, %v, want %q", got, err, want)
		}
	}
	core := migratetest.Core(t, bka)
	if _, err := core.Exec(ctx, "SELECT * FROM core.account"); err != nil {
		t.Errorf("core account reads core.account: %v", err)
	}
	if _, err := core.Exec(ctx, "SELECT * FROM bka.unit"); err == nil {
		t.Error("the core account reads a site schema")
	}
}

func TestAddSiteRefuses(t *testing.T) {
	for _, id := range []string{"", "api", "X1", `a"b`} {
		if err := migrate.AddSite(t.Context(), "postgres://127.0.0.1:1/x", id, "x", nil); err == nil || !strings.Contains(err.Error(), "id site") {
			t.Errorf("%q: %v", id, err)
		}
	}
	dbURL := migratetest.FreshDB(t)
	pool, err := database.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(t.Context(), "CREATE TABLE public.app_user (id text)"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(t.Context(), dbURL, nil); !errors.Is(err, migrate.ErrLegacyDatabase) {
		t.Errorf("old database: %v", err)
	}
}

// Queries of a site pool never write accounts or roles: those are views on core there and the write would fail.
func TestSiteQueriesNeverWriteCoreViews(t *testing.T) {
	files, err := filepath.Glob("../../db/queries/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?i)(INSERT INTO|UPDATE|DELETE FROM)\s+(app_user|role|role_access)\b`)
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // fixed glob
		if err != nil {
			t.Fatal(err)
		}
		if m := re.FindString(string(b)); m != "" {
			t.Errorf("%s: %s", f, m)
		}
	}
}

const pgerrcodeInsufficientPrivilege = "42501"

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
		"Up":     func(ctx context.Context) error { return migrate.Up(ctx, dbURL, nil) },
		"Status": func(ctx context.Context) error { _, err := migrate.Status(ctx, dbURL, nil, io.Discard); return err },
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
