package cutover

// Port of M:cutover/cutover.service.test.ts (one subtest per `it`) through the HTTP routes, plus access, locking and the
// rebuilt daily summary. Day shift of 2 Mar 2020 (06:00 to 18:00 WITA), far from the dates of the fixture.

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/seed/seedtest"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	dt         = "DT-103"
	shiftQuery = "?shiftDate=2020-03-02&shiftCode=DS"
	shiftBody  = `{"shiftDate":"2020-03-02","shiftCode":"DS"}`
	closePath  = "/api/cutover/close"
	reopenPath = "/api/cutover/reopen"
	correctAPI = "/api/cutover/corrections"
)

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	h     http.Handler
	token map[string]string

	operator, material, load, dump string
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	must(t, err)
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	must(t, err)
	_, err = seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), gz, time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC))
	must(t, err)
	seedtest.Accounts(t, pool)
	e := &env{pool: pool, rdb: testenv.Redis(t), token: map[string]string{}}
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, "evt:ops", "sim:clock") }
	clear()
	t.Cleanup(clear)
	e.rec = redisrec.Attach(e.rdb)

	store := authtest.Store(t, pool, e.rdb)
	// an admin gave the menu to the owner role: it may read then, never write
	_, err = store.Core().Pool().Exec(ctx, `INSERT INTO core.role_access (role_id, access_key) VALUES ('owner', 'cutover')`)
	must(t, err)
	for _, role := range []string{"admin", "dispatcher", "safety", "owner"} {
		id := "t-" + role
		e.exec(t, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ($1, $2, $3, 'x')`, id, "Nama "+role, role)
		e.token[role], err = authtest.IssueControl(ctx, store, id)
		must(t, err)
	}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, e.rdb)))
	RegisterRoutes(api, NewHandler(NewService(pool, store.Core().Pool(), e.rdb, report.NewRepository(pool))), store)
	e.h = httpx.Wrap(mux)

	must(t, pool.QueryRow(t.Context(), `
		SELECT (SELECT id FROM operator ORDER BY id LIMIT 1), (SELECT code FROM material ORDER BY code LIMIT 1),
		       (SELECT load_geofence_id FROM fleet ORDER BY id LIMIT 1),
		       (SELECT id FROM geofence WHERE type = 'dumping' ORDER BY id LIMIT 1)`).Scan(&e.operator, &e.material, &e.load, &e.dump))
	return e
}

// reset takes the rows of the test shift away and sets the clock after it (20:00 WITA).
func (e *env) reset(t *testing.T) {
	t.Helper()
	for _, q := range []string{
		`DELETE FROM cycle WHERE shift_date = '2020-03-02'`, `DELETE FROM operator_session WHERE shift_date = '2020-03-02'`,
		`DELETE FROM unit_state_log WHERE shift_date = '2020-03-02'`, `DELETE FROM fuel_hourly WHERE hour_start < '2020-03-04'`,
		`DELETE FROM unit_state_daily WHERE day_start < '2020-03-04'`, `DELETE FROM shift_close`,
	} {
		e.exec(t, q)
	}
	_, err := migratetest.SiteAdmin(t, e.pool).Exec(t.Context(), `DELETE FROM audit_log WHERE entity = 'shift'`)
	must(t, err)
	e.clock("12:00")
	e.rec.Reset()
}

func (e *env) clock(hhmm string) { e.rdb.HSet(context.Background(), "sim:clock", "simTime", iso(hhmm)) }

func iso(hhmm string) string { return "2020-03-02T" + hhmm + ":00.000Z" }

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) id(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	var id int64
	must(t, e.pool.QueryRow(t.Context(), q, args...).Scan(&id))
	return id
}

func (e *env) text(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s *string
	must(t, e.pool.QueryRow(t.Context(), q, args...).Scan(&s))
	if s == nil {
		return "null"
	}
	return *s
}

func (e *env) do(t *testing.T, role, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req.Header.Set("Authorization", "Bearer "+e.token[role])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w.Code, strings.TrimSpace(w.Body.String())
}

// want posts as the dispatcher and checks the status and a part of the answer.
func (e *env) want(t *testing.T, path, body string, status int, part string) {
	t.Helper()
	if code, got := e.do(t, "dispatcher", http.MethodPost, path, body); code != status || !strings.Contains(got, part) {
		t.Errorf("POST %s %s\n got %d %s\nwant %d %s", path, body, code, got, status, part)
	}
}

// correction is a body of the test shift; fields is `"key":value` text.
func body(typ, fields string) string {
	return `{"shiftDate":"2020-03-02","shiftCode":"DS","reason":"dicek lewat radio","type":"` + typ + `",` + fields + `}`
}

func (e *env) fix(t *testing.T, typ, fields string, status int, part string) {
	t.Helper()
	e.want(t, correctAPI, body(typ, fields), status, part)
}

func (e *env) tripFields(payload string) string {
	return fmt.Sprintf(`"payload":%s,"operatorId":%q,"materialCode":%q,"loadGeofenceId":%q,"dumpGeofenceId":%q`,
		payload, e.operator, e.material, e.load, e.dump)
}

func (e *env) trip(t *testing.T, status string) int64 {
	t.Helper()
	return e.id(t, `INSERT INTO cycle (unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, status)
		VALUES ($1, $2, '2020-03-02', 'DS', $3, $3, 40, $4) RETURNING id`, dt, e.material, iso("02:00"), status)
}

func (e *env) session(t *testing.T, unit, logout string) int64 {
	t.Helper()
	var out *string
	if logout != "" {
		s := iso(logout)
		out = &s
	}
	return e.id(t, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login)
		VALUES ($1, $2, '2020-03-02', 'DS', $3, $4, 100) RETURNING id`, unit, e.operator, iso("01:00"), out)
}

