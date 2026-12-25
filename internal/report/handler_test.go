package report

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	// dayQuery is the period of testDay: custom from that date (to defaults to from, and it is long past).
	dayQuery = "period=custom&from=" + testDay
)

// httpEnv serves the report routes behind the real access middleware and the site state, like cmd/api.
type httpEnv struct {
	*fixture
	h      http.Handler
	tokens map[string]string // user id to control session token
	rec    *redisrec.Recorder
}

func newHTTP(t *testing.T) *httpEnv {
	t.Helper()
	f := newFixture(t)
	store := auth.NewStore(f.pool, f.rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(f.pool, f.rdb)))
	RegisterRoutes(api, NewHandler(f.svc, f.rdb), store)
	e := &httpEnv{fixture: f, h: httpx.Wrap(mux), tokens: map[string]string{}}
	// The access map has the six built-in roles only (a role outside them has no access, like the old ROLES). nokeys is
	// such a role; onlyfuel is the maintenance role cut down to the fuel key.
	for _, q := range []string{
		`INSERT INTO role (id, name, sort, full_access, home_key) VALUES ('nokeys', 'Tanpa akses', 7, false, 'live')`,
		`DELETE FROM role_access WHERE role_id = 'maintenance' AND access_key <> 'fuel'`,
		`INSERT INTO app_user (id, full_name, role, password_hash) VALUES
		   ('dispatcher', 'Rizky', 'dispatcher', 'x'), ('safety', 'Dewi', 'safety', 'x'),
		   ('nokeys', 'Tamu', 'nokeys', 'x'), ('onlyfuel', 'Bahan bakar', 'maintenance', 'x')`,
	} {
		f.exec(t, q)
	}
	for _, id := range []string{"dispatcher", "safety", "nokeys", "onlyfuel"} {
		tok, err := store.IssueControl(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		e.tokens[id] = tok
	}
	e.rec = redisrec.Attach(f.rdb)
	return e
}

// do sends one request as user ("" is no session); lang "en" sets the language cookie.
func (e *httpEnv) do(t *testing.T, method, path, user, body, lang string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tokens[user])
	}
	if lang != "" {
		req.Header.Set("Cookie", "fms_lang="+lang)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *httpEnv) get(t *testing.T, path, user string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodGet, path, user, "", "")
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, body)
	}
}

// Every route: no session is 401, a role without the key is 403 even with an invalid query or body (requireAccess ran
// before the input was read), and a role with the key reaches the handler.
func TestAccessReports(t *testing.T) {
	e := newHTTP(t)
	routes := []struct {
		method, path, badPath, body, badBody string
		key                                  string
		ok                                   int
	}{
		{http.MethodGet, "/api/production?" + dayQuery, "/api/production?period=bogus", "", "", access.KeyProduction, http.StatusOK},
		{http.MethodGet, "/api/production/cycles?unit=DT-101&" + dayQuery, "/api/production/cycles?unit=x", "", "", access.KeyProduction, http.StatusOK},
		{http.MethodGet, "/api/fuel?" + dayQuery, "/api/fuel?period=bogus", "", "", access.KeyFuel, http.StatusOK},
		{http.MethodGet, "/api/fuel/units/DT-101/hourly?" + dayQuery, "/api/fuel/units/x/hourly?period=bogus", "", "", access.KeyFuel, http.StatusOK},
		{http.MethodGet, "/api/safety?" + dayQuery, "/api/safety?period=bogus", "", "", access.KeySafety, http.StatusOK},
		{http.MethodGet, "/api/breakdowns/stats?" + dayQuery, "/api/breakdowns/stats?period=bogus", "", "", access.KeyMaintenance, http.StatusOK},
		{http.MethodPatch, "/api/safety/overspeed/1", "/api/safety/overspeed/abc", `{"status":"closed"}`, `{"status":"bogus"}`, access.KeySafety, http.StatusNotFound},
	}
	for _, r := range routes {
		t.Run(r.method+" "+strings.SplitN(r.path, "?", 2)[0], func(t *testing.T) {
			bad := r.badPath
			body, badBody := r.body, r.badBody
			expect(t, e.do(t, r.method, bad, "", badBody, ""), http.StatusUnauthorized, wantUnauthorized)
			expect(t, e.do(t, r.method, bad, "nokeys", badBody, ""), http.StatusForbidden, wantForbidden)
			if got := e.do(t, r.method, r.path, "dispatcher", body, "").Code; got != r.ok {
				t.Errorf("dispatcher got %d, want %d", got, r.ok)
			}
			// the `reports` key opens every read, `safety` opens the patch only through its own key
			if r.method == http.MethodGet {
				if got := e.do(t, r.method, r.path, "safety", body, "").Code; got != r.ok {
					t.Errorf("a role with the reports key got %d, want %d", got, r.ok)
				}
			}
		})
	}
	// a single key opens its own routes only
	if got := e.get(t, "/api/fuel?"+dayQuery, "onlyfuel").Code; got != http.StatusOK {
		t.Errorf("fuel key on /api/fuel: %d", got)
	}
	expect(t, e.get(t, "/api/production?"+dayQuery, "onlyfuel"), http.StatusForbidden, wantForbidden)
	expect(t, e.get(t, "/api/safety?"+dayQuery, "onlyfuel"), http.StatusForbidden, wantForbidden)
}

