package shiftplan

// Port of M:shifts/shifts.service.test.ts, over HTTP so the access check, the body check and the JSON are covered too.
// The old tests mocked Redis and the publishers; here Redis is real and redisrec records the XADD and PUBLISH.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"testing"
)

const (
	initialWire = `{"effectiveFrom":null,"transitionStart":null,"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30"}`
	scheduledA  = `{"effectiveFrom":"2026-11-07T23:00:00.000Z","transitionStart":"2026-11-07T10:00:00.000Z","dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}`

	opsChanged = `XADD evt:ops {"ts":"2026-11-07T02:00:00.000Z","actor":"admin","type":"shift_schedule_changed"}`
	simChanged = `PUBLISH cmd:sim {"cmd":"shift_schedule"}`
	uiChanged  = `PUBLISH ui:events {"type":"site_changed","data":{"kind":"shifts"}}`
)

func (e *env) preview(t *testing.T, h http.Handler, b string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, call{method: http.MethodPost, path: "/api/shifts/preview", body: b, token: e.admin})
}

func (e *env) save(t *testing.T, h http.Handler, b string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, call{method: http.MethodPost, path: "/api/shifts", body: b, token: e.admin})
}

func (e *env) cancel(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, call{method: http.MethodDelete, path: "/api/shifts/scheduled", token: e.admin})
}

func (e *env) overview(t *testing.T, h http.Handler) overview {
	t.Helper()
	return data[overview](t, do(t, h, call{method: http.MethodGet, path: "/api/shifts", token: e.admin}))
}

// preview: the transition is the night shift of Saturday; an hour that is not a multiple of 15 minutes is refused with
// ok false, code, field and message (the ok shape has none of those keys, the refusal none of version and transition).
func TestPreview(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	expect(t, e.preview(t, h, `{`+inputA+`}`), http.StatusOK,
		`{"data":{"ok":true,"now":"`+nowDS+`","version":`+scheduledA+`,`+
			`"transition":{"code":"NS","shiftDate":"2026-11-07","start":"2026-11-07T10:00:00.000Z","end":"2026-11-07T23:00:00.000Z"},`+
			`"replacesScheduled":false}}`)
	expect(t, e.preview(t, h, `{"dsStart":"07:10","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}`), http.StatusOK,
		`{"data":{"ok":false,"now":"`+nowDS+`","code":"step","field":"dsStart","message":"Jam harus kelipatan 15 menit."}}`)
	expect(t, do(t, h, call{
		method: http.MethodPost, path: "/api/shifts/preview", token: e.admin, lang: "en",
		body: `{"dsStart":"07:10","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}`,
	}), http.StatusOK, `{"data":{"ok":false,"now":"`+nowDS+`","code":"step","field":"dsStart","message":"Times must be in 15 minute steps."}}`)
	e.published(t) // a preview writes and publishes nothing
	if n := e.count(t, "true"); n != 1 {
		t.Errorf("rows after previews = %d, want 1", n)
	}
}

// Closes the TODO item "shift.Plan.Field empty is null": a refusal that is about no single field has `"field":null`,
// and the key is there (zod / the old `field: plan.field`), while the ok answer has no `field` at all.
func TestPlanFieldEmptyIsNull(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	// the same hours as the running schedule
	expect(t, e.preview(t, h, `{"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30"}`), http.StatusOK,
		`{"data":{"ok":false,"now":"`+nowDS+`","code":"unchanged","field":null,"message":"Jadwal baru sama dengan jadwal yang berlaku."}}`)
}

// The first version has `-infinity` as effective_from: the overview sends null (the old SQL turned it into NULL), and
// every other date as an ISO string with milliseconds. Closes the TODO item "-infinity".
func TestOverviewInfinityIsNull(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	rec := do(t, h, call{method: http.MethodGet, path: "/api/shifts", token: e.admin})
	// createdAt of the first row is the migration time, so it is a pattern; every null key is there, not left out
	want := regexp.MustCompile(`^\{"data":\{"now":"` + nowDS + `","ishomaWindowMin":120,"ishoma":\{"durationMin":60,"groups":2\},"versions":\[` +
		`\{"id":1,"effectiveFrom":null,"transitionStart":null,"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30",` +
		`"status":"active","createdByName":null,"createdAt":"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z","cancelledAt":null,"cancelledByName":null\}\]\}\}$`)
	if rec.Code != http.StatusOK || !want.MatchString(body(rec)) {
		t.Errorf("got %d %s\nwant a match of %s", rec.Code, body(rec), want)
	}
}

