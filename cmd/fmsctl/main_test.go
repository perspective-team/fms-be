package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/migrate"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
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
	// no --profile: the empty database has no site_profile, so bka
	if err := run(t.Context(), []string{"seed", "--dir", "../../db/fixtures"}, func(k string) string { return env[k] }, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Profil site: bka\n", "Data dimuat: alert=335 alert_activity=1060 ", " weather_log=14\n", "Akun developer dibuat\n", "Seed selesai dalam "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