// `unit` is required and checked before the period (unitCyclesController): a missing unit is received null, a bare
// parse without a path; a wrong unit has the custom text (Indonesian only).
func TestCyclesRequiresUnit(t *testing.T) {
	e := newHTTP(t)
	cases := []struct{ path, lang, want string }{
		{"/api/production/cycles", "", `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan string, diterima null."}}`},
		{"/api/production/cycles?unit=", "", `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Kode unit tidak valid."}}`},
		{"/api/production/cycles?unit=dt-101", "", `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Kode unit tidak valid."}}`},
		// the unit is checked first, then the period
		{"/api/production/cycles?unit=dt-101&period=bogus", "", `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Kode unit tidak valid."}}`},
		{"/api/production/cycles", "en", `{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Invalid input: expected string, received undefined."}}`},
		// old bug: tr() at schema build time, so English shows zod's own pattern text (parity reports-cycles-bad-unit-en)
		{"/api/production/cycles?unit=dt-101", "en", `{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Invalid string: must match pattern /^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/."}}`},
		{"/api/production/cycles?unit=DT-101&period=bogus", "", `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (period): Pilihan tidak valid: diharapkan salah satu dari \"shift\"|\"today\"|\"7d\"|\"30d\"|\"mtd\"|\"custom\"."}}`},
	}
	for _, c := range cases {
		expect(t, e.do(t, http.MethodGet, c.path, "dispatcher", "", c.lang), http.StatusBadRequest, c.want)
	}
	expect(t, e.get(t, "/api/production/cycles?unit=DT-101&"+dayQuery, "dispatcher"), http.StatusOK, `{"data":[]}`)
	expect(t, e.get(t, "/api/production/cycles?unit=ADT%20108&"+dayQuery, "dispatcher"), http.StatusOK, `{"data":[]}`)
}