func get[T any](t *testing.T, e *env, path string) T {
	t.Helper()
	code, b := e.do(t, "dispatcher", http.MethodGet, path, "")
	var out struct {
		Data T `json:"data"`
	}
	if code != http.StatusOK || json.Unmarshal([]byte(b), &out) != nil {
		t.Fatalf("GET %s: %d %s", path, code, b)
	}
	return out.Data
}

// The rows of the overview as the page reads them.
type overview struct {
	Units []struct {
		UnitID                               string
		FuelL, OperatingS, IdleS, BreakdownS float64
	}
	Trips []struct {
		ID                                        int64
		Status, MaterialCode                      string
		SuspectReason, OperatorID, LoadGeofenceID *string
		Payload                                   float64
	}
	Sessions []struct{ ID int64 }
	History  []struct {
		Actor, Action string
		Data          struct {
			UnitID   string
			Reason   *string
			From, To any
		}
	}
}

// field is one key of the from or to of an audit row (an object, or a list for a status correction).
func field(v any, key string) any {
	m, _ := v.(map[string]any)
	return m[key]
}

func (e *env) overview(t *testing.T) overview {
	t.Helper()
	return get[overview](t, e, "/api/cutover"+shiftQuery)
}

func (o overview) unit(id string) (fuel, operating, idle, breakdown float64) {
	for _, u := range o.Units {
		if u.UnitID == id {
			return u.FuelL, u.OperatingS, u.IdleS, u.BreakdownS
		}
	}
	return -1, -1, -1, -1
}

func (e *env) published(sub string) bool {
	return slices.ContainsFunc(e.rec.Lines(), func(l string) bool { return strings.Contains(l, sub) })
}

func TestCutover(t *testing.T) {
	e := newEnv(t)
	for name, fn := range map[string]func(*testing.T, *env){
		"edit a trip": editTrip, "edit refusals": editRefusals, "reason is optional": optionalReason, "void and count again": voidAccept, "add a trip": addTrip,
		"loader summary": loaderSummary, "fuel": fuelTotals, "session hm": sessionHMs, "status splits an interval": splitStatus,
		"status over an operator change": operatorTurns, "status refusals": statusRefusals, "daily summary": dailySummary,
		"close and reopen": closeReopen, "open tablet session": closeWithOpenSession, "close waits for a correction": closeWaits,
		"shifts": listShifts, "shift checks": shiftChecks, "access": roles,
	} {
		t.Run(name, func(t *testing.T) {
			e.reset(t)
			fn(t, e)
		})
	}
}