// save: a row, the audit row, the Redis version and copy, the three messages in order, and the overview with the new
// version scheduled above the active one.
func TestSaveBumpsScheduleVersion(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	// prime the process cache of the site state: after the save the next request must see the new schedule
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/site/shift-schedule", token: e.disp}), http.StatusOK,
		`{"data":{"versions":[`+initialWire+`]}}`)
	e.rec.Reset()

	o := data[overview](t, e.save(t, h, saveA))
	if n := e.count(t, "true"); n != 2 {
		t.Errorf("rows = %d, want 2", n)
	}
	e.checkAudit(t, "shift_schedule_update", "2", `{"version":`+scheduledA+`,"replacedId":null,`+
		`"transition":{"code":"NS","start":"2026-11-07T10:00:00.000Z","end":"2026-11-07T23:00:00.000Z"}}`)

	// INCR shift:schedule:version and SET shift:schedule with the wire JSON of the whole schedule
	e.checkRedis(t, "1", `[`+initialWire+`,`+scheduledA+`]`)
	e.published(t, opsChanged, simChanged, uiChanged)

	if !reflect.DeepEqual(statuses(o), []string{"scheduled", "active"}) {
		t.Fatalf("statuses %v", statuses(o))
	}
	// the new version: id, hours, the site clock as created_at and the name of the user who saved it
	if got, want := fmt.Sprintf("%d %s %s %s", o.Versions[0].ID, o.Versions[0].DSStart, o.Versions[0].CreatedAt, deref(o.Versions[0].CreatedByName)),
		"2 07:00 "+nowDS+" Andi"; got != want {
		t.Errorf("new version %q, want %q", got, want)
	}

	// the site state of this process reloaded without waiting for anything
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/site/shift-schedule", token: e.disp}), http.StatusOK,
		`{"data":{"versions":[`+initialWire+`,`+scheduledA+`]}}`)

	// a cancel bumps it again
	e.cancel(t, h)
	e.checkRedis(t, "2", `[`+initialWire+`]`)
	e.checkAudit(t, "shift_schedule_cancel", "2", `{}`)
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// checkRedis is the version counter and the JSON copy of the schedule that the simulator reads.
func (e *env) checkRedis(t *testing.T, wantVersion, wantCopy string) {
	t.Helper()
	for key, want := range map[string]string{"shift:schedule:version": wantVersion, "shift:schedule": wantCopy} {
		if got, err := e.rdb.Get(t.Context(), key).Result(); err != nil || got != want {
			t.Errorf("%s = %q (%v), want %q", key, got, err, want)
		}
	}
}

// checkAudit is the newest audit_log row: its action, the shift_schedule id it is about and its data (as JSON values).
func (e *env) checkAudit(t *testing.T, action, entityID, wantData string) {
	t.Helper()
	var gotAction, entity, gotID string
	var raw []byte
	if err := e.pool.QueryRow(t.Context(), `SELECT action, entity, entity_id, data::text FROM audit_log ORDER BY id DESC LIMIT 1`).
		Scan(&gotAction, &entity, &gotID, &raw); err != nil {
		t.Fatal(err)
	}
	if gotAction != action || entity != "shift_schedule" || gotID != entityID {
		t.Errorf("audit %s %s %s, want %s shift_schedule %s", gotAction, entity, gotID, action, entityID)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(wantData), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("audit data\n got  %v\n want %v", got, want)
	}
}