// The unit of the fuel route is the path id, a bare regex parse with zod's own text, and it is checked before the period.
func TestFuelHourlyChecksID(t *testing.T) {
	e := newHTTP(t)
	pattern := `/^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/`
	expect(t, e.get(t, "/api/fuel/units/dt-101/hourly?period=bogus", "dispatcher"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola `+pattern+`."}}`)
	expect(t, e.get(t, "/api/fuel/units/ADT%20108/hourly?"+dayQuery, "dispatcher"), http.StatusOK, `{"data":[]}`)
}

func TestFuelHourlyRows(t *testing.T) {
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	e.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l, engine_s, idle_fuel_l) VALUES
	  ('DT-101', $1, 60, 3600, 5), ('DT-101', $2, 10, 0, 0), ('DT-102', $1, 99, 3600, 0)`, ds.Start, ds.Start.Add(time.Hour))
	want := `{"data":[{"hour":"2020-03-01T22:00:00.000Z","usedL":60,"rateLph":60,"idleFuelL":5},{"hour":"2020-03-01T23:00:00.000Z","usedL":10,"rateLph":null,"idleFuelL":0}]}`
	expect(t, e.get(t, "/api/fuel/units/DT-101/hourly?"+dayQuery, "dispatcher"), http.StatusOK, want)
}

// The whole production object for a small day, in the key order of the old object (SELECT columns, then the keys the
// service adds): TestProductionShape.
func TestProductionShape(t *testing.T) {
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	ins := `INSERT INTO cycle (unit_id, operator_id, fleet_id, loader_unit_id, load_geofence_id, material_code, shift_date, shift_code, load_end_at,
	    dump_end_at, queue_load_s, load_s, haul_s, dump_s, return_s, total_s, payload, status, suspect_reason)
	  VALUES ($1, 'OPR-1001', 'F1', 'EX-01', 'GF-LZ-01', 'OB', $2::date, 'DS', $3, $3, 60, 120, 300, 40, 200, 720, $4, $5, $6)`
	e.exec(t, ins, "DT-101", testDay, at(10), 100, "valid", nil)
	e.exec(t, ins, "DT-101", testDay, at(70), 50, "valid", nil)
	e.exec(t, ins, "DT-102", testDay, at(20), 5, "suspect", "payload_rendah")
	e.stateLog(t, "DT-101", "operating", "", ds.Start, ds.Start.Add(2*time.Hour))
	e.stateLog(t, "EX-01", "operating", "", ds.Start, ds.Start.Add(4*time.Hour))
	e.exec(t, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES ($1::date, 'DS', 'OB', 12500)`, testDay)

	rec := e.get(t, "/api/production?"+dayQuery, "dispatcher")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"units":    `[{"unitId":"DT-101","operatorName":"Agus","fleetId":"F1","frontName":"GF-LZ-01","materialCode":"OB","ritase":2,"volume":150,"avgPayload":75,"avgCycleS":720,"avgQueueS":60,"workH":2,"ritPerHour":1}]`,
		"fleets":   `[{"fleetId":"F1","fleetName":"Fleet 1","materialCode":"OB","ritase":2,"volume":150,"queueLoadS":60,"loadS":120,"haulS":300,"queueDumpS":0,"dumpS":40,"returnS":200,"totalS":720,"queueHours":0.03333333333333333}]`,
		"daily":    `[{"day":"2020-03-02","materialCode":"OB","volume":150,"ritase":2,"target":12500,"materialName":"Overburden"}]`,
		"fronts":   `[{"frontId":"GF-LZ-01","frontName":"GF-LZ-01","volume":150,"materialCode":"OB","ritase":2}]`,
		"suspects": `[{"id":3,"unitId":"DT-102","dumpEndAt":"2020-03-01T22:20:00.000Z","suspectReason":"payload_rendah","fleetId":"F1","payload":5}]`,
	}
	for k, w := range want {
		if g := string(got.Data[k]); g != w {
			t.Errorf("%s\n got %s\nwant %s", k, g, w)
		}
	}
	if !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), `{"data":{"period":{"label":`) {
		t.Errorf("period is not the first key: %.80s", rec.Body)
	}
	if len(got.Data) != 6 {
		t.Errorf("data has %d keys, want 6 (period, units, fleets, daily, fronts, suspects)", len(got.Data))
	}
	// the cycles route lists the same cycles, suspect ones included, newest first
	cyc := e.get(t, "/api/production/cycles?unit=DT-102&"+dayQuery, "dispatcher")
	wantCyc := `{"data":[{"id":3,"dumpEndAt":"2020-03-01T22:20:00.000Z","fleetId":"F1","frontName":"GF-LZ-01","payload":5,"payloadSource":"nominal","queueLoadS":60,"loadS":120,"haulS":300,"dumpS":40,"returnS":200,"totalS":720,"status":"suspect","suspectReason":"payload_rendah","source":"geofence"}]}`
	expect(t, cyc, http.StatusOK, wantCyc)
}