func editTrip(t *testing.T, e *env) {
	id := e.trip(t, "valid")
	edit := fmt.Sprintf(`"id":%d,`, id) + e.tripFields("55.5")
	e.fix(t, typeCycleEdit, edit, 200, `{"data":{"unitId":"DT-103"}}`)
	o := e.overview(t)
	if len(o.Trips) != 1 || o.Trips[0].Payload != 55.5 || o.Trips[0].Status != "manual" || *o.Trips[0].OperatorID != e.operator || *o.Trips[0].LoadGeofenceID != e.load {
		t.Errorf("trips %+v", o.Trips)
	}
	if fleet := e.text(t, `SELECT fleet_id FROM cycle WHERE id = $1`, id); fleet == "null" {
		t.Error("the fleet did not follow the front")
	}
	h := o.History
	if got := fmt.Sprint(h[0].Action, h[0].Actor, h[0].Data.UnitID, *h[0].Data.Reason, field(h[0].Data.From, "payload"), field(h[0].Data.To, "payload")); len(h) != 1 ||
		got != fmt.Sprint("cutover_cycle_edit", "Nama dispatcher", dt, "dicek lewat radio", 40.0, 55.5) {
		t.Errorf("history %+v", h)
	}
	want := []string{
		`XADD evt:ops {"ts":"2020-03-02T12:00:00.000Z","actor":"t-dispatcher","type":"cycles_corrected"}`,
		`PUBLISH ui:events {"type":"site_changed","data":{"kind":"cutover"}}`,
	}
	if got := e.rec.Lines(); len(got) != 2 || got[0] != want[0] || !strings.HasSuffix(got[1], `{"type":"site_changed","data":{"kind":"cutover"}}`) {
		t.Errorf("published %v\nwant %v", got, want)
	}
}

func editRefusals(t *testing.T, e *env) {
	id := e.trip(t, "valid")
	edit := fmt.Sprintf(`"id":%d,`, id) + e.tripFields("55.5")
	e.fix(t, typeCycleEdit, edit, 200, "")
	e.fix(t, typeCycleEdit, edit, 400, "Tidak ada yang diubah.")
	e.fix(t, typeCycleEdit, strings.Replace(edit, e.operator, "OPR-NONE", 1), 400, "Pilihan sudah tidak ada. Muat ulang lalu pilih lagi.")
	e.fix(t, typeCycleEdit, `"id":999999999,`+e.tripFields("1"), 404, "Ritase")
	e.exec(t, `UPDATE cycle SET status = 'suspect' WHERE id = $1`, id)
	e.fix(t, typeCycleEdit, fmt.Sprintf(`"id":%d,`, id)+e.tripFields("41"), 409, "Tekan Hitung dulu")
}

func optionalReason(t *testing.T, e *env) {
	id := e.trip(t, "valid")
	e.want(t, correctAPI, fmt.Sprintf(`{"shiftDate":"2020-03-02","shiftCode":"DS","type":"cycle_void","id":%d}`, id), 200, "")
	e.want(t, correctAPI, fmt.Sprintf(`{"shiftDate":"2020-03-02","shiftCode":"DS","type":"cycle_accept","id":%d,"reason":"  "}`, id), 200, "")
	for _, h := range e.overview(t).History {
		if h.Data.Reason != nil {
			t.Errorf("reason %q", *h.Data.Reason)
		}
	}
}

