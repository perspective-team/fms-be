package sites

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/kpi"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/site"
)

// What is tested: a site or a part of it that does not answer costs only itself, and each role gets only what it may see.

var testRoles = access.Map{
	"owner":      {HomeKey: access.KeyOverview, Keys: []string{access.KeyOverview, access.KeyAlerts}},
	"dispatcher": {HomeKey: access.KeyLive, Keys: []string{access.KeyLive}},
	"chatter":    {HomeKey: access.KeyChat, Keys: []string{access.KeyChat}},
}

const kpiJSON = `{"start":"2026-12-26T22:00:00.000Z","end":"2026-12-27T10:00:00.000Z","shiftName":"Shift Siang","production":{
	"LIM":{"actual":3120,"target":6000,"unit":"WMT","label":"Limonit","sort":2,"active":true},
	"SAP":{"actual":5,"target":1200,"unit":"WMT","label":"Saprolit","sort":1,"active":true},
	"OLD":{"actual":9,"target":9,"unit":"WMT","label":"Lama","sort":3,"active":false},
	"NIL":{"actual":0,"target":0,"unit":"WMT","label":"Kosong","sort":4,"active":true}},
	"units":{"operating":81,"delay":1,"standby":20,"breakdown":5,"maintenance":1,"offline":0},"openAlerts":3}`

// fakes opens every test site; a site without an entry hangs until the read is given up.
type fakes struct {
	pool  *pgxpool.Pool
	rdb   map[string]*redis.Client
	opens atomic.Int32
}

func (f *fakes) open(ctx context.Context, row site.Row) (*pgxpool.Pool, *redis.Client, error) {
	if c := f.rdb[row.ID]; c != nil {
		return f.pool, c, nil
	}
	f.opens.Add(1)
	<-ctx.Done()
	return nil, nil, ctx.Err()
}

// redisOf is an empty Redis number per site, high so it does not meet a dev stack.
func redisOf(t *testing.T, n int) *redis.Client {
	t.Helper()
	testenv.Redis(t) // skips without a test Redis
	c, err := redisx.OpenDB(t.Context(), os.Getenv("TEST_REDIS_URL"), n)
	if err != nil {
		t.Fatal(err)
	}
	clean := func() {
		for _, k := range []string{realtime.StreamTelemetryRaw, realtime.KeyLiveKpiShift, realtime.KeyLiveSnapshot, realtime.KeySimClock} {
			c.Del(context.Background(), k)
		}
	}
	clean()
	t.Cleanup(func() { clean(); _ = c.Close() })
	return c
}