func TestSafetyShape(t *testing.T) {
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	e.exec(t, `INSERT INTO unit_state_log (unit_id, status, operator_id, started_at, ended_at, shift_date, shift_code)
	  VALUES ('DT-101', 'operating', 'OPR-1001', $1, $2, $3::date, 'DS')`, ds.Start, ds.Start.Add(10*time.Hour), testDay)
	e.exec(t, `INSERT INTO overspeed_event (unit_id, operator_id, started_at, duration_s, max_speed_kmh, speed_limit_kmh, severity, location_label, geom, status)
	  VALUES ('DT-101', 'OPR-1001', $1, 12, 33.3, 30, 'minor', 'HR-01 KM 2,4', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326), 'new'),
	         ('DT-101', 'OPR-1001', $2, NULL, 35, 30, 'minor', NULL, ST_SetSRID(ST_MakePoint(116.86, -0.63), 4326), 'new')`,
		ds.Start.Add(time.Hour), ds.Start.Add(2*time.Hour))
	e.exec(t, `INSERT INTO alert (type, severity, unit_id, title, created_at, payload) VALUES
	  ('geofence_violation', 'warning', 'DT-101', 'Masuk zona terlarang', $1, '{}'),
	  ('fatigue', 'critical', 'DT-101', 'Kelelahan', $1, '{"operatorId":"OPR-1001"}')`, ds.Start.Add(30*time.Minute))
	// alert.type has a check that may not list fatigue: the old query reads it anyway
	rec := e.get(t, "/api/safety?"+dayQuery, "dispatcher")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"events": `[{"id":2,"unitId":"DT-101","operatorId":"OPR-1001","operatorName":"Agus","startedAt":"2020-03-02T00:00:00.000Z","durationS":null,"maxSpeedKmh":35,"speedLimitKmh":30,"severity":"minor","locationLabel":null,"lon":116.86,"lat":-0.63,"status":"new","notes":null,"handledBy":null},` +
			`{"id":1,"unitId":"DT-101","operatorId":"OPR-1001","operatorName":"Agus","startedAt":"2020-03-01T23:00:00.000Z","durationS":12,"maxSpeedKmh":33.3,"speedLimitKmh":30,"severity":"minor","locationLabel":"HR-01 KM 2,4","lon":116.85,"lat":-0.62,"status":"new","notes":null,"handledBy":null}]`,
		// 10 work hours, 2 minor events (3 points each): score 100 - 6 * 100 / 10 = 40 (inside 0..100, not the clamp); 2 * 100 / 10 = 20 events per 100 h
		"operators": `[{"operatorId":"OPR-1001","name":"Agus","crew":"A","minor":2,"major":0,"critical":0,"workH":10,"score":40,"per100h":20}]`,
		"counts":    `{"minor":2,"major":0,"critical":0}`,
	}
	for k, w := range want {
		if g := string(got.Data[k]); g != w {
			t.Errorf("%s\n got %s\nwant %s", k, g, w)
		}
	}
	if g := string(got.Data["violations"]); !strings.Contains(g, `"title":"Masuk zona terlarang"`) || !strings.HasPrefix(g, `[{"id":1,"unitId":"DT-101","title"`) {
		t.Errorf("violations %s", g)
	}
	if g := string(got.Data["fatigue"]); !strings.Contains(g, `"operatorName":"Agus","severity":"critical"`) {
		t.Errorf("fatigue %s", g)
	}
}