func voidAccept(t *testing.T, e *env) {
	f := fmt.Sprintf(`"id":%d`, e.trip(t, "valid"))
	e.fix(t, typeCycleAccept, f, 409, "Ritase ini baru saja diubah orang lain.")
	e.fix(t, typeCycleVoid, f, 200, "")
	if o := e.overview(t); o.Trips[0].Status != "suspect" || *o.Trips[0].SuspectReason != "voided" {
		t.Errorf("trips %+v", o.Trips)
	}
	e.fix(t, typeCycleVoid, f, 409, "")
	e.fix(t, typeCycleAccept, f, 200, "")
	o := e.overview(t)
	if o.Trips[0].Status != "manual" || o.Trips[0].SuspectReason != nil {
		t.Errorf("trips %+v", o.Trips)
	}
	if h := o.History[0]; h.Action != "cutover_cycle_accept" || field(h.Data.From, "suspectReason") != "voided" || field(h.Data.To, "dumpEndAt") != iso("02:00") {
		t.Errorf("history %+v", h)
	}
}

func addTrip(t *testing.T, e *env) {
	e.trip(t, "valid")
	add := func(at string) string { return `"unitId":"DT-103","dumpEndAt":"` + at + `",` + e.tripFields("40") }
	const outside = "Jam buang harus di dalam shift ini dan sudah lewat."
	e.fix(t, typeCycleAdd, add(iso("10:00")), 400, outside)
	e.fix(t, typeCycleAdd, add(iso("02:01")), 409, "Unit ini sudah punya ritase di sekitar jam itu.")
	e.fix(t, typeCycleAdd, add("2020-03-02T11:00:00+08:00"), 200, "") // 03:00Z
	e.fix(t, typeCycleAdd, add("2020-03-02T03:00:00"), 400, "dumpEndAt")
	e.fix(t, typeCycleAdd, strings.Replace(add(iso("04:00")), dt, "XX-999", 1), 400, "Ritase hanya untuk unit pengangkut.")
	e.clock("05:00")
	e.fix(t, typeCycleAdd, add(iso("06:00")), 400, outside)
	if n := len(e.overview(t).Trips); n != 2 {
		t.Errorf("%d trips", n)
	}
	e.text(t, `SELECT id::text FROM cycle WHERE unit_id = 'DT-103' AND source = 'manual' AND status = 'manual' AND distance_loaded_m > 0
		AND dump_end_at = '2020-03-02T03:00Z' AND fleet_id IS NOT NULL`)
}

func loaderSummary(t *testing.T, e *env) {
	const loader = "DT-104" // bka has no loader here: one unit is made one
	role := e.text(t, `SELECT role FROM unit WHERE id = $1`, loader)
	e.exec(t, `UPDATE unit SET role = 'loader' WHERE id = $1`, loader)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE unit SET role = $2 WHERE id = $1`, loader, role)
	})
	id := e.trip(t, "valid")
	e.exec(t, `UPDATE cycle SET loader_unit_id = $2 WHERE id = $1`, id, loader)
	s := e.session(t, loader, "09:00")
	e.exec(t, `UPDATE operator_session SET summary = '{"workSeconds":28800,"cycles":1}' WHERE id = $1`, s)
	for _, c := range []struct{ typ, want string }{{typeCycleVoid, "0"}, {typeCycleAccept, "1"}} { // manual trips count
		e.fix(t, c.typ, fmt.Sprintf(`"id":%d`, id), 200, "")
		if got := e.text(t, `SELECT summary->>'cycles' FROM operator_session WHERE id = $1`, s); got != c.want {
			t.Errorf("%s: cycles %s, want %s", c.typ, got, c.want)
		}
	}
}

func fuelTotals(t *testing.T, e *env) {
	set := func(l string, status int, part string) {
		t.Helper()
		e.fix(t, typeFuel, `"unitId":"DT-103","liters":`+l, status, part)
	}
	set("300", 200, "")
	if got := e.text(t, `SELECT to_char(hour_start AT TIME ZONE 'UTC', 'HH24:MI') FROM fuel_hourly WHERE unit_id = 'DT-103' AND hour_start < '2020-03-04'`); got != "22:00" {
		t.Errorf("first hour %s", got)
	}
	e.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l, idle_fuel_l) VALUES ('DT-103', $1, 100, 50)`, iso("05:00"))
	set("200", 200, "")
	if fuel, _, _, _ := e.overview(t).unit(dt); fuel != 200 {
		t.Errorf("fuel %v", fuel)
	}
	if got := e.text(t, `SELECT idle_fuel_l::text FROM fuel_hourly WHERE unit_id = 'DT-103' AND hour_start = $1`, iso("05:00")); got != "25.00" {
		t.Errorf("idle fuel %s", got)
	}
	set("200.04", 400, "Tidak ada yang diubah.")
	set("50001", 400, "liters")
	set(`"NaN"`, 400, "liters")
	set("1e400", 400, "")
	e.fix(t, typeFuel, `"unitId":"XX-999","liters":5`, 404, "Unit XX-999")
	if e.published("cycles_corrected") {
		t.Error("fuel must not ask for a recount")
	}
}

