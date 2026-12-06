package settings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

// simNow is Monday 2 March 2020 10:00 WITA: the day shift of shift date 2020-03-02 is running (far from any seed data).
const simNow = "2020-03-02T02:00:00.000Z"

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

// env is the api of the settings routes on a migrated database: three users (admin may open Pengaturan, dispatcher
// may not), the materials OB, COAL and KAPUR (KAPUR is not in site.json) and the simulator clock at simNow.
type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	rec  *redisrec.Recorder
	svc  *Service
	h    http.Handler
	tok  map[string]string
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", strings.Join(strings.Fields(q), " "), err)
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	exec(t, pool, `INSERT INTO app_user (id, full_name, role, password_hash, is_active) VALUES
	  ('admin', 'Andi', 'admin', 'x', true), ('dispatcher', 'Rizky', 'dispatcher', 'x', true), ('developer', 'Dev', 'developer', 'x', true)`)
	exec(t, pool, `INSERT INTO material (code, name, unit, kind, sort, color) VALUES
	  ('OB', 'Overburden', 'BCM', 'waste', 1, 'chart-1'), ('COAL', 'Batubara', 'TON', 'product', 2, 'chart-2'),
	  ('KAPUR', 'Kapur', 'TON', 'product', 3, 'chart-3')`)
	rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simNow)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), realtime.KeySimClock) })
	rec := redisrec.Attach(rdb)

	provider := sitestate.NewProvider(pool, rdb)
	svc := NewService(pool, rdb, provider)
	store := auth.NewStore(pool, rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(provider))
	RegisterRoutes(api, NewHandler(svc), auth.RequireAccess(store, access.KeySettings))
	e := &env{pool: pool, rdb: rdb, rec: rec, svc: svc, h: httpx.Wrap(mux), tok: map[string]string{}}
	for _, u := range []string{"admin", "dispatcher", "developer"} {
		tok, err := store.IssueControl(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[u] = tok
	}
	return e
}

// do sends one request as user ("" = no session); lang "en" sets the fms_lang cookie.
func (e *env) do(t *testing.T, method, user, body, lang string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/settings", strings.NewReader(body))
	var cookies []string
	if user != "" {
		cookies = append(cookies, auth.CookieControl+"="+e.tok[user])
	}
	if lang != "" {
		cookies = append(cookies, "fms_lang="+lang)
	}
	if len(cookies) > 0 {
		req.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *env) put(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPut, "admin", body, "")
}

func wantBody(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != want {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, want)
	}
}

