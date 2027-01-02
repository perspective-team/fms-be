package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/site"
)

func noEnv(string) string { return "" }

func TestRunRejectsBadArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"migrate"}, {"migrate", "down"}, {"seed", "up"}, {"migrate", "up", "x"}, {"site"}, {"site", "add"}, {"site", "drop"}, {"health", "x"}} {
		if err := run(t.Context(), args, noEnv, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
	}
}

func TestCheckHealth(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	if err := checkHealth(t.Context(), srv.URL); err != nil {
		t.Errorf("200: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := checkHealth(t.Context(), srv.URL); err == nil {
		t.Error("503 counts as healthy")
	}
	srv.Close()
	if err := checkHealth(t.Context(), srv.URL); err == nil {
		t.Error("no answer counts as healthy")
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

// With FMS_SITE (one database per site) the seed only takes the data of that site, and takes it without --profile.
func TestSeedKeepsToTheSite(t *testing.T) {
	getenv := func(k string) string { return map[string]string{siteEnv: " mbma "}[k] }
	seedErr := func(args ...string) string {
		err := run(t.Context(), append([]string{"seed", "--dir", "../../db/fixtures"}, args...), getenv, &bytes.Buffer{})
		if err == nil {
			t.Fatalf("%v: no error", args)
		}
		return err.Error()
	}
	if got := seedErr("--profile", "wbn"); !strings.Contains(got, "berisi mbma") {
		t.Errorf("other site: %s", got)
	}
	for _, args := range [][]string{{"--profile", "mbma"}, nil} { // past the check: only the database is missing
		if got := seedErr(args...); !strings.Contains(got, databaseEnv+" belum diisi") {
			t.Errorf("%v: %s", args, got)
		}
	}
}

// devPassword is the password of .env.example: accounts belong to the server, so a test must not give them another one.
const devPassword = "fms_dev_pw"

// site add makes the database, schema core, the site and its data; a second run touches nothing.
func TestSiteAdd(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the bka fixture")
	}
	dbURL := migratetest.FreshDB(t)
	env := map[string]string{
		databaseEnv: dbURL, "FMS_DB_PASSWORD_CORE": devPassword, "FMS_DB_PASSWORD_BKA": devPassword,
		"DEVELOPER_PASSWORD": "dev-password-123", redisEnv: os.Getenv("TEST_REDIS_URL"), siteEnv: "mbma",
	}
	getenv := func(k string) string { return env[k] }
	do := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), args, getenv, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	add := []string{"site", "add", "bka", "--dir", "../../db/fixtures"}
	out := do(add...)
	for _, want := range []string{"Site bka (Site Bukit Arang) siap\n", "Akun baru: 6\n", "Data dimuat: alert=337 alert_activity=1064 ", " weather_log=15\n", "State live di Redis dibersihkan.", "Seed selesai dalam "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if got, want := do("site", "list"), "bka\tredis 1\taktif\tSite Bukit Arang\n"; got != want {
		t.Errorf("site list = %q, want %q", got, want)
	}
	// the account of the site logs in with its password and lands in its own schema
	siteURL, err := database.SiteURL(dbURL, "bka", devPassword)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := database.Open(t.Context(), siteURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := site.CheckSelf(t.Context(), pool, "bka", 1); err != nil {
		t.Error(err)
	}
	if _, err := pool.Exec(t.Context(), "DELETE FROM alert_activity; DELETE FROM alert"); err != nil {
		t.Fatal(err)
	}
	if out := do(add...); !strings.Contains(out, "Site bka sudah berisi data, seed dilewati.") {
		t.Errorf("second run output %q", out)
	}
	var n int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM alert").Scan(&n); err != nil || n != 0 {
		t.Fatalf("alert = %d, %v: data must stay unchanged", n, err)
	}
}

func TestSiteAddRefuses(t *testing.T) {
	env := map[string]string{databaseEnv: "postgres://fms:x@127.0.0.1:1/none"}
	err := run(t.Context(), []string{"site", "add", "nikel"}, func(k string) string { return env[k] }, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "belum punya profil") {
		t.Errorf("unknown site: %v", err)
	}
	// without a password in the settings nothing is created with a known one
	if _, err := passwords(noEnv)("fms_site_mbma"); err == nil || !strings.Contains(err.Error(), "FMS_DB_PASSWORD_MBMA") {
		t.Errorf("no password: %v", err)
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
	_, _ = gz.Write([]byte("-- fms-fixture=v1\n-- profile=bka\n-- anchor=2026-12-02T00:00:00Z\n-- shift=days\n-- source=t\n-- tables=public.unit\n-- rows=public.unit:0\n--\n"))
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	// a nil pool proves the check runs before anything touches the database
	_, err = loadFile(t.Context(), nil, path, "wbn", time.Now(), seed.Options{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "bka") || !strings.Contains(err.Error(), "wbn") {
		t.Fatalf("err = %v, want mismatch between bka and wbn", err)
	}
}

// pgx lets ?host= override the host of the URL, so the guard must look at the parsed config, not the URL text.
func TestCheckSeedTargetUsesParsedPgxConfig(t *testing.T) {
	refused := []string{
		"postgres://u:p@localhost/fms?host=prod.example.com",
		"postgres://u:p@localhost/fms?hostaddr=10.1.1.1",
		"postgres://u:p@localhost,prod.example.com/fms",
		"postgres://u:p@localhost/fms?host=/var/run/postgresql",
		"host=prod.example.com user=u dbname=fms",
	}
	for _, u := range refused {
		err := checkSeedTarget(u, false)
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%s: err = %v, want refusal that mentions --yes", u, err)
		}
		if err := checkSeedTarget(u, true); err != nil {
			t.Errorf("%s with --yes: %v, want allowed", u, err)
		}
	}
	for _, u := range []string{
		"postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_app?sslmode=disable", // .env.example
		"postgres://u:p@prod.example.com/fms?host=localhost",
		"postgres://u:p@localhost,db/fms",
	} {
		if err := checkSeedTarget(u, false); err != nil {
			t.Errorf("%s: %v, want allowed", u, err)
		}
	}
	if err := checkSeedTarget("postgres://u:s3cret@h:badport/fms", false); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("invalid URL: err = %v, want an error without the password", err)
	}
}