func sessionHMs(t *testing.T, e *env) {
	id := e.session(t, dt, "09:00")
	e.exec(t, `UPDATE operator_session SET hm_logout = 108, summary = '{"hmStart":100,"hmEnd":108}' WHERE id = $1`, id)
	set := func(id int64, in, out string, status int, part string) {
		t.Helper()
		e.fix(t, typeSessionHM, fmt.Sprintf(`"id":%d,"hmLogin":%s,"hmLogout":%s`, id, in, out), status, part)
	}
	set(id, "100", "99", 400, "HM akhir tidak boleh lebih kecil dari HM awal.")
	set(id, "100", "108", 400, "Tidak ada yang diubah.")
	set(id, "100", "109.5", 200, "")
	const row = `SELECT concat_ws(' ', hm_logout, coalesce(hm_logout_source, 'null'), summary->>'hmEnd') FROM operator_session WHERE id = $1`
	if got := e.text(t, row, id); got != "109.5 dispatcher 109.5" {
		t.Errorf("row %s", got)
	}
	if !e.published(fmt.Sprintf(`"type":"session_hm_filled","unitId":"DT-103","sessionId":%d`, id)) {
		t.Errorf("published %v", e.rec.Lines())
	}
	set(id, "100", "null", 200, "")
	if got := e.text(t, row, id); got != "null" {
		t.Errorf("cleared row %s", got)
	}
	set(999_999_999, "1", "2", 404, "Sesi operator")
	set(e.session(t, "DT-104", ""), "100", "109", 409, "Sesi ini masih berjalan.")
}

func (e *env) state(t *testing.T, status, from, to, operator string) {
	t.Helper()
	e.exec(t, `INSERT INTO unit_state_log (unit_id, status, started_at, ended_at, shift_date, shift_code, operator_id)
		VALUES ('DT-103', $1, $2, $3, '2020-03-02', 'DS', nullif($4, ''))`, status, iso(from), iso(to), operator)
}

func statusFields(from, to, status, code string) string {
	return fmt.Sprintf(`"unitId":"DT-103","from":%q,"to":%q,"status":%q,"reasonCode":%s`, iso(from), iso(to), status, code)
}

// states are "HH:MM-HH:MM status operator" of the unit, oldest first.
func (e *env) states(t *testing.T) string {
	t.Helper()
	return e.text(t, `SELECT string_agg(to_char(started_at AT TIME ZONE 'UTC', 'HH24:MI') || '-' || to_char(ended_at AT TIME ZONE 'UTC', 'HH24:MI')
		|| ' ' || status || coalesce(' ' || operator_id, ''), ', ' ORDER BY started_at) FROM unit_state_log WHERE unit_id = 'DT-103' AND shift_date = '2020-03-02'`)
}