func queryString(t *testing.T, pool *pgxpool.Pool, q string, args ...any) string {
	t.Helper()
	var s string
	if err := pool.QueryRow(t.Context(), q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

// requireAccess('settings') runs before the body is read: no session is 401, a role without the key is 403, also with a
// body that is not JSON (TestAccessSettings of the task).
func TestAccessSettings(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		wantBody(t, e.do(t, m, "", `{`, ""), http.StatusUnauthorized, wantUnauthorized)
		wantBody(t, e.do(t, m, "dispatcher", `{`, ""), http.StatusForbidden, wantForbidden)
	}
	wantBody(t, e.do(t, http.MethodPut, "admin", `{`, ""), http.StatusBadRequest,
		`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
	if rec := e.do(t, http.MethodGet, "admin", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(t, http.MethodGet, "developer", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("developer: %d %s", rec.Code, rec.Body)
	}
}

const rulesDefaults = `{"overspeed":{"tolerance_kmh":3,"min_duration_s":5},"idle":{"min_minutes":5},` +
	`"fuel":{"standard_deviation_pct":15,"refuel_reconciliation_pct":5},"offline":{"timeout_s":60}}`

// Nothing saved: the defaults are site.json (bka) with a target of 0 for the material site.json does not know, nothing
// is overridden and there is no last update ("get: semua material punya target default").
func TestGetDefaults(t *testing.T) {
	e := newEnv(t)
	vals := `{"rules":` + rulesDefaults + `,"targets":{"OB":12500,"COAL":2000,"KAPUR":0},"timezone":"Asia/Makassar"}`
	wantBody(t, e.do(t, http.MethodGet, "admin", "", ""), http.StatusOK,
		`{"data":{"defaults":`+vals+`,"effective":`+vals+`,"overrides":{"rules":{},"targets":{},"display":{}},"updatedAt":null,"updatedBy":null}}`)
}

// Every message below was made by the old schema itself: zod 4.6.7 of the old repo, saveSettingsSchema parsed and the first
// issue shown like zodMessage and toErrorResponse (A:server/http.ts), in both languages.
func TestSaveValidation(t *testing.T) {
	e := newEnv(t)
	const pre = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid`
	const preEN = `{"error":{"code":"VALIDATION","message":"The submitted data is not valid`
	for _, c := range []struct{ name, body, id, en string }{
		{"rules missing", `{"targets":{}}`, ` (rules): Input tidak valid: diharapkan object, diterima undefined.`, ` (rules): Invalid input: expected object, received undefined.`},
		{"targets missing", `{"rules":{}}`, ` (targets): Input tidak valid: diharapkan record, diterima undefined.`, ` (targets): Invalid input: expected record, received undefined.`},
		{"tolerance negative", `{"rules":{"overspeed":{"tolerance_kmh":-1}},"targets":{}}`, ` (rules.overspeed.tolerance_kmh): Terlalu kecil: diharapkan number menjadi >=0.`, ` (rules.overspeed.tolerance_kmh): Too small: expected number to be >=0.`},
		{"tolerance too big", `{"rules":{"overspeed":{"tolerance_kmh":16}},"targets":{}}`, ` (rules.overspeed.tolerance_kmh): Terlalu besar: diharapkan number menjadi <=15.`, ` (rules.overspeed.tolerance_kmh): Too big: expected number to be <=15.`},
		{"tolerance fraction", `{"rules":{"overspeed":{"tolerance_kmh":3.5}},"targets":{}}`, ` (rules.overspeed.tolerance_kmh): Input tidak valid: diharapkan int, diterima number.`, ` (rules.overspeed.tolerance_kmh): Invalid input: expected int, received undefined.`},
		{"tolerance string", `{"rules":{"overspeed":{"tolerance_kmh":"3"}},"targets":{}}`, ` (rules.overspeed.tolerance_kmh): Input tidak valid: diharapkan number, diterima string.`, ` (rules.overspeed.tolerance_kmh): Invalid input: expected number, received undefined.`},
		{"idle zero", `{"rules":{"idle":{"min_minutes":0}},"targets":{}}`, ` (rules.idle.min_minutes): Terlalu kecil: diharapkan number menjadi >=1.`, ` (rules.idle.min_minutes): Too small: expected number to be >=1.`},
		{"fuel too small", `{"rules":{"fuel":{"standard_deviation_pct":0.5}},"targets":{}}`, ` (rules.fuel.standard_deviation_pct): Terlalu kecil: diharapkan number menjadi >=1.`, ` (rules.fuel.standard_deviation_pct): Too small: expected number to be >=1.`},
		{"offline low", `{"rules":{"offline":{"timeout_s":14}},"targets":{}}`, ` (rules.offline.timeout_s): Terlalu kecil: diharapkan number menjadi >=15.`, ` (rules.offline.timeout_s): Too small: expected number to be >=15.`},
		{"offline too big", `{"rules":{"offline":{"timeout_s":601}},"targets":{}}`, ` (rules.offline.timeout_s): Terlalu besar: diharapkan number menjadi <=600.`, ` (rules.offline.timeout_s): Too big: expected number to be <=600.`},
		{"rules array", `{"rules":[],"targets":{}}`, ` (rules): Input tidak valid: diharapkan object, diterima array.`, ` (rules): Invalid input: expected object, received undefined.`},
		{"targets bad key", `{"rules":{},"targets":{"ob":5}}`, ` (targets.ob): Kunci tidak valid di record.`, ` (targets.ob): Invalid key in record.`},
		{"targets negative", `{"rules":{},"targets":{"OB":-1}}`, ` (targets.OB): Terlalu kecil: diharapkan number menjadi >=0.`, ` (targets.OB): Too small: expected number to be >=0.`},
		{"targets too big", `{"rules":{},"targets":{"OB":1000001}}`, ` (targets.OB): Terlalu besar: diharapkan number menjadi <=1000000.`, ` (targets.OB): Too big: expected number to be <=1000000.`},
		{"targets string", `{"rules":{},"targets":{"OB":"x"}}`, ` (targets.OB): Input tidak valid: diharapkan number, diterima string.`, ` (targets.OB): Invalid input: expected number, received undefined.`},
		{"targets array", `{"rules":{},"targets":[]}`, ` (targets): Input tidak valid: diharapkan record, diterima array.`, ` (targets): Invalid input: expected record, received undefined.`},
		{"display bad zone", `{"rules":{},"targets":{},"display":{"timezone":"Asia/Tokyo"}}`, ` (display.timezone): Pilihan tidak valid: diharapkan salah satu dari "Asia/Jakarta"|"Asia/Makassar"|"Asia/Jayapura".`, ` (display.timezone): Invalid option: expected one of "Asia/Jakarta"|"Asia/Makassar"|"Asia/Jayapura".`},
		{"display zone number", `{"rules":{},"targets":{},"display":{"timezone":5}}`, ` (display.timezone): Pilihan tidak valid: diharapkan salah satu dari "Asia/Jakarta"|"Asia/Makassar"|"Asia/Jayapura".`, ` (display.timezone): Invalid option: expected one of "Asia/Jakarta"|"Asia/Makassar"|"Asia/Jayapura".`},
		{"body array", `[]`, `: Input tidak valid: diharapkan object, diterima array.`, `: Invalid input: expected object, received undefined.`},
		{"body string", `"x"`, `: Input tidak valid: diharapkan object, diterima string.`, `: Invalid input: expected object, received undefined.`},
	} {
		t.Run(c.name, func(t *testing.T) {
			quote := func(s string) string { return strings.ReplaceAll(s, `"`, `\"`) } // inside a JSON string
			wantBody(t, e.do(t, http.MethodPut, "admin", c.body, ""), http.StatusBadRequest, pre+quote(c.id)+`"}}`)
			wantBody(t, e.do(t, http.MethodPut, "admin", c.body, "en"), http.StatusBadRequest, preEN+quote(c.en)+`"}}`)
		})
	}
	// a whole-number check passes 3.0 (JS has no int and float) and a fraction passes where it is allowed
	if rec := e.put(t, `{"rules":{"overspeed":{"tolerance_kmh":4.0},"fuel":{"standard_deviation_pct":20.5}},"targets":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("valid body: %d %s", rec.Code, rec.Body)
	}
	if n := queryString(t, e.pool, `SELECT count(*)::text FROM audit_log`); n != "1" {
		t.Errorf("a refused body wrote %s audit rows beyond the one valid save", n)
	}
}

// "save: kode material tidak dikenal ditolak 400"; the first unknown one in body order is named.
func TestSaveUnknownMaterial(t *testing.T) {
	e := newEnv(t)
	wantBody(t, e.put(t, `{"rules":{},"targets":{"OB":1,"GONE":10,"NOPE":5}}`), http.StatusBadRequest,
		`{"error":{"code":"MATERIAL_UNKNOWN","message":"Material GONE tidak ada. Muat ulang halaman Pengaturan lalu coba lagi."}}`)
	if n := queryString(t, e.pool, `SELECT count(*)::text FROM site_setting`); n != "0" {
		t.Errorf("a refused save stored %s settings", n)
	}
}

func kapurTargets(t *testing.T, e *env) string {
	t.Helper()
	return queryString(t, e.pool, `SELECT coalesce(string_agg(target::text, ','), '') FROM shift_target
	  WHERE material_code = 'KAPUR' AND shift_date = '2020-03-02' AND shift_code = 'DS'`)
}

func overrideTargets(t *testing.T, e *env) string {
	t.Helper()
	rec := e.do(t, http.MethodGet, "admin", "", "")
	return queryString(t, e.pool, `SELECT $1::jsonb #>> '{data,overrides,targets}'`, rec.Body.String())
}

// "save: target material baru membuat baris shift berjalan, 0 mengosongkan override"
func TestSaveNewMaterialTarget(t *testing.T) {
	e := newEnv(t)
	if rec := e.put(t, `{"rules":{},"targets":{"KAPUR":1000}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := kapurTargets(t, e); got != "1000.0" {
		t.Errorf("KAPUR rows %q, want the running shift with 1000.0", got)
	}
	if got := overrideTargets(t, e); got != `{"KAPUR": 1000}` {
		t.Errorf("overrides.targets = %s", got)
	}
	// 0 is the default of a material site.json does not know: no override, and the row follows to 0
	if rec := e.put(t, `{"rules":{},"targets":{"KAPUR":0}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := kapurTargets(t, e); got != "0.0" {
		t.Errorf("KAPUR rows %q, want 0.0", got)
	}
	if got := overrideTargets(t, e); got != `{}` {
		t.Errorf("overrides.targets = %s, want {}", got)
	}
}

// "save: cuma ubah aturan, target sama dengan efektif, tidak membuat baris material baru": a target of 0 never makes a
// row (KAPUR), while a material with a target gets its row for the running shift (OB, COAL).
func TestSaveRulesOnlyMakesNoRows(t *testing.T) {
	e := newEnv(t)
	body := `{"rules":{"overspeed":{"tolerance_kmh":7}},"targets":{"OB":12500,"COAL":2000,"KAPUR":0}}`
	if rec := e.put(t, body); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := queryString(t, e.pool, `SELECT string_agg(material_code || ' ' || target::text, ';' ORDER BY material_code) FROM shift_target`); got != "COAL 2000.0;OB 12500.0" {
		t.Errorf("shift_target = %s, want COAL and OB only", got)
	}
	// stored: the changed rule only; targets equal to the default are dropped
	if got := queryString(t, e.pool, `SELECT string_agg(key || '=' || value::text, ';' ORDER BY key) FROM site_setting`); got != `rules={"overspeed": {"tolerance_kmh": 7}};targets={}` {
		t.Errorf("site_setting = %s", got)
	}
}

// The running shift and the later ones follow the new target, the history does not (updateTargetsFrom).
func TestSaveTargetFromRunningShift(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES
	  ('2020-03-01', 'DS', 'OB', 100), ('2020-03-01', 'NS', 'OB', 100), ('2020-03-02', 'DS', 'OB', 100),
	  ('2020-03-02', 'NS', 'OB', 100), ('2020-03-03', 'DS', 'OB', 100)`)
	if rec := e.put(t, `{"rules":{},"targets":{"OB":9000,"KAPUR":50}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := queryString(t, e.pool, `SELECT string_agg(shift_date || ' ' || shift_code || ' ' || material_code || ' ' || target::text, ';'
	  ORDER BY shift_date, shift_code, material_code) FROM shift_target`)
	// COAL stays at its default 2000 but gets the row of the running shift (a target above 0 makes a missing row)
	const want = `2020-03-01 DS OB 100.0;2020-03-01 NS OB 100.0;2020-03-02 DS COAL 2000.0;2020-03-02 DS KAPUR 50.0;` +
		`2020-03-02 DS OB 9000.0;2020-03-02 NS OB 9000.0;2020-03-03 DS OB 9000.0`
	if got != want {
		t.Errorf("shift_target:\n got  %s\n want %s", got, want)
	}
}

// A rule equal to its default is not stored, one that differs is; the audit row has what was stored (without timezone,
// the request had no display part).
func TestSaveStoresOnlyDifferences(t *testing.T) {
	e := newEnv(t)
	body := `{"rules":{"overspeed":{"tolerance_kmh":3,"min_duration_s":8},"idle":{"min_minutes":5},"fuel":{"refuel_reconciliation_pct":7.5}},"targets":{"OB":12500,"COAL":1800}}`
	rec := e.put(t, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := queryString(t, e.pool, `SELECT value::text FROM site_setting WHERE key = 'rules'`); got != `{"fuel": {"refuel_reconciliation_pct": 7.5}, "overspeed": {"min_duration_s": 8}}` {
		t.Errorf("rules = %s", got)
	}
	if got := queryString(t, e.pool, `SELECT value::text FROM site_setting WHERE key = 'targets'`); got != `{"COAL": 1800}` {
		t.Errorf("targets = %s", got)
	}
	if got := queryString(t, e.pool, `SELECT count(*)::text FROM site_setting WHERE key = 'display'`); got != "0" {
		t.Errorf("a request without display stored a display row")
	}
	if got := queryString(t, e.pool, `SELECT actor || ' ' || action || ' ' || entity || ' ' || entity_id || ' ' || data::text FROM audit_log`); got !=
		`admin settings_update site_setting site {"rules": {"fuel": {"refuel_reconciliation_pct": 7.5}, "overspeed": {"min_duration_s": 8}}, "targets": {"COAL": 1800}}` {
		t.Errorf("audit = %s", got)
	}
	// the answer is get(): defaults, what applies, what is stored, who and when
	wantRules := `{"overspeed":{"tolerance_kmh":3,"min_duration_s":8},"idle":{"min_minutes":5},` +
		`"fuel":{"standard_deviation_pct":15,"refuel_reconciliation_pct":7.5},"offline":{"timeout_s":60}}`
	for _, w := range []string{
		`"effective":{"rules":` + wantRules + `,"targets":{"OB":12500,"COAL":1800,"KAPUR":0},"timezone":"Asia/Makassar"}`,
		`"overrides":{"rules":{"overspeed":{"min_duration_s":8},"fuel":{"refuel_reconciliation_pct":7.5}},"targets":{"COAL":1800},"display":{}}`,
		`"updatedBy":"admin"`,
	} {
		if !strings.Contains(rec.Body.String(), w) {
			t.Errorf("answer lacks %s:\n%s", w, rec.Body)
		}
	}
	if !strings.Contains(rec.Body.String(), `"updatedAt":"20`) {
		t.Errorf("answer has no updatedAt: %s", rec.Body)
	}
}

// TestSaveSettingsPublishes: rules_changed on evt:ops, then site_changed rules on ui:events; site_changed timezone only
// when the display zone changed.
func TestSaveSettingsPublishes(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(func() { e.rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamOps) })
	const ops = `XADD evt:ops {"ts":"` + simNow + `","actor":"admin","type":"rules_changed"}`
	const rules = `PUBLISH ui:events {"type":"site_changed","data":{"kind":"rules"}}`
	const tz = `PUBLISH ui:events {"type":"site_changed","data":{"kind":"timezone"}}`
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"no display part", `{"rules":{},"targets":{}}`, []string{ops, rules}},
		{"zone changed", `{"rules":{},"targets":{},"display":{"timezone":"Asia/Jayapura"}}`, []string{ops, rules, tz}},
		{"same zone again", `{"rules":{},"targets":{},"display":{"timezone":"Asia/Jayapura"}}`, []string{ops, rules}},
		{"display without zone", `{"rules":{},"targets":{},"display":{}}`, []string{ops, rules}},
		{"back to the site zone", `{"rules":{},"targets":{},"display":{"timezone":"Asia/Makassar"}}`, []string{ops, rules, tz}},
	} {
		e.rec.Reset()
		if rec := e.put(t, c.body); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
		if got := e.rec.Lines(); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: redis writes\n got  %q\n want %q", c.name, got, c.want)
		}
	}
	// a refused body publishes nothing
	e.rec.Reset()
	e.put(t, `{"rules":{}}`)
	if got := e.rec.Lines(); len(got) != 0 {
		t.Errorf("refused body published %q", got)
	}
}

// The display zone: stored only when it differs from the site zone, shown in get(), and the audit row carries it.
func TestSaveDisplayZone(t *testing.T) {
	e := newEnv(t)
	rec := e.put(t, `{"rules":{},"targets":{},"display":{"timezone":"Asia/Jayapura"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"effective":{"rules":`) || !strings.Contains(rec.Body.String(), `"timezone":"Asia/Jayapura"},"overrides"`) ||
		!strings.Contains(rec.Body.String(), `"display":{"timezone":"Asia/Jayapura"}`) {
		t.Errorf("answer: %s", rec.Body)
	}
	if got := queryString(t, e.pool, `SELECT value::text FROM site_setting WHERE key = 'display'`); got != `{"timezone": "Asia/Jayapura"}` {
		t.Errorf("display = %s", got)
	}
	// the site zone is the default: stored as nothing
	if rec := e.put(t, `{"rules":{},"targets":{},"display":{"timezone":"Asia/Makassar"}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := queryString(t, e.pool, `SELECT value::text FROM site_setting WHERE key = 'display'`); got != `{}` {
		t.Errorf("display = %s, want {}", got)
	}
	if got := queryString(t, e.pool, `SELECT string_agg(data->>'timezone', ',' ORDER BY id) FROM audit_log`); got != "Asia/Jayapura,Asia/Makassar" {
		t.Errorf("audit timezones = %s", got)
	}
}

// A save drops the effective config cache and the display zone of the request state, so the next request already
// sees the new values (not after 10 s).
func TestSaveInvalidatesCaches(t *testing.T) {
	e := newEnv(t)
	ctx := sitestate.WithState(t.Context(), sitestate.State{Profile: "bka"})
	read := func() float64 {
		c, err := e.svc.EffectiveConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return c.Rules.Overspeed.ToleranceKmh
	}
	if got := read(); got != 3 {
		t.Fatalf("tolerance %v, want the site.json 3", got)
	}
	if rec := e.put(t, `{"rules":{"overspeed":{"tolerance_kmh":9}},"targets":{},"display":{"timezone":"Asia/Jayapura"}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := read(); got != 9 {
		t.Errorf("tolerance %v after the save, want 9", got)
	}
	st, err := e.svc.site.Current(t.Context())
	if err != nil || st.DisplayTZ != "Asia/Jayapura" {
		t.Errorf("display zone %q (%v), want Asia/Jayapura at once", st.DisplayTZ, err)
	}
}

// A dead Redis does not turn a saved Pengaturan into an error (afterCommit only logs).
func TestSaveWithoutRedisAnswers(t *testing.T) {
	e := newEnv(t)
	e.svc.rdb = redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = e.svc.rdb.(*redis.Client).Close() })
	// the clock read also falls back to the wall clock, which is a different shift: only the answer is checked
	if rec := e.put(t, `{"rules":{"idle":{"min_minutes":9}},"targets":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := queryString(t, e.pool, `SELECT value::text FROM site_setting WHERE key = 'rules'`); got != `{"idle": {"min_minutes": 9}}` {
		t.Errorf("rules = %s", got)
	}
}
