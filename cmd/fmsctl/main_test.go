package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
)

func noEnv(string) string { return "" }

func TestRunRejectsBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"migrate"}, {"migrate", "down"}, {"seed", "up"}, {"migrate", "up", "x"}} {
		if err := run(t.Context(), args, noEnv, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
	}
}

func TestRunNeedsDatabaseURL(t *testing.T) {
	err := run(t.Context(), []string{"migrate", "up"}, noEnv, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), databaseEnv) {
		t.Fatalf("err = %v, want mention of %s", err, databaseEnv)
	}
}

func TestSeedRejectsBadInput(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"profile format": {[]string{"seed", "--profile", "../x"}, "^[a-z0-9-]+$"},
		"no fixture":     {[]string{"seed", "--profile", "nope"}, "fixture tidak ada: db/fixtures/nope.sql.gz"},
		"bad now":        {[]string{"seed", "--profile", "bka", "--now", "notatime"}, "--now"},
	}
	for name, c := range cases {
		err := run(t.Context(), c.args, noEnv, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestSeedLoadsProfile(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the bka fixture")
	}
	dbURL := migratetest.FreshDB(t)
	if err := migrate.Up(t.Context(), dbURL); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{databaseEnv: dbURL, "DEVELOPER_PASSWORD": "dev-password-123"}
	var out bytes.Buffer
	getenv := func(k string) string { return env[k] }
	args := []string{"seed", "--if-empty", "--dir", "../../db/fixtures"}
	// no --profile: the empty database has no site_profile, so bka; --if-empty loads an empty database
	if err := run(t.Context(), args, getenv, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Profil site: bka\n", "Data dimuat: alert=335 alert_activity=1060 ", " weather_log=14\n", "Akun developer dibuat\n", "Seed selesai dalam "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	pool, err := database.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(t.Context(), "DELETE FROM alert_activity; DELETE FROM alert"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(t.Context(), args, getenv, &out); err != nil {
		t.Fatal(err)
	}
	if want := "Database sudah berisi data, seed dilewati. Isi ulang: make seed (data lama hilang) atau make reset.\n"; out.String() != want {
		t.Errorf("second run output %q, want %q", out.String(), want)
	}
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM alert").Scan(&n); err != nil || n != 0 {
		t.Fatalf("alert = %d, %v: data must stay unchanged", n, err)
	}
}

func TestSeedRefusesNonLocalHostWithoutYes(t *testing.T) {
	for _, host := range []string{"db.example.com", "10.0.0.5", "prod-db:5432"} {
		env := map[string]string{databaseEnv: "postgres://fms:x@" + host + "/fms"}
		err := run(t.Context(), []string{"seed", "--profile", "bka", "--dir", "../../db/fixtures"}, func(k string) string { return env[k] }, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "menghapus") {
			t.Errorf("%s: err = %v, want refusal that mentions --yes", host, err)
		}
	}
	for _, host := range []string{"127.0.0.1:5442", "localhost", "db", "[::1]:5432"} {
		if err := checkSeedTarget("postgres://fms:x@"+host+"/fms", false); err != nil {
			t.Errorf("%s: %v, want allowed", host, err)
		}
	}
	if err := checkSeedTarget("postgres://fms:x@db.example.com/fms", true); err != nil {
		t.Errorf("--yes: %v, want allowed", err)
	}
}

func TestLoadFileRefusesProfileMismatch(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/wbn.sql.gz"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	_, _ = gz.Write([]byte("-- fms-fixture=v1\n-- profile=bka\n-- anchor=2026-12-02T00:00:00Z\n-- shift=days\n-- source=t\n-- tables=public.role\n-- rows=public.role:0\n--\n"))
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	// a nil pool proves the check runs before anything touches the database
	_, err = loadFile(t.Context(), nil, path, "wbn", time.Now(), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "bka") || !strings.Contains(err.Error(), "wbn") {
		t.Fatalf("err = %v, want mismatch between bka and wbn", err)
	}
}