func splitStatus(t *testing.T, e *env) {
	e.state(t, "operating", "01:00", "05:00", "")
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "standby", `"S06"`), 200, "")
	if got := e.states(t); got != "01:00-02:00 operating, 02:00-03:00 standby, 03:00-05:00 operating" {
		t.Errorf("states %s", got)
	}
	list := get[[]struct{ Status, Source string }](t, e, "/api/cutover/states"+shiftQuery+"&unitId=DT-103")
	if len(list) != 3 || list[1].Status != "standby" || list[1].Source != "dispatcher" {
		t.Errorf("GET states %+v", list)
	}
	if _, operating, idle, _ := e.overview(t).unit(dt); operating != 3*3600 || idle != 3600 {
		t.Errorf("operating %v idle %v", operating, idle)
	}
	e.fix(t, typeStatus, statusFields("06:00", "07:00", "standby", `"S06"`), 409, "Unit ini tidak punya catatan status di jam itu.")
	if n := e.id(t, `SELECT jsonb_array_length(data->'from') FROM audit_log WHERE action = 'cutover_status'`); n != 1 {
		t.Errorf("%d old intervals in the audit row", n)
	}
}

func operatorTurns(t *testing.T, e *env) {
	var b string
	must(t, e.pool.QueryRow(t.Context(), `SELECT id FROM operator ORDER BY id OFFSET 1 LIMIT 1`).Scan(&b))
	e.state(t, "operating", "01:00", "02:00", e.operator)
	e.state(t, "delay", "02:00", "02:30", b)
	e.state(t, "operating", "02:30", "04:00", b)
	e.fix(t, typeStatus, statusFields("01:30", "03:00", "breakdown", "null"), 200, "")
	want := fmt.Sprintf("01:00-01:30 operating %[1]s, 01:30-02:00 breakdown %[1]s, 02:00-03:00 breakdown %[2]s, 03:00-04:00 operating %[2]s", e.operator, b)
	if got := e.states(t); got != want {
		t.Errorf("states\n got %s\nwant %s", got, want)
	}
}

func statusRefusals(t *testing.T, e *env) {
	e.state(t, "operating", "01:00", "05:00", "")
	const hours = "Jam mulai harus sebelum jam selesai"
	e.fix(t, typeStatus, statusFields("03:00", "02:00", "breakdown", "null"), 400, hours)
	e.fix(t, typeStatus, statusFields("09:00", "10:01", "breakdown", "null"), 400, hours)
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "standby", "null"), 400, "Pilih alasan standby atau delay dulu.")
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "operating", `"S06"`), 400, "Pilih alasan standby atau delay dulu.")
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "delay", `"S06"`), 400, "Alasan tidak cocok dengan status yang dipilih.")
	// an interval that still runs: the fixture has one per unit, it is closed for this case
	e.exec(t, `UPDATE unit_state_log SET ended_at = started_at + interval '1 second' WHERE unit_id = 'DT-103' AND ended_at IS NULL`)
	e.exec(t, `UPDATE unit_state_log SET ended_at = NULL WHERE unit_id = 'DT-103' AND shift_date = '2020-03-02'`)
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "breakdown", "null"), 409, "Rentang ini menyentuh status yang sedang berjalan.")
}

// dailySummary: a day that is already summarised is summarised again for the unit, the other units keep their rows.
func dailySummary(t *testing.T, e *env) {
	e.state(t, "operating", "01:00", "05:00", "")
	e.exec(t, `INSERT INTO unit_state_daily (day_start, unit_id, status, seconds)
		SELECT '2020-03-01T22:00Z', u, 'operating', 14400 FROM unnest(ARRAY['DT-103', 'DT-104']) u`)
	e.fix(t, typeStatus, statusFields("02:00", "03:00", "standby", `"S06"`), 200, "")
	got := e.text(t, `SELECT string_agg(unit_id || ' ' || status || ' ' || seconds::int, ', ' ORDER BY unit_id, status) FROM unit_state_daily WHERE day_start < '2020-03-04'`)
	if got != "DT-103 operating 10800, DT-103 standby 3600, DT-104 operating 14400" {
		t.Errorf("daily rows %s", got)
	}
}