// fill gives a site a worker that took its last telemetry age ago.
func fill(t *testing.T, c *redis.Client, age time.Duration, kpi string) {
	t.Helper()
	ctx, id := t.Context(), strconv.FormatInt(time.Now().Add(-age).UnixMilli(), 10)+"-3"
	c.Del(ctx, realtime.StreamTelemetryRaw)
	if err := errors.Join(
		c.XAdd(ctx, &redis.XAddArgs{Stream: realtime.StreamTelemetryRaw, ID: id, Values: []string{"d", "{}"}}).Err(),
		c.XGroupCreate(ctx, realtime.StreamTelemetryRaw, "lain", "0").Err(),
		c.XGroupCreate(ctx, realtime.StreamTelemetryRaw, realtime.GroupWorker, id).Err(),
		c.HSet(ctx, realtime.KeySimClock, "simTime", "2026-12-27T03:30:00.000Z").Err(),
		c.Set(ctx, realtime.KeyLiveSnapshot, `[{"id":"DT-1","lon":121,"lat":-3,"st":"delay","operatorId":"rahasia"}]`, 0).Err(),
	); err != nil {
		t.Fatal(err)
	}
	if kpi != "" {
		if err := c.Set(ctx, realtime.KeyLiveKpiShift, kpi, 0).Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func at(id, role string) auth.AccountSite {
	return auth.AccountSite{Row: site.Row{ID: id, Name: "Site " + id}, RoleID: role, BaseRole: role}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOverviewOneSiteHangs(t *testing.T) {
	c := redisOf(t, 10)
	fill(t, c, 4*time.Second, kpiJSON)
	f := &fakes{rdb: map[string]*redis.Client{"bka": c}}
	s := NewService(nil, f.open)
	start := time.Now()
	rows := s.overview(t.Context(), testRoles, []auth.AccountSite{at("mbma", "dispatcher"), at("bka", "owner"), at("bka", "hilang")})
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
	if got, want := asJSON(t, rows[0]), `{"id":"mbma","name":"Site mbma","href":"/mbma/live","state":"unavailable","ageS":null,"units":null,"production":[],"openAlerts":null}`; got != want {
		t.Errorf("hanging site\n got %s\nwant %s", got, want)
	}
	if rows[1].AgeS == nil || *rows[1].AgeS < 4 || *rows[1].AgeS > 6 {
		t.Fatalf("age = %v", rows[1].AgeS)
	}
	*rows[1].AgeS = 4
	if got, want := asJSON(t, rows[1]), `{"id":"bka","name":"Site bka","href":"/bka/overview","state":"live","ageS":4,`+
		`"units":{"operating":81,"delay":1,"standby":20,"breakdown":5,"maintenance":1,"offline":0},`+
		`"production":[{"label":"Saprolit","unit":"WMT","actual":5,"target":1200},{"label":"Limonit","unit":"WMT","actual":3120,"target":6000}],"openAlerts":3}`; got != want {
		t.Errorf("live site\n got %s\nwant %s", got, want)
	}
	if rows[2].Href != nil {
		t.Errorf("a role without a menu has the link %s", *rows[2].Href)
	}
	// a second load while the first read still hangs waits for the same read
	s.overview(t.Context(), testRoles, []auth.AccountSite{at("mbma", "dispatcher")})
	if n := f.opens.Load(); n != 1 {
		t.Errorf("reads of the hanging site = %d, want 1", n)
	}
}

func TestOverviewStates(t *testing.T) {
	c := redisOf(t, 10)
	s := NewService(nil, (&fakes{rdb: map[string]*redis.Client{"bka": c}}).open)
	state := func() SiteSummaryDTO {
		return s.overview(t.Context(), testRoles, []auth.AccountSite{at("bka", "owner")})[0]
	}

	if d := state(); d.State != stateEmpty || d.AgeS != nil {
		t.Errorf("no stream = %s %v", d.State, d.AgeS)
	}
	fill(t, c, 4*time.Second, "")
	if d := state(); d.State != stateEmpty || d.AgeS == nil { // the age tells the page that the units do send
		t.Errorf("telemetry without KPI = %s %v", d.State, d.AgeS)
	}
	fill(t, c, 14*time.Minute, kpiJSON)
	if d := state(); d.State != stateStale || d.AgeS == nil || *d.AgeS < 840 || d.Units != nil {
		t.Errorf("old telemetry = %s", asJSON(t, d))
	}
	fill(t, c, -2*time.Second, kpiJSON) // the clock of Redis is a little ahead
	if d := state(); d.State != stateLive || *d.AgeS != 0 {
		t.Errorf("clock ahead = %s", asJSON(t, d))
	}
	fill(t, c, 4*time.Second, "<html>")
	if d := state(); d.State != stateUnavailable {
		t.Errorf("broken KPI = %s", d.State)
	}
}

func TestWall(t *testing.T) { //nolint:cyclop // one scenario
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO alert (type, severity, title, location_label, target_roles, created_at) VALUES
			('breakdown', 'critical', 'Lama', 'KM 1', '{owner}', '2026-12-27T01:30:00Z'),
			('breakdown', 'warning', 'Baru', NULL, '{owner,dispatcher}', '2026-12-27T03:29:50Z'),
			('breakdown', 'info', 'Info', NULL, '{owner}', '2026-12-27T03:29:55Z'),
			('breakdown', 'critical', 'Orang lain', NULL, '{safety}', '2026-12-27T03:00:00Z')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	a, b := redisOf(t, 10), redisOf(t, 11)
	fill(t, a, time.Second, kpiJSON)
	fill(t, b, 14*time.Minute, kpiJSON)
	s := NewService(nil, (&fakes{pool: pool, rdb: map[string]*redis.Client{"bka": a, "wbn": b}}).open)
	rows := s.wall(t.Context(), testRoles, []auth.AccountSite{
		at("bka", "dispatcher"), at("wbn", "owner"), at("mbma", "owner"), at("bka", "chatter"), at("bka", "hilang"),
	})

	live := rows[0].Live
	if live == nil {
		t.Fatal("no live card")
	}
	if got, want := asJSON(t, live), `{"now":"2026-12-27T03:30:00.000Z","clock":"11.30","tz":"WITA","shiftName":"Shift Siang","progress":0.4583333333333333,`+
		`"units":[["DT-1",121,-3,"delay"]],"hourly":null}`; got != want {
		t.Errorf("card\n got %s\nwant %s", got, want)
	}
	if got, want := asJSON(t, rows[0].Alerts), `[{"id":2,"severity":"warning","title":"Baru","location":null,"ageS":10}]`; got != want {
		t.Errorf("alerts of a dispatcher\n got %s\nwant %s", got, want)
	}
	if rows[1].State != stateStale || rows[1].Live != nil || len(rows[1].Alerts) == 0 || rows[1].Alerts[0].Title != "Baru" {
		t.Errorf("stale site = %s", asJSON(t, rows[1]))
	}
	if rows[2].State != stateUnavailable || rows[2].Live != nil || rows[2].Alerts != nil {
		t.Errorf("hanging site = %s", asJSON(t, rows[2]))
	}
	if rows[3].Live == nil || rows[3].Live.Hourly != nil || asJSON(t, rows[3].Alerts) != "[]" {
		t.Errorf("role without those menus = %s", asJSON(t, rows[3]))
	}
	if rows[4].Live != nil || asJSON(t, rows[4].Alerts) != "[]" {
		t.Errorf("deleted role = %s", asJSON(t, rows[4]))
	}

	// the chart: only hours that are over, and a database that fails costs the chart and the alerts, not the card
	hourly := s.wall(t.Context(), testRoles, []auth.AccountSite{at("bka", "owner")})[0].Live.Hourly
	if hourly == nil || hourly.Label != "Saprolit" || hourly.Plan != 100 || len(hourly.Hours) != 12 || hourly.Hours[0].Hour != "06" ||
		hourly.Hours[4].Volume == nil || hourly.Hours[5].Volume != nil {
		t.Errorf("chart = %s", asJSON(t, hourly))
	}
	pool.Close()
	s = NewService(nil, (&fakes{pool: pool, rdb: map[string]*redis.Client{"bka": a}}).open)
	if d := s.wall(t.Context(), testRoles, []auth.AccountSite{at("bka", "owner")})[0]; d.Live == nil || d.Live.Hourly != nil || d.Alerts != nil {
		t.Errorf("database down = %s", asJSON(t, d))
	}
}

func TestChartCountsOneMaterialPerFinishedHour(t *testing.T) {
	start := time.Date(2026, 12, 26, 22, 0, 0, 0, time.UTC)
	row := func(h int, code string, v float64) report.HourlyProductionRow {
		return report.HourlyProductionRow{Hour: start.Add(time.Duration(h) * time.Hour), MaterialCode: code, Volume: v}
	}
	d := chart(kpiMaterial{code: "SAP", Production: kpi.Production{Target: 1200}},
		[]report.HourlyProductionRow{row(0, "SAP", 90), row(0, "LIM", 900), row(5, "SAP", 40)}, time.UTC, start, 12, start.Add(330*time.Minute))
	if got, want := asJSON(t, d.Hours[:6]), `[{"hour":"22","volume":90},{"hour":"23","volume":0},{"hour":"00","volume":0},`+
		`{"hour":"01","volume":0},{"hour":"02","volume":0},{"hour":"03","volume":null}]`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}
