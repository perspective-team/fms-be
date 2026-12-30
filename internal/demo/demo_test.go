package demo

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	seedload "github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
	"github.com/perspective-team/fms-be/internal/weather"
)

const (
	bkaFixture = "../../db/fixtures/bka.sql.gz"
	simNow     = "2026-12-03T02:00:00.000Z"

	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	wantDisabled     = `{"error":{"code":"NOT_FOUND","message":"Demo Panel tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
)

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	svc   *Service
	roads *road.GraphCache
	h     http.Handler
	tok   map[string]string
	timer []func() // steps queued by later(), run by hand
}

func loadBka(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	open := func() *gzip.Reader {
		f, err := os.Open(bkaFixture)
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
	head, err := seedload.ReadHeader(open())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seedload.Load(t.Context(), migratetest.SiteAdmin(t, pool), open(), head.Anchor); err != nil {
		t.Fatalf("load bka: %v", err)
	}
	seedtest.Accounts(t, pool)
}

func newHandler(svc *Service, store *auth.Store, on bool, pool *pgxpool.Pool, rdb redis.Cmdable) http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	if pool != nil {
		api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, rdb)))
	}
	RegisterRoutes(api, NewHandler(svc), Enabled(on), auth.RequireUser(store), auth.RequireAccess(store, access.KeyDispatch))
	return httpx.Wrap(mux)
}

// newBka is the demo on the bka seed with the site clock pinned.
func newBka(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	loadBka(t, pool)
	rdb := testenv.Redis(t)
	clear := func() {
		rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamOps, realtime.KeySimClock)
	}
	clear()
	t.Cleanup(clear)
	if err := rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	roads := road.NewGraphCache(pool)
	d := dispatch.NewAPIService(pool, rdb, breakdown.NewService(pool, rdb).OpenForUnit).WithRoads(roads)
	svc := NewService(pool, rdb, d, chat.NewService(pool, rdb), weather.NewService(pool, rdb), roads)
	e := &env{pool: pool, rdb: rdb, svc: svc, roads: roads, tok: map[string]string{}}
	svc.after = func(_ time.Duration, f func()) { e.timer = append(e.timer, f) }
	store := authtest.Store(t, pool, rdb)
	e.h = newHandler(svc, store, true, pool, rdb)
	for _, u := range []string{"dispatcher", "safety"} {
		tok, err := authtest.IssueControl(t.Context(), store, u)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[u] = tok
	}
	e.rec = redisrec.Attach(rdb)
	return e
}

func do(t *testing.T, h http.Handler, method, path, token, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Cookie", auth.CookieControl+"="+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func want(t *testing.T, code int, body string, wantCode int, wantBody string) {
	t.Helper()
	if code != wantCode || (wantBody != "" && body != wantBody) {
		t.Fatalf("got %d %s\nwant %d %s", code, body, wantCode, wantBody)
	}
}

var actions = [][2]string{
	{http.MethodPost, "/api/demo/scenarios/SCN-1/run"},
	{http.MethodPost, "/api/demo/speed"},
	{http.MethodPost, "/api/demo/weather"},
	{http.MethodPost, "/api/demo/reset"},
}

// TestDemoDisabled404: DEMO_PANEL_ENABLED=false answers every route 404 "Demo Panel", before the session check.
func TestDemoDisabled404(t *testing.T) {
	h := newHandler(&Service{}, auth.NewStore(auth.NewCore(nil, nil, nil, config.Config{}), "", nil, nil), false, nil, nil)
	for _, r := range append([][2]string{{http.MethodGet, "/api/demo/scenarios"}}, actions...) {
		code, body := do(t, h, r[0], r[1], "", `{`)
		want(t, code, body, http.StatusNotFound, wantDisabled)
	}
}

// Speed body: zod issues in schema order, the parsed body back; probed with zod 4.6.7 of the old repo.
func TestSpeedBody(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ body, msg string }{
		{`{"speed":0.1}`, "Terlalu kecil: diharapkan number menjadi >=0.25 (body.speed"},
		{`{"speed":61}`, "Terlalu besar: diharapkan number menjadi <=60 (body.speed"},
		{`{"speed":"x"}`, "Input tidak valid: diharapkan number, diterima string (body.speed"},
		{`{"speed":null}`, "Input tidak valid: diharapkan number, diterima null (body.speed"},
		{`{"paused":"x","speed":0.1}`, "Terlalu kecil"},
		{`{"paused":null}`, "Input tidak valid: diharapkan boolean, diterima null (body.paused"},
		{`null`, "Input tidak valid: diharapkan object, diterima null"},
		{`[]`, "Input tidak valid: diharapkan object, diterima array"},
		{``, "Body permintaan bukan JSON yang valid."},
		{`{`, "Body permintaan bukan JSON yang valid."},
		{`{} x`, "Body permintaan bukan JSON yang valid."},
	} {
		_, errs := parseSpeed(ctx, []byte(c.body))
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), c.msg) {
			t.Errorf("%s: %v, want %q", c.body, errs, c.msg)
		}
	}
	in, errs := parseSpeed(ctx, []byte(`{"paused":true,"speed":2,"junk":1}`))
	if errs != nil || *in.Speed != 2 || !*in.Paused {
		t.Fatalf("valid body: %v %+v", errs, in)
	}
}

// The scenario list is the file after zod's looseObject: id, title, kind first, numbers as JSON.stringify writes them.
func TestScenariosShape(t *testing.T) {
	f, err := loadScenarios("bka")
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(f.list[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(b), `{"id":"SCN-01","title":"Ban pecah di KM 5","kind":"breakdown","unit_id":"DT-204",`) ||
		!strings.Contains(string(b), `"km":5}`) {
		t.Errorf("scenario = %s", b)
	}
	w, err := loadScenarios("wbn")
	if err != nil || !slices.Equal(w.ids, []string{"SCN-04", "SCN-05"}) {
		t.Errorf("wbn ids %v %v", w.ids, err)
	}
	text, err := quick("bka", "BC03", map[string]string{"jam": "10.15"})
	if err != nil || !strings.Contains(text, "10.15") || strings.Contains(text, "{jam}") {
		t.Errorf("BC03 = %q %v", text, err)
	}
	if s, _ := quick("bka", "NOPE", nil); s != "" {
		t.Errorf("unknown code = %q", s)
	}
}

// mbma has no scenarios (an empty list, not null) but has its own fleets and units for a reset.
func TestMbmaFiles(t *testing.T) {
	if m, err := loadScenarios("mbma"); err != nil || m.list == nil || len(m.ids) != 0 {
		t.Errorf("mbma %v %v", m, err)
	}
	if s, err := loadSeed("mbma"); err != nil || len(s.fleets) != 4 || len(s.initial) != 193 || len(s.routes) == 0 {
		t.Errorf("mbma seed: %d fleets, %d units, %d routes, %v", len(s.fleets), len(s.initial), len(s.routes), err)
	}
}

// TestAccessDemo: no session 401 everywhere; a role without the dispatch key 403 on every action even with a bad
// body or id (demo.controller.test.ts "tanpa hak akses: ditolak sebelum reset jalan"); the list only needs a login.
func TestAccessDemo(t *testing.T) {
	e := newBka(t)
	for _, r := range append([][2]string{{http.MethodGet, "/api/demo/scenarios"}}, actions...) {
		code, body := do(t, e.h, r[0], r[1], "", `{`)
		want(t, code, body, http.StatusUnauthorized, wantUnauthorized)
	}
	for _, r := range actions {
		code, body := do(t, e.h, r[0], r[1], e.tok["safety"], `{`)
		want(t, code, body, http.StatusForbidden, wantForbidden)
	}
	if lines := e.rec.Lines(); len(lines) != 0 {
		t.Errorf("refused requests published %q", lines)
	}
	code, body := do(t, e.h, http.MethodGet, "/api/demo/scenarios", e.tok["safety"], "")
	want(t, code, body, http.StatusOK, "")
	if !strings.HasPrefix(body, `{"data":[{"id":"SCN-01","title":"Ban pecah di KM 5","kind":"breakdown"`) {
		t.Errorf("list = %.200s", body)
	}
	code, body = do(t, e.h, http.MethodPost, "/api/demo/scenarios/SCN-1/run", e.tok["dispatcher"], "")
	want(t, code, body, http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola /^SCN-\\d{2}$/."}}`)
	code, body = do(t, e.h, http.MethodPost, "/api/demo/scenarios/SCN-99/run", e.tok["dispatcher"], "")
	want(t, code, body, http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Skenario tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
}

// Speed, weather and the simulator scenarios: the commands in the old order and the answers.
func TestDemoActions(t *testing.T) {
	e := newBka(t)
	d := e.tok["dispatcher"]
	code, body := do(t, e.h, http.MethodPost, "/api/demo/speed", d, `{"speed":4,"paused":false}`)
	want(t, code, body, http.StatusOK, `{"data":{"speed":4,"paused":false}}`)
	code, body = do(t, e.h, http.MethodPost, "/api/demo/speed", d, `{"paused":true}`)
	want(t, code, body, http.StatusOK, `{"data":{"paused":true}}`)
	code, body = do(t, e.h, http.MethodPost, "/api/demo/weather", d, `{"condition":"kabut"}`)
	want(t, code, body, http.StatusOK, `{"data":{"condition":"kabut"}}`)
	code, body = do(t, e.h, http.MethodPost, "/api/demo/scenarios/SCN-02/run", d, "")
	want(t, code, body, http.StatusOK, `{"data":{"id":"SCN-02","started":"`+simNow+`"}}`)
	code, body = do(t, e.h, http.MethodPost, "/api/demo/scenarios/SCN-08/run", d, "")
	want(t, code, body, http.StatusOK, "")
	code, body = do(t, e.h, http.MethodPost, "/api/demo/scenarios/SCN-05/run", d, "")
	want(t, code, body, http.StatusOK, "")
	wantLines(t, e.rec.Lines(), []string{
		`PUBLISH cmd:sim {"cmd":"resume"}`,
		`PUBLISH cmd:sim {"cmd":"set_speed","speed":4}`,
		`PUBLISH cmd:sim {"cmd":"pause"}`,
		`PUBLISH cmd:sim {"cmd":"weather","condition":"kabut"}`,
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"weather_changed","condition":"kabut"}`,
		`PUBLISH cmd:sim {"cmd":"run_scenario","scenarioId":"SCN-02"}`,
		`PUBLISH cmd:sim {"cmd":"offline","unitId":"DT-302","seconds":90}`,
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"suggestion_evaluate"}`,
	})
}

func wantLines(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("redis writes\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

// SCN-04 and SCN-09: the first steps at once, the later ones when the timer fires (delay follows sim speed).
func TestDemoTimedScenarios(t *testing.T) {
	e := newBka(t)
	ctx := t.Context()
	var delays []time.Duration
	e.svc.after = func(d time.Duration, f func()) { delays = append(delays, d); e.timer = append(e.timer, f) }
	e.rdb.HSet(ctx, realtime.KeySimClock, "speed", "2")
	if _, err := e.svc.Run(ctx, "SCN-04", "dispatcher"); err != nil {
		t.Fatal(err)
	}
	lines := e.rec.Lines()
	if len(lines) < 3 || !strings.Contains(lines[0], `"quickCode":"BC01"`) || !strings.Contains(strings.Join(lines, "\n"), `"condition":"hujan_lebat"`) {
		t.Errorf("SCN-04 first steps %q", lines)
	}
	e.rec.Reset()
	e.timer[0]()
	if got := strings.Join(e.rec.Lines(), "\n"); !strings.Contains(got, `"condition":"cerah"`) || !strings.Contains(got, `"quickCode":"BC06"`) {
		t.Errorf("SCN-04 later steps %q", got)
	}
	e.rec.Reset()
	if _, err := e.svc.Run(ctx, "SCN-09", "dispatcher"); err != nil {
		t.Fatal(err)
	}
	// 10.15 is 10.00 WITA plus 15 minutes in the broadcast text
	wantContains(t, "SCN-09", strings.Join(e.rec.Lines(), "\n"),
		`"type":"geofence_changed","geofenceId":"GF-RZ-BLAST"`, `"type":"zone","data":{"unitId":"","geofenceId":"GF-RZ-BLAST","kind":"enter"`,
		`"quickCode":"BC03"`, `"status":"standby","reasonCode":"S08","source":"dispatcher"`,
		`{"cmd":"set_status","unitId":"EX-01","status":"standby","reasonCode":"S08"}`, "10.15")
	var active bool
	if err := e.pool.QueryRow(ctx, `SELECT is_active FROM geofence WHERE id = 'GF-RZ-BLAST'`).Scan(&active); err != nil || !active {
		t.Fatalf("blast zone active %v %v", active, err)
	}
	e.rec.Reset()
	e.timer[1]()
	wantContains(t, "SCN-09 later steps", strings.Join(e.rec.Lines(), "\n"), `"kind":"exit"`, `"status":"operating","reasonCode":null`)
	if !slices.Equal(delays, []time.Duration{90 * time.Second, 120 * time.Second}) {
		t.Errorf("delays %v, want 180 s and 240 s at speed 2", delays)
	}
}

func wantContains(t *testing.T, what, got string, parts ...string) {
	t.Helper()
	for _, w := range parts {
		if !strings.Contains(got, w) {
			t.Errorf("%s misses %s in %s", what, w, got)
		}
	}
}

// demo.service.test.ts "reset mengembalikan F1 sampai F5, fleet buatan nonaktif, skenario SCN-06 jalan lagi", plus
// TestResetPublishOrder: the publishes after the commit in the old order.
func TestResetRestoresSeedFleets(t *testing.T) {
	e := newBka(t)
	ctx := t.Context()
	dispatcherChanges(t, e)
	_, err := e.svc.Run(ctx, "SCN-06", "dispatcher")
	if err == nil || err.Error() != "EX-05 sudah aktif. Reset demo dulu untuk mengulang." {
		t.Fatalf("SCN-06 with EX-05 in use: %v", err)
	}
	var openBd int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM breakdown WHERE status <> 'resolved'`).Scan(&openBd); err != nil {
		t.Fatal(err)
	}
	cached, err := e.roads.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	n, err := e.svc.Reset(ctx, "dispatcher")
	if err != nil || n != openBd {
		t.Fatalf("reset = %d, %v (open breakdowns %d)", n, err, openBd)
	}
	wantSeedRows(t, e)
	if again, _ := e.roads.Get(ctx); again == cached {
		t.Error("the road graph cache was not reset after a site road opened again")
	}
	wantKinds := []string{
		`road_changed`, `{"type":"site_changed","data":{"kind":"road"}}`,
		`{"cmd":"weather","condition":"cerah"}`, `weather_changed`, `{"cmd":"reset"}`, `demo_reset`,
		`{"type":"order_updated","data":{"kind":"reset"}}`, `{"type":"site_changed","data":{"kind":"fleets"}}`,
		`{"type":"site_changed","data":{"kind":"geofence"}}`,
	}
	if openBd > 0 {
		wantKinds = append([]string{"breakdown_updated"}, wantKinds...)
	}
	wantLines(t, resetKinds(e.rec.Lines()), wantKinds)
	wantSCN06Again(t, e)
}

// The open orders are cancelled and announced once each; an order that is made while the reset runs (the simulator drops
// it) is cancelled after `reset`. The operators picked for the tablets are forgotten and the seed fleets get their haul
// group back.
func TestResetCancelsOrders(t *testing.T) {
	e := newBka(t)
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE dispatch_order SET status = 'cancelled' WHERE status IN ('sent', 'acknowledged', 'in_progress')`)
	exec(`INSERT INTO dispatch_order (unit_id, kind, status) VALUES ('DT-201', 'standby', 'sent'), ('DT-202', 'next_dump', 'in_progress')`)
	exec(`UPDATE fleet SET haul_group = 'internal' WHERE id = 'F1'`)
	key := realtime.KeyTabletExpected("DT-201")
	if err := e.rdb.Set(ctx, key, "OPR-1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	// the weather is set between the commit and `reset`: that is when the late order arrives
	e.rdb.AddHook(lateOrder{func() {
		exec(`INSERT INTO dispatch_order (unit_id, kind, status) VALUES ('DT-203', 'standby', 'sent')`)
	}})
	e.rec.Reset()
	if _, err := e.svc.Reset(ctx, "dispatcher"); err != nil {
		t.Fatal(err)
	}
	var sim []string
	for _, l := range e.rec.Lines() {
		if c, ok := strings.CutPrefix(l, "PUBLISH cmd:sim "); ok && !strings.Contains(c, "weather") {
			sim = append(sim, regexp.MustCompile(`,"orderId":\d+`).ReplaceAllString(c, ""))
		}
	}
	if len(sim) == 4 {
		slices.Sort(sim[:2]) // the order inside one cancel is not fixed
	}
	wantLines(t, sim, []string{
		`{"cmd":"cancel_order","unitId":"DT-201"}`, `{"cmd":"cancel_order","unitId":"DT-202"}`, `{"cmd":"reset"}`,
		`{"cmd":"cancel_order","unitId":"DT-203"}`,
	})
	var left int
	var group *string
	if err := e.pool.QueryRow(ctx, `SELECT count(*), (SELECT haul_group FROM fleet WHERE id = 'F1') FROM dispatch_order
		WHERE status IN ('sent', 'acknowledged', 'in_progress')`).Scan(&left, &group); err != nil || left != 0 || group != nil {
		t.Errorf("%d open orders, haul group %v, %v", left, group, err)
	}
	if n := e.rdb.Exists(ctx, key).Val(); n != 0 {
		t.Error("the picked operator is still expected")
	}
}

// lateOrder runs do when the weather command goes to the simulator.
type lateOrder struct{ do func() }

func (lateOrder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h lateOrder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if a := cmd.Args(); len(a) == 3 && a[1] == "cmd:sim" && strings.Contains(fmt.Sprintf("%s", a[2]), `"weather"`) {
			h.do()
		}
		return next(ctx, cmd)
	}
}

func (lateOrder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// dispatcherChanges: a dispatcher made an active fleet F6 on the front GF-LZ-05 (no excavator), changed F2 and moved
// DT-305 into F6.
func dispatcherChanges(t *testing.T, e *env) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO route (id, name, kind, fleet_id, from_node, to_node, node_ids, edges, length_m, geom)
		 SELECT replace(id, 'F5', 'F6'), name, kind, NULL, from_node, to_node, node_ids, edges, length_m, geom FROM route WHERE id IN ('R-F5-HAUL', 'R-F5-RETURN')`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, dump_geofence_id, haul_route_id, return_route_id, is_active, calibration)
		 SELECT 'F6', 'Fleet EX-02 baru', NULL, 'COAL', 'GF-LZ-05', 'GF-DZ-ROM', 'R-F6-HAUL', 'R-F6-RETURN', true, calibration FROM fleet WHERE id = 'F5'`,
		`UPDATE route SET fleet_id = 'F6' WHERE id IN ('R-F6-HAUL', 'R-F6-RETURN')`,
		`UPDATE fleet SET name = 'Fleet Barat', dump_geofence_id = 'GF-DZ-T2', calibration = '{}' WHERE id = 'F2'`,
		`UPDATE fleet SET name = 'Fleet EX-02' WHERE id = 'F6'`,
		`UPDATE fleet_assignment SET ended_at = '` + simNow + `' WHERE unit_id = 'DT-305' AND ended_at IS NULL`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, reason, dump_geofence_id) VALUES ('DT-305', 'F6', '` + simNow + `', 'uji', 'GF-DZ-T2')`,
		`UPDATE geofence SET material_code = 'OB' WHERE id = 'GF-LZ-05'`,
		`UPDATE road_segment SET is_active = false WHERE id = 'E18'`,
	} {
		if _, err := e.pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// wantSeedRows: F2 as seeded, F6 off with its id in the name, DT-305 out of a fleet without a dump override,
// GF-LZ-05 back to COAL and E18 open again.
func wantSeedRows(t *testing.T, e *env) {
	t.Helper()
	ctx := t.Context()
	var f2Name, f2Dump, f6Name string
	var f2Cal json.RawMessage
	var f2Active, f6Active bool
	if err := e.pool.QueryRow(ctx, `SELECT name, dump_geofence_id, calibration, is_active FROM fleet WHERE id = 'F2'`).Scan(&f2Name, &f2Dump, &f2Cal, &f2Active); err != nil {
		t.Fatal(err)
	}
	seed, _ := loadSeed("bka")
	if f2Name != seed.fleets[1].Name || f2Dump != seed.fleets[1].DumpGeofence || !f2Active || jsonbOf(t, e, seed.fleets[1].Calibration) != string(f2Cal) {
		t.Errorf("F2 = %s %s %v %s", f2Name, f2Dump, f2Active, f2Cal)
	}
	if err := e.pool.QueryRow(ctx, `SELECT name, is_active FROM fleet WHERE id = 'F6'`).Scan(&f6Name, &f6Active); err != nil || f6Name != "Fleet EX-02 (F6)" || f6Active {
		t.Errorf("F6 = %s %v %v", f6Name, f6Active, err)
	}
	var asg, dumpOverride *string
	if err := e.pool.QueryRow(ctx, `SELECT fleet_id, dump_geofence_id FROM fleet_assignment WHERE unit_id = 'DT-305' AND ended_at IS NULL`).Scan(&asg, &dumpOverride); err != nil || asg != nil || dumpOverride != nil {
		t.Errorf("DT-305 fleet %v dump %v %v", asg, dumpOverride, err)
	}
	var mat string
	var e18 bool
	if err := e.pool.QueryRow(ctx, `SELECT (SELECT material_code FROM geofence WHERE id = 'GF-LZ-05'), (SELECT is_active FROM road_segment WHERE id = 'E18')`).Scan(&mat, &e18); err != nil || mat != "COAL" || !e18 {
		t.Errorf("GF-LZ-05 material %s, E18 active %v, %v", mat, e18, err)
	}
}

// resetKinds shortens the publishes after the reset commit to what their order is checked by.
func resetKinds(lines []string) []string {
	var kinds []string
	for _, l := range lines {
		switch {
		case strings.Contains(l, `"type":"breakdown_updated"`):
			if len(kinds) == 0 || kinds[len(kinds)-1] != "breakdown_updated" {
				kinds = append(kinds, "breakdown_updated")
			}
		case strings.Contains(l, `"type":"road_changed","segmentIds":["E18"]`):
			kinds = append(kinds, "road_changed")
		case strings.HasPrefix(l, "PUBLISH ui:events "):
			kinds = append(kinds, strings.TrimPrefix(l, "PUBLISH ui:events "))
		case strings.HasPrefix(l, "PUBLISH cmd:sim "):
			kinds = append(kinds, strings.TrimPrefix(l, "PUBLISH cmd:sim "))
		case strings.Contains(l, `"type":"weather_changed"`):
			kinds = append(kinds, "weather_changed")
		case strings.Contains(l, `"type":"demo_reset"`):
			kinds = append(kinds, "demo_reset")
		default:
			kinds = append(kinds, l)
		}
	}
	return kinds
}

// wantSCN06Again: SCN-06 runs again, F5 on, assign_fleet orders for DT-305 and DT-306 (an order needs the trucks in
// the live snapshot, as the old test's liveSnapshotJson gave).
func wantSCN06Again(t *testing.T, e *env) {
	t.Helper()
	ctx := t.Context()
	if err := e.rdb.Set(ctx, "live:snapshot", `[{"id":"DT-305","st":"standby"},{"id":"DT-306","st":"standby"},{"id":"EX-05","st":"standby"}]`, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Run(ctx, "SCN-06", "dispatcher"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.pool.Query(ctx, `SELECT unit_id, fleet_id FROM dispatch_order
	  WHERE unit_id IN ('DT-305', 'DT-306') AND kind = 'assign_fleet' AND status = 'sent' ORDER BY unit_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var u, f string
		if err := rows.Scan(&u, &f); err != nil {
			t.Fatal(err)
		}
		got = append(got, u+" "+f)
	}
	if !slices.Equal(got, []string{"DT-305 F5", "DT-306 F5"}) {
		t.Errorf("orders %v", got)
	}
}

// jsonbOf is the jsonb text Postgres stores for raw.
func jsonbOf(t *testing.T, e *env, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT $1::jsonb::text`, string(raw)).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// roads.service.test.ts "demo reset setelah pecah ruas" and "demo reset setelah ruas pecahan dinonaktifkan": after E05
// is split (and the piece closed) the reset keeps the F1 routes whole LineStrings through the new piece.
func TestResetAfterSplit(t *testing.T) {
	for _, closePiece := range []bool{false, true} {
		t.Run(map[bool]string{false: "split", true: "piece closed"}[closePiece], func(t *testing.T) {
			e := newBka(t)
			ctx := t.Context()
			var far, near geo.LonLat
			if err := e.pool.QueryRow(ctx, `
			  WITH s AS (SELECT geom, ST_Azimuth(ST_LineInterpolatePoint(geom, 0.49), ST_LineInterpolatePoint(geom, 0.51)) AS az,
			                    ST_LineInterpolatePoint(geom, 0.5)::geography AS mid FROM road_segment WHERE id = 'E05')
			  SELECT ST_X(ST_Project(mid, 150, az + pi() / 2)::geometry), ST_Y(ST_Project(mid, 150, az + pi() / 2)::geometry),
			         ST_X(ST_Project(mid, 5, az + pi() / 2)::geometry), ST_Y(ST_Project(mid, 5, az + pi() / 2)::geometry) FROM s`,
			).Scan(&far[0], &far[1], &near[0], &near[1]); err != nil {
				t.Fatal(err)
			}
			ed := road.NewEditorService(e.pool, e.rdb, e.roads)
			r, err := ed.Create(ctx, road.CreateRoadInput{
				RoadCode: "JC-01", RoadName: "Jalan Uji", Kind: "access",
				SpeedLimitKmh: 20, WidthM: 15, TwoWay: true, Coordinates: []geo.LonLat{far, near},
			}, "dispatcher")
			if err != nil || !slices.Equal(r.Split, []string{"E05", "E-001"}) {
				t.Fatalf("split E05: %+v %v", r, err)
			}
			if closePiece {
				if _, err := e.pool.Exec(ctx, `UPDATE road_segment SET is_active = false WHERE id = 'E-001'`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := e.svc.Reset(ctx, "dispatcher"); err != nil {
				t.Fatal(err)
			}
			var n, lines, withPiece int
			var pieceActive bool
			if err := e.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE GeometryType(geom) = 'LINESTRING'),
			    count(*) FILTER (WHERE edges @> '[{"edge":"E-001"}]'),
			    (SELECT is_active FROM road_segment WHERE id = 'E-001')
			  FROM route WHERE fleet_id = 'F1'`).Scan(&n, &lines, &withPiece, &pieceActive); err != nil {
				t.Fatal(err)
			}
			if n != 2 || lines != 2 || withPiece == 0 || !pieceActive {
				t.Errorf("F1 routes %d, LineStrings %d, through E-001 %d, E-001 active %v", n, lines, withPiece, pieceActive)
			}
		})
	}
}