// Saving again replaces the scheduled change: the old row stays as history with cancelled_at and cancelled_by.
func TestSaveReplacesScheduled(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	a := data[overview](t, e.save(t, h, saveA))
	var scheduledID int
	for _, v := range a.Versions {
		if v.Status == "scheduled" {
			scheduledID = v.ID
		}
	}
	if scheduledID != 2 {
		t.Fatalf("scheduled id %d", scheduledID)
	}
	o := data[overview](t, e.save(t, h, `{`+inputB+`,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":2}`))
	var cancelledBy, dsStart string
	var cancelledAt *string
	if err := e.pool.QueryRow(t.Context(),
		`SELECT to_char(ds_start, 'HH24:MI'), cancelled_by, to_char(cancelled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')
		 FROM shift_schedule WHERE id = 2`).Scan(&dsStart, &cancelledBy, &cancelledAt); err != nil {
		t.Fatal(err)
	}
	if dsStart != "07:00" || cancelledBy != "admin" || cancelledAt == nil || *cancelledAt != nowDS {
		t.Errorf("replaced row: %s %s %v", dsStart, cancelledBy, cancelledAt)
	}
	if n := e.count(t, "cancelled_at IS NULL AND transition_start > '"+nowDS+"'"); n != 1 {
		t.Errorf("pending = %d, want 1", n)
	}
	if !reflect.DeepEqual(statuses(o), []string{"scheduled", "active"}) || o.Versions[0].DSStart != "05:00" || o.Versions[1].Status != "cancelled" {
		t.Errorf("overview %+v", o.Versions)
	}
}