func TestBreakdownStatsShape(t *testing.T) {
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	h := func(n int) time.Time { return ds.Start.Add(time.Duration(n) * time.Hour) }
	e.exec(t, `INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin')`)
	e.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, acknowledged_at, resolved_at)
	  VALUES ('DT-101', 'B01', 'tablet', 'resolved', $1, $2, $3)`, h(2), h(2).Add(10*time.Minute), h(4))
	e.stateLog(t, "DT-101", "operating", "", h(0), h(2))
	e.stateLog(t, "DT-101", "breakdown", "", h(2), h(3))
	want := `{"data":{"period":{"label":"`
	rec := e.get(t, "/api/breakdowns/stats?"+dayQuery, "dispatcher")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), want) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var got struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for k, w := range map[string]string{
		"categories": `[{"code":"B01","name":"Mesin","count":1,"hours":2}]`,
		"summary":    `{"count":1,"mttrMin":120,"responseMin":10}`,
		"mtbfH":      `2`,
		"perUnit":    `[{"unitId":"DT-101","cls":"dump_truck","pa":0.6666666666666666,"ma":0.6666666666666666,"breakdownH":1}]`,
	} {
		if g := string(got.Data[k]); g != w {
			t.Errorf("%s\n got %s\nwant %s", k, g, w)
		}
	}
}

// breakdownStatsController with fromAt/toAt: a free range cut to the site clock, the period keys ignored, the atRange
// checks in zod order.
func TestBreakdownStatsAtRange(t *testing.T) {
	e := newHTTP(t)
	if err := e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", "2026-11-05T06:00:00.000Z").Err(); err != nil {
		t.Fatal(err)
	}
	period := func(path string) string {
		t.Helper()
		rec := e.get(t, path, "dispatcher")
		var got struct {
			Data struct {
				Period json.RawMessage `json:"period"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return string(got.Data.Period)
	}
	const base = "/api/breakdowns/stats?"
	for q, want := range map[string]string{
		"fromAt=2026-11-05T00:00:00Z&toAt=2026-11-05T10:00:00%2B08:00&period=bogus": `{"label":"5 Nov 2026 08.00 sampai 5 Nov 2026 10.00","from":"2026-11-05T00:00:00.000Z","to":"2026-11-05T02:00:00.000Z","preset":"custom"}`,
		// the end is cut to now
		"fromAt=2026-11-05T00:00:00.1239Z&toAt=2026-11-06T00:00:00Z": `{"label":"5 Nov 2026 08.00 sampai 5 Nov 2026 14.00","from":"2026-11-05T00:00:00.123Z","to":"2026-11-05T06:00:00.000Z","preset":"custom"}`,
		// a range after now: to never before from, the label keeps the cut end
		"fromAt=2026-11-05T08:00:00Z&toAt=2026-11-05T09:00:00Z": `{"label":"5 Nov 2026 16.00 sampai 5 Nov 2026 14.00","from":"2026-11-05T08:00:00.000Z","to":"2026-11-05T08:00:00.000Z","preset":"custom"}`,
	} {
		if got := period(base + q); got != want {
			t.Errorf("%s\n got %s\nwant %s", q, got, want)
		}
	}
	bad := func(where, text string) string {
		return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + where + `: ` + text + `."}}`
	}
	const iso, rng = "tanggal dan waktu format ISO tidak valid", "Jam akhir harus sesudah jam awal, maksimal 92 hari"
	for q, want := range map[string]string{
		"fromAt=":                                               bad(" (fromAt)", iso),
		"fromAt=2026-11-05T00:00:00":                            bad(" (fromAt)", iso),
		"fromAt=2026-11-05T00:00:00Z":                           bad(" (toAt)", "Input tidak valid: diharapkan string, diterima null"),
		"fromAt=2026-11-05T00:00:00Z&toAt=besok":                bad(" (toAt)", iso),
		"fromAt=2026-11-05T00:00:00Z&toAt=2026-11-05T00:00:00Z": bad("", rng),
		"fromAt=2026-11-05T00:00:00Z&toAt=2027-02-05T00:00:01Z": bad("", rng),
	} {
		expect(t, e.get(t, base+q, "dispatcher"), http.StatusBadRequest, want)
	}
	// 92 days exactly is allowed
	if rec := e.get(t, base+"fromAt=2026-11-05T00:00:00Z&toAt=2027-02-05T00:00:00Z", "dispatcher"); rec.Code != http.StatusOK {
		t.Errorf("92 days: %d %s", rec.Code, rec.Body)
	}
	expect(t, e.do(t, http.MethodGet, base+"fromAt=2026-11-05T00:00:00Z&toAt=2026-11-04T00:00:00Z", "dispatcher", "", "en"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"The submitted data is not valid: End time must be after start time, at most 92 days."}}`)
}

// An empty database: every list is [] and every ratio null, never a null list (the old code had no nil lists).
func TestEmptyReports(t *testing.T) {
	e := newHTTP(t)
	for path, want := range map[string]string{
		"/api/production":       `"units":[],"fleets":[],"daily":[],"fronts":[],"suspects":[]}`,
		"/api/fuel":             `"units":[],"fleets":[],"refuels":[]}`,
		"/api/safety":           `"events":[],"operators":[],"violations":[],"fatigue":[],"counts":{"minor":0,"major":0,"critical":0}}`,
		"/api/breakdowns/stats": `"categories":[],"summary":{"count":0,"mttrMin":null,"responseMin":null},"mtbfH":null,"perUnit":[]}`,
	} {
		rec := e.get(t, path+"?"+dayQuery, "dispatcher")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s\nwant it to contain %s", path, rec.Code, rec.Body, want)
		}
	}
	o, err := e.svc.Overview(e.ctx, e.periodOf(t, testDay))
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"production":[]`, `"stripRatio":null`, `"fuelRatio":{}`, `"timeByClass":[]`, `"hourly":[]`, `"unitModels":[]`, `"fuel":{"totalL":0,"units":[]}`, `"PA":null`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("overview lacks %s: %s", want, b)
		}
	}
	fh, err := e.svc.FleetHourlyReport(e.ctx, e.periodOf(t, testDay))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = jsjson.Marshal(fh)
	if !strings.Contains(string(b), `"slotLabels":`) {
		t.Errorf("fleet report %s", b)
	}
}