func closeReopen(t *testing.T, e *env) {
	void := fmt.Sprintf(`"id":%d`, e.trip(t, "valid"))
	e.clock("09:00")
	e.want(t, closePath, shiftBody, 409, "Shift ini masih berjalan. Tutup setelah jam shift selesai.")
	e.clock("12:00")
	e.want(t, closePath, shiftBody, 200, `{"data":{"closed":true}}`)
	e.want(t, closePath, shiftBody, 409, "Shift ini sudah ditutup.")
	e.fix(t, typeCycleVoid, void, 409, "Shift ini sudah ditutup. Minta admin membukanya lagi.")
	e.want(t, reopenPath, shiftBody, 403, "Akun ini tidak punya akses")
	if code, b := e.do(t, "admin", http.MethodPost, reopenPath, strings.TrimSuffix(shiftBody, "}")+`,"reason":" salah tutup "}`); code != 200 || b != `{"data":{"closed":false}}` {
		t.Errorf("reopen %d %s", code, b)
	}
	if code, b := e.do(t, "admin", http.MethodPost, reopenPath, shiftBody); code != 409 || !strings.Contains(b, "Shift ini belum ditutup.") {
		t.Errorf("reopen twice %d %s", code, b)
	}
	e.fix(t, typeCycleVoid, void, 200, "")
	got := e.text(t, `SELECT string_agg(action || ' ' || (data - 'from' - 'to')::text, ', ' ORDER BY id) FROM audit_log WHERE entity = 'shift' AND entity_id = '2020-03-02:DS'`)
	if got != `cutover_close {}, cutover_reopen {"reason": "salah tutup"}, cutover_cycle_void {"reason": "dicek lewat radio", "unitId": "DT-103"}` {
		t.Errorf("audit %s", got)
	}
}

func closeWithOpenSession(t *testing.T, e *env) {
	e.session(t, dt, "")
	e.want(t, closePath, shiftBody, 409, "Masih ada operator yang login dari shift ini: DT-103.")
	e.exec(t, `UPDATE operator_session SET logout_at = $1 WHERE shift_date = '2020-03-02'`, iso("11:00"))
	e.want(t, closePath, shiftBody, 200, "")
}