// #45: a scheduled change of another admin that this user has not seen (expectScheduledId null) is a 409 and stays.
func TestUpdateStalePlan(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	e.save(t, h, saveA)
	e.rec.Reset()
	before := e.count(t, "true")

	// B previewed before A saved, so B does not know the scheduled change
	expect(t, e.save(t, h, saveB), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Ada perubahan jadwal baru dari pengguna lain. Muat ulang lalu cek pratinjau lagi."}}`)
	if n := e.count(t, "true"); n != before {
		t.Errorf("rows = %d, want %d", n, before)
	}
	if n := e.count(t, "cancelled_at IS NULL AND transition_start > '"+nowDS+"'"); n != 1 {
		t.Errorf("pending = %d, want the one of A", n)
	}
	// a wrong id is stale too
	expect(t, e.save(t, h, `{`+inputB+`,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":99}`), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Ada perubahan jadwal baru dari pengguna lain. Muat ulang lalu cek pratinjau lagi."}}`)
	// and one that expects a scheduled change when there is none
	e.cancel(t, h)
	e.rec.Reset()
	expect(t, e.save(t, h, `{`+inputB+`,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":2}`), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Ada perubahan jadwal baru dari pengguna lain. Muat ulang lalu cek pratinjau lagi."}}`)
	e.published(t)
	expect(t, do(t, h, call{
		method: http.MethodPost, path: "/api/shifts", token: e.admin, lang: "en",
		body: `{` + inputB + `,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":2}`,
	}), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Another user has saved a new schedule change. Reload, then check the preview again."}}`)
}

// Cancel, then save the same hours again (the partial unique index only covers rows that are not cancelled).
func TestCancelThenSaveAgain(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	e.save(t, h, saveA)
	o := data[overview](t, e.cancel(t, h))
	if o.Versions[0].Status != "cancelled" {
		t.Errorf("newest version status %q, want cancelled", o.Versions[0].Status)
	}
	var action string
	if err := e.pool.QueryRow(t.Context(), `SELECT action FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&action); err != nil || action != "shift_schedule_cancel" {
		t.Errorf("last audit %q (%v)", action, err)
	}
	if n := e.count(t, "cancelled_at IS NULL AND transition_start > '"+nowDS+"'"); n != 0 {
		t.Errorf("pending after cancel = %d", n)
	}
	e.save(t, h, saveA)
	if n := e.count(t, "cancelled_at IS NULL AND transition_start > '"+nowDS+"'"); n != 1 {
		t.Errorf("pending after save again = %d", n)
	}
}

// A preview from a shift that is over (expectTransitionStart differs) is a 409 and writes and publishes nothing.
func TestSaveStalePreview(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	e.rec.Reset()
	expect(t, e.save(t, h, `{`+inputA+`,"expectTransitionStart":"2026-11-07T22:00:00.000Z","expectScheduledId":null}`), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Shift sudah berganti sejak pratinjau dibuat. Cek pratinjau baru, lalu simpan lagi."}}`)
	if n := e.count(t, "true"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
	e.published(t)
	// zod accepts an offset, and the same instant in another zone is the same preview (18:00 +08:00 is 10:00Z)
	o := data[overview](t, e.save(t, h, `{`+inputA+`,"expectTransitionStart":"2026-11-07T18:00:00.000000+08:00","expectScheduledId":null}`))
	if !reflect.DeepEqual(statuses(o), []string{"scheduled", "active"}) {
		t.Errorf("statuses %v after a save with an offset", statuses(o))
	}
}

// The shift changed since the preview and the plan is no longer valid: still 409, not 400 (the stale check comes first).
func TestSaveStaleBeforeInvalid(t *testing.T) {
	e := newEnv(t, "2026-11-07T12:00:00.000Z") // Sat 20.00 WITA, night shift
	h := e.server()
	in := `"dsStart":"13:00","nsStart":"23:00","dsIshomaStart":"13:00","nsIshomaStart":"23:00"`
	type previewData struct {
		OK         bool `json:"ok"`
		Transition struct {
			Start string `json:"start"`
		} `json:"transition"`
	}
	p := data[previewData](t, e.preview(t, h, `{`+in+`}`))
	if !p.OK || p.Transition.Start != "2026-11-07T22:00:00.000Z" {
		t.Fatalf("preview %+v", p)
	}
	e.setClock(t, "2026-11-07T22:30:00.000Z") // Sun 06.30 WITA, day shift: the transition would be 19 hours
	before := e.count(t, "true")
	expect(t, e.save(t, h, `{`+in+`,"expectTransitionStart":"`+p.Transition.Start+`","expectScheduledId":null}`), http.StatusConflict,
		`{"error":{"code":"SHIFT_PLAN_STALE","message":"Shift sudah berganti sejak pratinjau dibuat. Cek pratinjau baru, lalu simpan lagi."}}`)
	if n := e.count(t, "true"); n != before {
		t.Errorf("rows = %d, want %d", n, before)
	}
}

// Hours the planner refuses are a 400 SHIFT_INVALID with the planner's text.
func TestSaveInvalidHours(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	expect(t, e.save(t, h, `{"dsStart":"07:10","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30","expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":null}`),
		http.StatusBadRequest, `{"error":{"code":"SHIFT_INVALID","message":"Jam harus kelipatan 15 menit."}}`)
	e.published(t)
}

// Cancel with nothing scheduled and cancel after the transition shift started are 409s with their own codes.
func TestCancelNothingScheduled(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	expect(t, e.cancel(t, h), http.StatusConflict,
		`{"error":{"code":"SHIFT_NOTHING_SCHEDULED","message":"Tidak ada perubahan jadwal yang terjadwal. Muat ulang halaman untuk melihat jadwal terbaru."}}`)
	e.published(t)
	e.save(t, h, saveA)
	e.setClock(t, "2026-11-07T12:00:00.000Z") // the transition shift (from 10:00Z) is running
	expect(t, e.cancel(t, h), http.StatusConflict,
		`{"error":{"code":"SHIFT_TRANSITION_STARTED","message":"Shift transisi sudah mulai, perubahan tidak bisa dibatalkan lagi. Simpan jadwal baru kalau perlu."}}`)
	if o := e.overview(t, h); !reflect.DeepEqual(statuses(o), []string{"transition", "active"}) {
		t.Errorf("statuses %v, want transition, active", statuses(o))
	}
}

// requireAccess comes before the body: no session is 401 and a role without `shifts` is 403, also with a body that
// would be a 400. GET /api/site/shift-schedule needs a session only.
func TestAccessShifts(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	for _, c := range []call{
		{method: http.MethodGet, path: "/api/shifts"},
		{method: http.MethodPost, path: "/api/shifts", body: `{`},
		{method: http.MethodPost, path: "/api/shifts/preview", body: `{}`},
		{method: http.MethodDelete, path: "/api/shifts/scheduled"},
		{method: http.MethodGet, path: "/api/site/shift-schedule"},
	} {
		expect(t, do(t, h, c), http.StatusUnauthorized, wantUnauthorized)
	}
	for _, c := range []call{
		{method: http.MethodGet, path: "/api/shifts"},
		{method: http.MethodPost, path: "/api/shifts", body: `{`},
		{method: http.MethodPost, path: "/api/shifts/preview", body: `{}`},
		{method: http.MethodDelete, path: "/api/shifts/scheduled"},
	} {
		c.token = e.disp
		expect(t, do(t, h, c), http.StatusForbidden, wantForbidden)
	}
	if rec := do(t, h, call{method: http.MethodGet, path: "/api/site/shift-schedule", token: e.disp}); rec.Code != http.StatusOK {
		t.Errorf("client schedule with a role without shifts: %d %s", rec.Code, body(rec))
	}
	e.published(t)
	if n := e.count(t, "true"); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

// The trimmed schedule for the browser: the version in force now becomes the first one (effectiveFrom null).
func TestClientScheduleTrimmed(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	e.save(t, h, saveA)
	// after the new version took effect (Sun 8 Nov 2026 08.00 WITA) the old one is dropped and 07:00 is the first
	e.setClock(t, "2026-11-08T00:00:00.000Z")
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/site/shift-schedule", token: e.admin}), http.StatusOK,
		`{"data":{"versions":[{"effectiveFrom":null,"transitionStart":null,"dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}]}}`)
}

// GET /api/ui/context needs no session (login and tablet screens render before one) and carries the profile, the
// zones and the trimmed schedule; a display zone chosen in Pengaturan > Umum replaces the site zone for display.
func TestUIContext(t *testing.T) {
	e := newEnv(t, nowDS)
	h := e.server()
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/ui/context"}), http.StatusOK,
		`{"data":{"profile":"bka","siteTimeZone":"Asia/Makassar","displayTimeZone":"","shiftSchedule":{"versions":[{"effectiveFrom":null,"transitionStart":null,"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30"}]},"session":null}}`)
	if _, err := e.pool.Exec(t.Context(),
		`INSERT INTO site_setting (key, value) VALUES ('display', '{"timezone":"Asia/Jakarta"}')`); err != nil {
		t.Fatal(err)
	}
	h = e.server() // fresh provider: the display zone cache (10 s) starts empty
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/ui/context"}), http.StatusOK,
		`{"data":{"profile":"bka","siteTimeZone":"Asia/Makassar","displayTimeZone":"Asia/Jakarta","shiftSchedule":{"versions":[{"effectiveFrom":null,"transitionStart":null,"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30"}]},"session":null}}`)
	// a scheduled change stays behind the session (GET /api/site/shift-schedule): only the version in force now
	e.save(t, h, saveA)
	cur := `{"effectiveFrom":null,"transitionStart":null,"dsStart":"06:00","nsStart":"18:00","dsIshomaStart":"11:30","nsIshomaStart":"23:30"}`
	next := `{"effectiveFrom":"2026-11-07T23:00:00.000Z","transitionStart":"2026-11-07T10:00:00.000Z","dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"}`
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/ui/context"}), http.StatusOK,
		`{"data":{"profile":"bka","siteTimeZone":"Asia/Makassar","displayTimeZone":"Asia/Jakarta","shiftSchedule":{"versions":[`+cur+`]},"session":null}}`)
	// with a control room session: the user, the role's keys and home page, and every version
	w := do(t, h, call{method: http.MethodGet, path: "/api/ui/context", token: e.disp})
	if w.Code != http.StatusOK {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	var got struct {
		Data struct {
			ShiftSchedule json.RawMessage `json:"shiftSchedule"`
			Session       struct {
				User   map[string]string `json:"user"`
				Access []string          `json:"access"`
				Home   *string           `json:"home"`
			} `json:"session"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if s := string(got.Data.ShiftSchedule); s != `{"versions":[`+cur+`,`+next+`]}` {
		t.Errorf("schedule with session = %s", s)
	}
	ses := got.Data.Session
	if ses.User["id"] != "dispatcher" || ses.User["role"] != "dispatcher" || ses.User["name"] != "Rizky" {
		t.Errorf("user = %v", ses.User)
	}
	if !slices.Contains(ses.Access, "dispatch") || slices.Contains(ses.Access, "shifts") {
		t.Errorf("access = %v", ses.Access)
	}
	if ses.Home == nil || *ses.Home == "" {
		t.Errorf("home = %v", ses.Home)
	}
	// an unknown token is no session, not an error
	expect(t, do(t, h, call{method: http.MethodGet, path: "/api/ui/context", token: "nope"}), http.StatusOK,
		`{"data":{"profile":"bka","siteTimeZone":"Asia/Makassar","displayTimeZone":"Asia/Jakarta","shiftSchedule":{"versions":[`+cur+`]},"session":null}}`)
}
