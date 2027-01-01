package seed

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const fixtureDir = "../../db/fixtures/"

// sitePool is what fmsctl seeds with: a superuser, the schema of the site first.
func sitePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return migratetest.SiteAdmin(t, migratetest.Migrated(t))
}

func loadFixture(t *testing.T, pool *pgxpool.Pool, profile string, now time.Time) Header {
	t.Helper()
	return loadFixtureWith(t, pool, profile, now, Options{})
}

func loadFixtureWith(t *testing.T, pool *pgxpool.Pool, profile string, now time.Time, o Options) Header {
	t.Helper()
	h, err := LoadWith(t.Context(), pool, openFixture(t, profile), now, o)
	if err != nil {
		t.Fatalf("load %s: %v", profile, err)
	}
	return h
}

func openFixture(t *testing.T, profile string) io.Reader {
	t.Helper()
	f, err := os.Open(fixtureDir + profile + ".sql.gz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	return gz
}

func fixtureAnchor(t *testing.T, profile string) time.Time {
	t.Helper()
	f, err := os.Open(fixtureDir + profile + ".sql.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	h, err := readHeader(bufio.NewReader(gz))
	if err != nil {
		t.Fatal(err)
	}
	return h.Anchor
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestShiftDays(t *testing.T) {
	a := time.Date(2026, 12, 2, 18, 28, 6, 0, time.UTC)
	cases := []struct {
		now  time.Time
		want int
	}{
		{a.Add(23*time.Hour + 59*time.Minute), 0},
		{a.Add(24 * time.Hour), 1},
		{a.Add(-time.Hour), 0},
		{a.Add(10*24*time.Hour + 3*time.Hour), 10},
	}
	for _, c := range cases {
		if got := ShiftDays(a, c.now); got != c.want {
			t.Errorf("ShiftDays(%v) = %d, want %d", c.now.Sub(a), got, c.want)
		}
	}
}

func TestLoadBkaCounts(t *testing.T) {
	t.Parallel()
	pool := sitePool(t)
	anchor := fixtureAnchor(t, "bka")
	for i := range 2 { // second load must give the same counts (idempotent)
		if i == 1 { // the old seed also empties telemetry (FK to unit)
			if _, err := pool.Exec(t.Context(), `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh)
				VALUES ('DT-101', now(), ST_SetSRID(ST_MakePoint(117, -1), 4326), 0)`); err != nil {
				t.Fatal(err)
			}
			// a reseed logs every token out (B-14: ids restart, a token must not name a new session)
			if _, err := pool.Exec(t.Context(), `INSERT INTO auth_session (token_hash, kind, unit_id, operator_id, operator_session_id, expires_at)
				VALUES ('\x01', 'tablet', 'DT-101', 'OPR-1001', 1, now() + interval '1 hour')`); err != nil {
				t.Fatal(err)
			}
		}
		h := loadFixture(t, pool, "bka", anchor)
		if n := count(t, pool, "telemetry"); n != 0 {
			t.Fatalf("telemetry = %d, want 0", n)
		}
		if n := count(t, pool, "auth_session"); n != 0 {
			t.Fatalf("auth_session = %d, want 0", n)
		}
		if h.Profile != "bka" || len(h.Tables) != 47 {
			t.Fatalf("header = %+v", h)
		}
		for _, tbl := range h.Tables {
			if got := count(t, pool, local(tbl)); got != h.Rows[tbl] {
				t.Errorf("%s: count %d, header %d", tbl, got, h.Rows[tbl])
			}
		}
	}
	var sp string
	if err := pool.QueryRow(t.Context(), "SELECT value->>'id' FROM site_setting WHERE key = 'site_profile'").Scan(&sp); err != nil || sp != "bka" {
		t.Fatalf("site_profile = %q, %v", sp, err)
	}
}

type maxima struct {
	login, started time.Time
	shiftDate      time.Time
}

func readMaxima(t *testing.T, pool *pgxpool.Pool) maxima {
	t.Helper()
	var m maxima
	err := pool.QueryRow(t.Context(), `SELECT (SELECT max(login_at) FROM operator_session),
		(SELECT max(shift_date) FROM operator_session), (SELECT max(started_at) FROM unit_state_log)`).
		Scan(&m.login, &m.shiftDate, &m.started)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func checkShift(t *testing.T, base, got maxima, days int) {
	t.Helper()
	d := time.Duration(days) * 24 * time.Hour
	if got.login.Sub(base.login) != d || got.started.Sub(base.started) != d {
		t.Errorf("timestamps moved %v / %v, want %v", got.login.Sub(base.login), got.started.Sub(base.started), d)
	}
	if got.shiftDate.Sub(base.shiftDate) != d {
		t.Errorf("shift_date moved %v, want %v", got.shiftDate.Sub(base.shiftDate), d)
	}
}

func TestLoadBkaShiftsWholeDays(t *testing.T) {
	t.Parallel()
	pool := sitePool(t)
	anchor := fixtureAnchor(t, "bka")
	loadFixture(t, pool, "bka", anchor)
	base := readMaxima(t, pool)
	loadFixture(t, pool, "bka", anchor.Add(10*24*time.Hour+3*time.Hour))
	checkShift(t, base, readMaxima(t, pool), 10)
	loadFixture(t, pool, "bka", anchor.Add(10*24*time.Hour-time.Minute))
	checkShift(t, base, readMaxima(t, pool), 9)
}

// Controller ruling: wbn rows are seed-time relative too, so wbn shifts like bka.
func TestLoadWbnShiftsWholeDays(t *testing.T) {
	if testing.Short() {
		t.Skip("large fixture")
	}
	t.Parallel()
	pool := sitePool(t)
	anchor := fixtureAnchor(t, "wbn")
	q := `SELECT (SELECT max(started_at) FROM fleet_assignment), (SELECT max(created_at) FROM message),
		(SELECT max(shift_date) FROM shift_target)`
	read := func() (a, b, c time.Time) {
		if err := pool.QueryRow(t.Context(), q).Scan(&a, &b, &c); err != nil {
			t.Fatal(err)
		}
		return a, b, c
	}
	h := loadFixture(t, pool, "wbn", anchor)
	if h.Profile != "wbn" {
		t.Fatalf("profile %q", h.Profile)
	}
	a0, b0, c0 := read()
	loadFixture(t, pool, "wbn", anchor.Add(30*24*time.Hour))
	a1, b1, c1 := read()
	want := 30 * 24 * time.Hour
	if a1.Sub(a0) != want || b1.Sub(b0) != want || c1.Sub(c0) != want {
		t.Errorf("moved %v %v %v, want %v", a1.Sub(a0), b1.Sub(b0), c1.Sub(c0), want)
	}
	for _, tbl := range h.Tables {
		if got := count(t, pool, local(tbl)); got != h.Rows[tbl] {
			t.Errorf("%s: count %d, header %d", tbl, got, h.Rows[tbl])
		}
	}
}

// The mbma fixture loads whole: the rows of its header, its own profile id, and roads inside its own map.
func TestLoadMbma(t *testing.T) {
	if testing.Short() {
		t.Skip("large fixture")
	}
	t.Parallel()
	pool := sitePool(t)
	h := loadFixture(t, pool, "mbma", fixtureAnchor(t, "mbma").Add(10*24*time.Hour))
	if p, err := Profile(t.Context(), pool); h.Profile != "mbma" || p != "mbma" || err != nil {
		t.Fatalf("profile %q, stored %q, %v", h.Profile, p, err)
	}
	for _, tbl := range h.Tables {
		if got := count(t, pool, local(tbl)); got != h.Rows[tbl] {
			t.Errorf("%s: count %d, header %d", tbl, got, h.Rows[tbl])
		}
	}
	var months, first string // the monthly plan is a calendar, it does not move with the other dates
	if err := pool.QueryRow(t.Context(), `SELECT count(DISTINCT month)::text, min(month)::text FROM haul_plan`).Scan(&months, &first); err != nil {
		t.Fatal(err)
	}
	if months != "12" || first != "2026-01-01" {
		t.Errorf("haul plan: %s months from %s", months, first)
	}
	var units, outside int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM unit),
		(SELECT count(*) FROM road_node WHERE ST_X(geom) NOT BETWEEN 121.7 AND 122.3)`).Scan(&units, &outside); err != nil {
		t.Fatal(err)
	}
	if units != 193 || outside != 0 {
		t.Errorf("%d units, %d road nodes outside the site", units, outside)
	}
}

const (
	categoryBlock = "COPY public.breakdown_category (code, name) FROM stdin;\nx\tX\n\\.\n"
	keepCategory  = "INSERT INTO breakdown_category (code, name) VALUES ('keep', 'Keep')"
)

func fixture(tables, rows, body string) string {
	return "-- fms-fixture=v1\n-- profile=test\n-- anchor=2026-12-02T00:00:00Z\n-- shift=days\n-- source=test\n" +
		"-- tables=" + tables + "\n-- rows=" + rows + "\n--\n" + body
}

func TestLoadHonoursShiftHeader(t *testing.T) {
	t.Parallel()
	pool := sitePool(t)
	anchor := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	stamp := "2026-12-02 00:00:00+00"
	body := "COPY public.site_setting (key, value, updated_by, updated_at) FROM stdin;\nrules\t{}\t\\N\t" + stamp + "\n\\.\n"
	for _, c := range []struct{ mode, want string }{{"none", "2026-12-02"}, {"days", "2026-12-07"}} {
		src := strings.Replace(fixture("public.site_setting", "public.site_setting:1", body), "shift=days", "shift="+c.mode, 1)
		if _, err := Load(t.Context(), pool, strings.NewReader(src), anchor.Add(5*24*time.Hour)); err != nil {
			t.Fatalf("%s: %v", c.mode, err)
		}
		var got string
		if err := pool.QueryRow(t.Context(), "SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD') FROM site_setting WHERE key = 'rules'").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("shift=%s: updated_at %s, want %s", c.mode, got, c.want)
		}
	}
}

func categories(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(t.Context(), "SELECT coalesce(string_agg(code, ',' ORDER BY code), '') FROM breakdown_category").Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLoadRejectsForbiddenTables(t *testing.T) {
	t.Parallel()
	pool := sitePool(t)
	if _, err := pool.Exec(t.Context(), keepCategory); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"spatial_ref_sys":   fixture("public.breakdown_category,public.spatial_ref_sys", "public.breakdown_category:1,public.spatial_ref_sys:0", categoryBlock),
		"schema_migrations": fixture("public.breakdown_category,public.schema_migrations", "public.breakdown_category:1,public.schema_migrations:0", categoryBlock),
		"telemetry":         fixture("public.breakdown_category,public.telemetry", "public.breakdown_category:1,public.telemetry:0", categoryBlock),
		"auth_session":      fixture("public.breakdown_category,public.auth_session", "public.breakdown_category:1,public.auth_session:0", categoryBlock),
		"role view":         fixture("public.breakdown_category,public.role", "public.breakdown_category:1,public.role:0", categoryBlock),
		"river":             fixture("public.breakdown_category,public.river_job", "public.breakdown_category:1,public.river_job:0", categoryBlock),
		"other schema":      fixture("public.breakdown_category,private.x", "public.breakdown_category:1,private.x:0", categoryBlock),
		"bad version":       strings.Replace(fixture("public.breakdown_category", "public.breakdown_category:1", categoryBlock), "=v1", "=v2", 1),
		"stray statement":   fixture("public.breakdown_category", "public.breakdown_category:1", categoryBlock+"DROP TABLE public.unit;\n"),
		"unlisted copy":     fixture("public.material", "public.material:0", categoryBlock),
		"row count":         fixture("public.breakdown_category", "public.breakdown_category:2", categoryBlock),
	}
	for name, src := range cases {
		if _, err := Load(t.Context(), pool, strings.NewReader(src), time.Now()); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if got := categories(t, pool); got != "keep" {
		t.Fatalf("categories changed: %q", got)
	}
}

func TestLoadRollsBackOnBadRow(t *testing.T) {
	t.Parallel()
	pool := sitePool(t)
	if _, err := pool.Exec(t.Context(), keepCategory); err != nil {
		t.Fatal(err)
	}
	materials := count(t, pool, "material")
	src := fixture("public.breakdown_category,public.material", "public.breakdown_category:1,public.material:1",
		categoryBlock+
			"COPY public.material (code, name, unit, density_t_per_bcm, kind, is_active, sort, color, updated_at, updated_by) FROM stdin;\n"+
			"OB\tOverburden\tBCM\tnot-a-number\twaste\tt\t1\tchart-1\t\\N\t\\N\n\\.\n")
	if _, err := Load(t.Context(), pool, strings.NewReader(src), time.Now()); err == nil {
		t.Fatal("want error for malformed row")
	}
	if got := categories(t, pool); got != "keep" {
		t.Fatalf("categories changed: %q", got)
	}
	if got := count(t, pool, "material"); got != materials {
		t.Fatalf("material count %d, want %d", got, materials)
	}
}

// Accounts: the demo accounts get this site, developer gets every site and needs a password from the settings; a second
// run changes nothing, not even a password somebody changed.
func TestAccounts(t *testing.T) {
	t.Parallel()
	pool := migratetest.Migrated(t)
	core := migratetest.Core(t, pool)
	ctx := t.Context()
	env := map[string]string{}
	run := func(site string, created int64, skipped int) {
		t.Helper()
		n, skip, err := Accounts(ctx, core, site, func(k string) string { return env[k] })
		if err != nil || n != created || len(skip) != skipped {
			t.Fatalf("Accounts(%s) = %d, %v, %v; want %d created, %d skipped", site, n, skip, err, created, skipped)
		}
	}
	run(migratetest.Site, 5, 1) // no DEVELOPER_PASSWORD
	env["DEVELOPER_PASSWORD"] = "first-password-1"
	run(migratetest.Site, 1, 0)
	env["DEVELOPER_PASSWORD"] = "second-password-2"
	run(migratetest.Site, 0, 0)

	var name, title, hash string
	var global *string
	var active, demo bool
	err := core.QueryRow(ctx, "SELECT full_name, global_role, title, password_hash, is_active, is_demo FROM account WHERE id = 'developer'").
		Scan(&name, &global, &title, &hash, &active, &demo)
	if err != nil {
		t.Fatal(err)
	}
	if name != "Developer" || global == nil || *global != "developer" || title != "Developer sistem" || !active || demo {
		t.Fatalf("row = %q %v %q active %v demo %v", name, global, title, active, demo)
	}
	if cost, _ := bcrypt.Cost([]byte(hash)); cost != 10 || bcrypt.CompareHashAndPassword([]byte(hash), []byte("first-password-1")) != nil {
		t.Fatalf("hash cost %d, or the existing password was replaced", cost)
	}
	migratetest.AddSite(t, pool, "wbn")
	if n := count(t, core, "account_site WHERE site_id = 'wbn'"); n != 0 {
		t.Fatalf("%d grants on wbn before its seed", n)
	}
	run("wbn", 0, 0)
	if n := count(t, core, "account_site WHERE site_id = 'wbn'"); n != 5 {
		t.Fatalf("%d grants on wbn, want the 5 demo accounts", n)
	}
}

func TestPasswordEnvProblem(t *testing.T) {
	for pw, want := range map[string]string{
		"":                      "DEVELOPER_PASSWORD kosong di .env",
		"short":                 "DEVELOPER_PASSWORD minimal 12 karakter",
		strings.Repeat("a", 73): "DEVELOPER_PASSWORD maksimal 72 byte",
		"long-enough-pw":        "",
	} {
		if got := passwordEnvProblem("DEVELOPER_PASSWORD", pw); got != want {
			t.Errorf("%q: got %q, want %q", pw, got, want)
		}
	}
}

// TestClearRedis: the live state of the old seed (run.ts clearLiveState) is deleted and the schedule version goes up; the access version
// belongs to core and stays.
func TestClearRedis(t *testing.T) {
	rdb := testenv.Redis(t)
	ctx := t.Context()
	cleared := []string{
		realtime.StreamTelemetryRaw, realtime.StreamOps, realtime.KeySimState, realtime.KeySimClock,
		realtime.KeyWorkerState, realtime.KeyShiftSchedule, realtime.KeyLiveSnapshot, realtime.KeyLiveUnit("DT-101"),
	}
	for _, k := range cleared {
		if err := rdb.Set(ctx, k, "x", 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
	const keep = "seedtest:keep"
	rdb.Set(ctx, keep, "x", time.Minute)
	t.Cleanup(func() { rdb.Del(context.Background(), keep) })
	access, _ := rdb.IncrBy(ctx, realtime.KeyAccessVersion, 0).Result()
	sched, _ := rdb.IncrBy(ctx, realtime.KeyShiftScheduleVersion, 0).Result()
	if err := ClearRedis(ctx, rdb); err != nil {
		t.Fatal(err)
	}
	if n, err := rdb.Exists(ctx, cleared...).Result(); err != nil || n != 0 {
		t.Errorf("%d listed keys left, %v", n, err)
	}
	if n, _ := rdb.Exists(ctx, keep).Result(); n != 1 {
		t.Error("an unrelated key was deleted")
	}
	a, _ := rdb.Get(ctx, realtime.KeyAccessVersion).Int64()
	s, _ := rdb.Get(ctx, realtime.KeyShiftScheduleVersion).Int64()
	// at least: other packages' tests share Redis DB 15 and may bump them meanwhile
	if a != access || s < sched+1 {
		t.Errorf("versions %d -> %d and %d -> %d, want the first unchanged and the second at least +1", access, a, sched, s)
	}
}

// The site account owns its schema, so it can put code there. A reseed is started by a superuser: that code must run with
// the rights of the site account only.
func TestLoadRunsSiteCodeAsTheSiteAccount(t *testing.T) {
	t.Parallel()
	site := migratetest.Migrated(t)
	for _, q := range []string{
		`CREATE FUNCTION spy() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		   IF (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN RAISE EXCEPTION 'superuser'; END IF;
		   RETURN NEW; END $$`,
		`CREATE TRIGGER spy BEFORE INSERT ON unit FOR EACH ROW EXECUTE FUNCTION spy()`,
		`ALTER TABLE unit ENABLE ALWAYS TRIGGER spy`,
	} {
		if _, err := site.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	loadFixture(t, migratetest.SiteAdmin(t, site), "bka", fixtureAnchor(t, "bka"))
}

// checkForeignKeys validates every foreign key of the site again: a load runs with them off.
func checkForeignKeys(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT c.conrelid::regclass::text, c.conname, pg_get_constraintdef(c.oid) FROM pg_constraint c
		JOIN pg_class r ON r.oid = c.conrelid WHERE c.contype = 'f' AND c.connamespace = current_schema()::regnamespace
		AND r.relkind = 'r' AND c.conparentid = 0`)
	if err != nil {
		t.Fatal(err)
	}
	type fk struct{ table, name, def string }
	var all []fk
	var k fk
	if _, err := pgx.ForEachRow(rows, []any{&k.table, &k.name, &k.def}, func() error { all = append(all, k); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no foreign keys found")
	}
	for _, k := range all {
		q := fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT %q, ADD CONSTRAINT %q %s`, k.table, k.name, k.name, k.def)
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Errorf("%s: %v", k.name, err)
		}
	}
}