// PATCH /api/safety/overspeed/{id}: the event, its alert and the activity row are saved together, the UI hears
// alert_updated after the commit, acknowledged leaves the alert open (TestOverspeedPatch).
func TestOverspeedPatch(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	for i := 1; i <= 4; i++ {
		e.exec(t, `INSERT INTO overspeed_event (unit_id, operator_id, started_at, max_speed_kmh, speed_limit_kmh, severity, geom, status)
		  VALUES ('DT-101', 'OPR-1001', $1, 60, 30, 'critical', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326), 'new')`, ds.Start.Add(time.Duration(i)*time.Minute))
		e.exec(t, `INSERT INTO alert (type, severity, unit_id, ref_table, ref_id, title, created_at) VALUES ('overspeed', 'warning', 'DT-101', 'overspeed_event', $1, 'Overspeed', $2)`,
			i, ds.Start)
	}
	type event struct{ status, notes, handledBy string }
	readEvent := func(id int) event {
		var ev event
		var notes, by *string
		if err := e.pool.QueryRow(t.Context(), `SELECT status, notes, handled_by FROM overspeed_event WHERE id = $1`, id).Scan(&ev.status, &notes, &by); err != nil {
			t.Fatal(err)
		}
		if notes != nil {
			ev.notes = *notes
		}
		if by != nil {
			ev.handledBy = *by
		}
		return ev
	}
	alertOf := func(id int) (status string, by *string, activity []string) {
		if err := e.pool.QueryRow(t.Context(), `SELECT status, resolved_by FROM alert WHERE ref_table = 'overspeed_event' AND ref_id = $1`, id).Scan(&status, &by); err != nil {
			t.Fatal(err)
		}
		rows, err := e.pool.Query(t.Context(), `SELECT actor || '/' || action || '/' || coalesce(note, '<null>') FROM alert_activity ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			activity = append(activity, s)
		}
		return status, by, activity
	}
	patch := func(path, body string) *httptest.ResponseRecorder {
		return e.do(t, http.MethodPatch, path, "safety", body, "")
	}

	// coached without a note: the alert is resolved with the note "Sudah dibina", the event keeps its own notes (null)
	e.rec.Reset()
	expect(t, patch("/api/safety/overspeed/1", `{"status":"coached"}`), http.StatusOK, `{"data":{"id":1,"status":"coached"}}`)
	if ev := readEvent(1); ev != (event{status: "coached", handledBy: "safety"}) {
		t.Errorf("event 1 = %+v", ev)
	}
	st, by, act := alertOf(1)
	if st != "resolved" || by == nil || *by != "safety" || len(act) != 1 || act[0] != "safety/resolved/Sudah dibina" {
		t.Errorf("alert 1 = %s %v %v", st, by, act)
	}
	if lines := e.rec.Lines(); len(lines) != 1 || lines[0] != `PUBLISH ui:events {"type":"alert_updated","data":{"id":1,"status":"resolved"}}` {
		t.Errorf("published %v", lines)
	}

	// acknowledged: the event is marked and its note saved, the alert stays open and nothing is published
	e.rec.Reset()
	expect(t, patch("/api/safety/overspeed/2", `{"status":"acknowledged","notes":"  dicek  "}`), http.StatusOK, `{"data":{"id":2,"status":"acknowledged"}}`)
	if ev := readEvent(2); ev != (event{status: "acknowledged", notes: "dicek", handledBy: "safety"}) {
		t.Errorf("event 2 = %+v", ev)
	}
	if st, _, _ := alertOf(2); st != "open" {
		t.Errorf("alert 2 = %s, want open", st)
	}
	if lines := e.rec.Lines(); len(lines) != 0 {
		t.Errorf("published %v", lines)
	}

	// closed with a note: the note goes to the event and to the activity row
	expect(t, patch("/api/safety/overspeed/3", `{"status":"closed","notes":"selesai"}`), http.StatusOK, `{"data":{"id":3,"status":"closed"}}`)
	if _, _, act := alertOf(3); !strings.HasSuffix(strings.Join(act, ","), "safety/resolved/selesai") {
		t.Errorf("activity %v", act)
	}

	// a note of spaces only: trimmed to '' (not null), saved as '' on the event and used as the alert note (old `??` keeps '')
	expect(t, patch("/api/safety/overspeed/4", `{"status":"closed","notes":"   "}`), http.StatusOK, `{"data":{"id":4,"status":"closed"}}`)
	var notesNull bool
	if err := e.pool.QueryRow(t.Context(), `SELECT notes IS NULL FROM overspeed_event WHERE id = 4`).Scan(&notesNull); err != nil || notesNull {
		t.Errorf("event 4 notes null = %v (err %v), want the empty string", notesNull, err)
	}
	if _, _, act := alertOf(4); !strings.HasSuffix(strings.Join(act, ","), "safety/resolved/") {
		t.Errorf("activity %v, want a last note of ''", act)
	}

	// an event that does not exist: 404 with the old text, nothing written
	expect(t, patch("/api/safety/overspeed/99", `{"status":"closed"}`), http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Kejadian overspeed tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)

	// a second resolve changes the event again but finds no open alert: no publish
	e.rec.Reset()
	expect(t, patch("/api/safety/overspeed/1", `{"status":"closed"}`), http.StatusOK, `{"data":{"id":1,"status":"closed"}}`)
	if lines := e.rec.Lines(); len(lines) != 0 {
		t.Errorf("published %v for an alert that was already resolved", lines)
	}
}

// issue #44: when the activity row cannot be saved, the event and the alert are not changed either.
func TestOverspeedPatchIsAtomic(t *testing.T) {
	e := newHTTP(t)
	ds := e.dsInfo(t, testDay)
	e.exec(t, `INSERT INTO overspeed_event (unit_id, started_at, max_speed_kmh, speed_limit_kmh, severity, geom) VALUES
	  ('DT-101', $1, 60, 30, 'critical', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326))`, ds.Start)
	e.exec(t, `INSERT INTO alert (type, severity, ref_table, ref_id, title) VALUES ('overspeed', 'warning', 'overspeed_event', 1, 'Overspeed')`)
	e.exec(t, `CREATE FUNCTION fail_activity() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no activity'; END $$`)
	e.exec(t, `CREATE TRIGGER fail_activity BEFORE INSERT ON alert_activity FOR EACH ROW EXECUTE FUNCTION fail_activity()`)

	rec := e.do(t, http.MethodPatch, "/api/safety/overspeed/1", "safety", `{"status":"closed"}`, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var evStatus, alStatus string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM overspeed_event WHERE id = 1`).Scan(&evStatus); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM alert WHERE ref_id = 1`).Scan(&alStatus); err != nil {
		t.Fatal(err)
	}
	if evStatus != "new" || alStatus != "open" {
		t.Errorf("event %s alert %s, want both unchanged (new, open)", evStatus, alStatus)
	}
}

// The path id and the body are zod-checked in the old order of messages: id first (a bare parse), then the status enum and
// the length of the trimmed note.
func TestOverspeedPatchInputs(t *testing.T) {
	e := newHTTP(t)
	long := strings.Repeat("a", 501)
	cases := []struct{ path, body, want string }{
		// a bad id wins over a bad status, a missing status and a long note: the id is checked first
		{"/api/safety/overspeed/abc", `{"status":"done"}`, "Data yang dikirim tidak valid: Input tidak valid: diharapkan number, diterima NaN."},
		{"/api/safety/overspeed/0", `{}`, "Data yang dikirim tidak valid: Terlalu kecil: diharapkan number menjadi >0."},
		{"/api/safety/overspeed/abc", `{"status":"closed","notes":"` + long + `"}`, "Data yang dikirim tidak valid: Input tidak valid: diharapkan number, diterima NaN."},
		{"/api/safety/overspeed/abc", `{"status":"closed"}`, "Data yang dikirim tidak valid: Input tidak valid: diharapkan number, diterima NaN."},
		{"/api/safety/overspeed/0", `{"status":"closed"}`, "Data yang dikirim tidak valid: Terlalu kecil: diharapkan number menjadi >0."},
		{"/api/safety/overspeed/1.5", `{"status":"closed"}`, "Data yang dikirim tidak valid: Input tidak valid: diharapkan int, diterima number."},
		{"/api/safety/overspeed/1", `{}`, `Data yang dikirim tidak valid (status): Pilihan tidak valid: diharapkan salah satu dari \"acknowledged\"|\"coached\"|\"closed\".`},
		{"/api/safety/overspeed/1", `{"status":"done"}`, `Data yang dikirim tidak valid (status): Pilihan tidak valid: diharapkan salah satu dari \"acknowledged\"|\"coached\"|\"closed\".`},
		{"/api/safety/overspeed/1", `{"status":"closed","notes":"` + long + `"}`, "Data yang dikirim tidak valid (notes): Terlalu besar: diharapkan string memiliki <=500 karakter."},
	}
	for _, c := range cases {
		rec := e.do(t, http.MethodPatch, c.path, "safety", c.body, "")
		want := `{"error":{"code":"VALIDATION","message":"` + c.want + `"}}`
		if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != want {
			t.Errorf("%s %.40s\n got %d %s\nwant 400 %s", c.path, c.body, rec.Code, rec.Body, want)
		}
	}
	// a body that is not JSON is the BAD_REQUEST of parseJson
	rec := e.do(t, http.MethodPatch, "/api/safety/overspeed/1", "safety", `{nope`, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"BAD_REQUEST"`) {
		t.Errorf("bad JSON: %d %s", rec.Code, rec.Body)
	}
}

// Every response type encodes like JS: no float64, no time.Time and no map.
func TestResponseTypesEncodeLikeJS(t *testing.T) {
	for _, v := range []any{
		ProductionOutput{},
		UnitCyclesOutput{},
		FuelOutput{},
		FuelHourlyOutput{},
		SafetyOutput{},
		BreakdownStatsOutput{},
		OverspeedPatchOutput{},
		OverviewDTO{},
		FleetHourlyDTO{},
		alertUpdatedData{},
	} {
		jsjson.CheckType(t, reflect.TypeOf(v))
	}
}