// closeWaits: while a correction holds the shift, closing waits, and a correction that comes after the close is refused.
func closeWaits(t *testing.T, e *env) {
	void := body(typeCycleVoid, fmt.Sprintf(`"id":%d`, e.trip(t, "valid")))
	tx, err := e.pool.Begin(t.Context())
	must(t, err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	must(t, shiftclose.Lock(t.Context(), tx, shiftclose.Key{Date: "2020-03-02", Code: "DS"}))
	done := make(chan int, 1)
	go func() {
		code, _ := e.do(t, "dispatcher", http.MethodPost, correctAPI, void)
		done <- code
	}()
	select {
	case code := <-done:
		t.Fatalf("the correction did not wait: %d", code)
	case <-time.After(300 * time.Millisecond):
	}
	_, err = tx.Exec(t.Context(), `INSERT INTO shift_close (shift_date, shift_code, closed_by, closed_at) VALUES ('2020-03-02', 'DS', 'x', now())`)
	must(t, err)
	must(t, tx.Commit(t.Context()))
	if code := <-done; code != 409 {
		t.Errorf("correction after the close: %d", code)
	}
}

func listShifts(t *testing.T, e *env) {
	e.want(t, closePath, shiftBody, 200, "")
	type shifts struct {
		CanReopen bool
		Shifts    []struct {
			ShiftDate, ShiftCode, Start, End string
			Ended                            bool
			ClosedAt, ClosedBy               *string
		}
	}
	d := get[shifts](t, e, "/api/cutover/shifts")
	if d.CanReopen || len(d.Shifts) < 62 {
		t.Fatalf("canReopen %v, %d shifts", d.CanReopen, len(d.Shifts))
	}
	now, ds := d.Shifts[0], d.Shifts[1]
	if now.ShiftCode != "NS" || now.Ended || now.ClosedAt != nil || ds.ShiftDate != "2020-03-02" || ds.ShiftCode != "DS" || !ds.Ended ||
		ds.Start != "2020-03-01T22:00:00.000Z" || ds.End != iso("10:00") || *ds.ClosedAt != iso("12:00") || *ds.ClosedBy != "Nama dispatcher" {
		t.Errorf("shifts %+v %+v", now, ds)
	}
	if code, b := e.do(t, "admin", http.MethodGet, "/api/cutover/shifts", ""); code != 200 || !strings.Contains(b, `"canReopen":true`) {
		t.Errorf("admin %d", code)
	}
}

func shiftChecks(t *testing.T, e *env) {
	id := e.trip(t, "valid")
	trips := get[[]struct{ ID int64 }](t, e, "/api/cutover/trips"+shiftQuery+"&unitId=DT-103")
	if len(trips) != 1 || trips[0].ID != id || len(get[[]struct{}](t, e, "/api/cutover/trips"+shiftQuery+"&unitId=DT-104")) != 0 {
		t.Errorf("trips %+v", trips)
	}
	for _, c := range []struct {
		path, part string
	}{
		{"/api/cutover?shiftDate=2020-03-03&shiftCode=DS", "Shift ini belum mulai."},
		{"/api/cutover", "Data yang dikirim tidak valid (shiftDate): Input tidak valid: diharapkan string, diterima undefined."},
		{"/api/cutover?shiftDate=2020-02-30&shiftCode=DS", "tanggal format ISO tidak valid"},
		{"/api/cutover?shiftDate=2020-03-02&shiftCode=XS", "(shiftCode)"},
		{"/api/cutover/states" + shiftQuery, "(unitId)"},
		{"/api/cutover/trips" + shiftQuery + "&unitId=dt'", "Kode unit tidak valid"},
	} {
		if code, b := e.do(t, "dispatcher", http.MethodGet, c.path, ""); code != 400 || !strings.Contains(b, c.part) {
			t.Errorf("GET %s: %d %s", c.path, code, b)
		}
	}
	e.want(t, closePath, `{"shiftDate":"2020-03-04","shiftCode":"DS"}`, 400, "Shift ini belum mulai.")
	e.want(t, closePath, `{`, 400, "Body permintaan bukan JSON yang valid.")
	e.want(t, closePath, ``, 400, "Body permintaan bukan JSON yang valid.")
	e.want(t, correctAPI, body("nope", `"id":1`), 400, "(type): Input tidak valid.")
}

func roles(t *testing.T, e *env) {
	gets := []string{"/api/cutover/shifts", "/api/cutover" + shiftQuery, "/api/cutover/states" + shiftQuery + "&unitId=DT-103", "/api/cutover/trips" + shiftQuery + "&unitId=DT-103"}
	posts := []string{correctAPI, closePath, reopenPath}
	check := func(role, method, path string, want int) {
		t.Helper()
		if code, b := e.do(t, role, method, path, map[bool]string{true: "{}"}[method == http.MethodPost]); code != want {
			t.Errorf("%s %s %s: %d %s, want %d", role, method, path, code, b, want)
		}
	}
	for _, p := range gets {
		check("", http.MethodGet, p, 401)
		check("safety", http.MethodGet, p, 403)
		check("owner", http.MethodGet, p, 200)
	}
	for _, p := range posts {
		check("", http.MethodPost, p, 401)
		check("safety", http.MethodPost, p, 403)
		check("owner", http.MethodPost, p, 403)
		check("dispatcher", http.MethodPost, p, 400)
	}
}

// TestSiteIsolation: the same shift closed in one site stays open in the other.
func TestSiteIsolation(t *testing.T) {
	a := migratetest.Migrated(t)
	b := migratetest.AddSite(t, a, "mbma")
	ctx := t.Context()
	k := shiftclose.Key{Date: "2020-03-02", Code: "DS"}
	must(t, insertClose(ctx, a, k, "x", time.Now()))
	must(t, audit(ctx, a, k, "x", "cutover_close", struct{}{}))
	closes, err := closesSince(ctx, b, "2020-01-01")
	must(t, err)
	history, err := historyOf(ctx, b, k)
	must(t, err)
	if closed, err := shiftclose.IsClosed(ctx, b, k); err != nil || closed || len(closes)+len(history) != 0 {
		t.Errorf("site b sees the close of site a: %v %v %v", closed, closes, history)
	}
}
