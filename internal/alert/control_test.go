package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// The control room alert routes on a real database and Redis, with the clock pinned at simNow (2026-12-05T02:00:00Z) and a
// fake breakdown side. The breakdown flow with the real breakdown service is in flow_test.go.

const (
	simNow      = "2026-12-05T02:00:00Z"
	safetyUser  = "safety1"
	managerUser = "manager1"
	adminUser   = "admin1"
	typeOver    = "overspeed"
	bad         = "Data yang dikirim tidak valid"
	badEN       = "The submitted data is not valid"
	staleBD     = int64(77)
)

var simTime = mustTime(simNow)

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func ago(d time.Duration) time.Time { return simTime.Add(-d) }

// fakeFlow is the breakdown side: the states the test sets, the calls it got and a hook run on every State call.
type fakeFlow struct {
	state   map[int64]*BreakdownState
	calls   []string
	err     error
	onState func(n int)
	reads   int
}

func (f *fakeFlow) State(_ context.Context, id int64) (*BreakdownState, error) {
	f.reads++
	if f.onState != nil {
		f.onState(f.reads)
	}
	return f.state[id], nil
}

func (f *fakeFlow) call(name string, id int64, actor string, extra ...string) error {
	f.calls = append(f.calls, strings.Join(append([]string{name, fmt.Sprint(id), actor}, extra...), ":"))
	return f.err
}

func (f *fakeFlow) Acknowledge(_ context.Context, id int64, actor string) error {
	return f.call("ack", id, actor)
}

func (f *fakeFlow) Dispatch(_ context.Context, id int64, assignee, actor string) error {
	return f.call("dispatch", id, actor, assignee)
}

func (f *fakeFlow) Resolve(_ context.Context, id int64, actor string) error {
	return f.call("resolve", id, actor)
}

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	svc   *Service
	flow  *fakeFlow
	store *auth.Store
	h     http.Handler
	feed  <-chan *redis.Message
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := newPool(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES
	   ('`+safetyUser+`', 'S', 'safety', 'x'), ('`+managerUser+`', 'M', 'manager', 'x'), ('`+adminUser+`', 'A', 'admin', 'x')`); err != nil {
		t.Fatal(err)
	}
	rdb.Del(ctx, realtime.KeySimClock)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeySimClock) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	ps := rdb.Subscribe(ctx, realtime.ChannelUIEvents)
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(ctx); err != nil { // the subscribe confirmation
		t.Fatal(err)
	}
	flow := &fakeFlow{state: map[int64]*BreakdownState{}}
	svc := NewService(pool, rdb, flow)
	store := authtest.Store(t, pool, rdb)
	e := &env{pool: pool, rdb: rdb, svc: svc, flow: flow, store: store, feed: ps.Channel()}
	e.h = e.serve(store)
	return e
}

// serve is the alert routes below sitestate.Middleware, as in cmd/api: the period of the list needs the site calendar.
func (e *env) serve(store *auth.Store) http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(e.svc), store)
	return httpx.Wrap(mux)
}

type req struct {
	method, path, body string
	user               string // app_user id with a session, "" for none
	en                 bool
}

func (e *env) call(t *testing.T, r req) *httptest.ResponseRecorder {
	t.Helper()
	hr := httptest.NewRequestWithContext(t.Context(), r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		hr.Header.Set("Content-Type", "application/json")
	}
	var cookies []string
	if r.user != "" {
		tok, err := authtest.IssueControl(t.Context(), e.store, r.user)
		if err != nil {
			t.Fatal(err)
		}
		cookies = append(cookies, auth.CookieControl+"="+tok)
	}
	if r.en {
		cookies = append(cookies, i18n.LocaleCookie+"=en")
	}
	if len(cookies) > 0 {
		hr.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, hr)
	return rec
}

// failure is the {error} of a response.
func failure(t *testing.T, rec *httptest.ResponseRecorder) (code, message string) {
	t.Helper()
	var b struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %s: %v", rec.Body, err)
	}
	return b.Error.Code, b.Error.Message
}

// wantError checks status, code and message of a failed call.
func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d: %s", rec.Code, status, rec.Body)
		return
	}
	if c, m := failure(t, rec); c != code || m != message {
		t.Errorf("error = %s %q, want %s %q", c, m, code, message)
	}
}

// published waits for n messages on ui:events, then checks that nothing else arrives.
func (e *env) published(t *testing.T, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	for len(out) < n {
		select {
		case m := <-e.feed:
			out = append(out, m.Payload)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d of %d ui events: %q", len(out), n, out)
		}
	}
	select {
	case m := <-e.feed:
		t.Fatalf("unexpected ui event %s after %q", m.Payload, out)
	case <-time.After(200 * time.Millisecond):
	}
	return out
}

func (e *env) add(t *testing.T, typ, severity string, unit *string, roles []string, at time.Time) Lite {
	t.Helper()
	n := newAlert(typ, unit, at)
	n.Severity, n.TargetRoles = severity, roles
	return mustInsert(t, e.pool, n)
}

// addBreakdownAlert is an open breakdown alert for the breakdown staleBD, with the fake breakdown in state.
func (e *env) addBreakdownAlert(t *testing.T, status string, assignedTo *string) Lite {
	t.Helper()
	n := newAlert(typeBD, ptr(unitA), ago(time.Hour))
	n.RefTable, n.RefID = ptr("breakdown"), ptr(staleBD)
	delete(e.flow.state, staleBD) // "" is a breakdown that is gone
	if status != "" {
		e.flow.state[staleBD] = &BreakdownState{Status: status, AssignedTo: assignedTo}
	}
	return mustInsert(t, e.pool, n)
}

func (e *env) post(t *testing.T, id int64, action, body, user string) *httptest.ResponseRecorder {
	t.Helper()
	return e.call(t, req{method: http.MethodPost, path: fmt.Sprintf("/api/alerts/%d/%s", id, action), body: body, user: user})
}

func (e *env) status(t *testing.T, id int64) string {
	t.Helper()
	s, _, _ := alertRow(t, e.pool, id)
	return s
}

func alertIDs(items []AlertItemDTO) []int64 {
	out := make([]int64, len(items))
	for i, x := range items {
		out[i] = x.ID
	}
	return out
}

func sameIDs(t *testing.T, name string, got []AlertItemDTO, want ...int64) {
	t.Helper()
	g := alertIDs(got)
	if fmt.Sprint(g) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", name, g, want)
	}
}

// The alerts each role sees. Admin and developer see every alert, the others only those aimed at their role,
// newest first; the open count follows the same rule and ignores the window.
func TestAlertListRoleFilter(t *testing.T) {
	e := newEnv(t)
	d := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(4*time.Hour))
	s := e.add(t, typeOver, "critical", ptr(unitB), []string{"safety"}, ago(3*time.Hour))
	both := e.add(t, typeBD, "info", nil, []string{"dispatcher", "safety"}, ago(2*time.Hour))
	m := e.add(t, typeOff, "info", ptr(unitA), []string{"maintenance"}, ago(time.Hour))
	if _, err := e.pool.Exec(t.Context(), `UPDATE alert SET status = 'resolved' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	q := ListQuery{Hours: 24, Limit: 200}
	for _, c := range []struct {
		role string
		want []int64
		open int
	}{
		{"dispatcher", []int64{both.ID, d.ID}, 2},
		{"safety", []int64{both.ID, s.ID}, 2},
		{"maintenance", []int64{m.ID}, 0},
		{"manager", []int64{}, 0},
		{"admin", []int64{m.ID, both.ID, s.ID, d.ID}, 3},
		{"developer", []int64{m.ID, both.ID, s.ID, d.ID}, 3},
	} {
		got, err := e.svc.List(t.Context(), q, c.role)
		if err != nil {
			t.Fatal(err)
		}
		sameIDs(t, c.role, got.Items, c.want...)
		if got.Open != c.open {
			t.Errorf("%s open = %d, want %d", c.role, got.Open, c.open)
		}
		if got.Items == nil {
			t.Errorf("%s items is nil, want []", c.role)
		}
	}
	// the same through HTTP: dispatcher and safety have the alerts key
	rec := e.call(t, req{method: http.MethodGet, path: "/api/alerts?hours=24", user: safetyUser})
	var body struct {
		Data struct {
			Items []struct{ ID int64 }
			Open  int
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s (%v)", rec.Code, rec.Body, err)
	}
	if len(body.Data.Items) != 2 || body.Data.Items[0].ID != both.ID || body.Data.Items[1].ID != s.ID || body.Data.Open != 2 {
		t.Errorf("http safety = %s", rec.Body)
	}
}

// The filters of listAlerts: window, status, type, severity, unit and limit. Only unfinished statuses switch the window off.
func TestAlertListFilters(t *testing.T) {
	e := newEnv(t)
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(5*time.Hour))
	b := e.add(t, typeBD, "critical", ptr(unitB), []string{"dispatcher"}, ago(4*time.Hour))
	c := e.add(t, typeOff, "info", ptr(unitA), []string{"dispatcher"}, ago(30*time.Minute))
	old := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(30*time.Hour))
	future := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, simTime.Add(time.Hour)) // created after "now"
	if _, err := e.pool.Exec(t.Context(), `UPDATE alert SET status = 'acknowledged' WHERE id = $1`, b.ID); err != nil {
		t.Fatal(err)
	}
	run := func(name string, q ListQuery, want ...int64) {
		t.Helper()
		got, err := e.svc.List(t.Context(), q, "dispatcher")
		if err != nil {
			t.Fatal(err)
		}
		sameIDs(t, name, got.Items, want...)
	}
	base := ListQuery{Hours: 24, Limit: 200}
	run("window 24 h (no old, no future)", base, c.ID, b.ID, a.ID)
	run("window 2 h", ListQuery{Hours: 2, Limit: 200}, c.ID)
	run("window 31 days", ListQuery{Hours: 744, Limit: 200}, c.ID, b.ID, a.ID, old.ID)
	run("status", ListQuery{Hours: 24, Limit: 200, Status: []string{"acknowledged", "resolved"}}, b.ID)
	run("type", ListQuery{Hours: 24, Limit: 200, Type: []string{typeOver, typeOff}}, c.ID, a.ID)
	run("severity", ListQuery{Hours: 24, Limit: 200, Severity: []string{"critical", "info"}}, c.ID, b.ID)
	run("unit", ListQuery{Hours: 24, Limit: 200, Unit: ptr(unitA)}, c.ID, a.ID)
	run("limit", ListQuery{Hours: 24, Limit: 2}, c.ID, b.ID)
	run("all filters", ListQuery{Hours: 24, Limit: 200, Status: []string{"open"}, Type: []string{typeOver}, Severity: []string{"warning"}, Unit: ptr(unitA)}, future.ID, a.ID, old.ID)
	run("unfinished, any age", ListQuery{Hours: 2, Limit: 200, Status: []string{"open", "acknowledged", "in_progress"}}, future.ID, c.ID, b.ID, a.ID, old.ID)
	run("unfinished and resolved keep the window", ListQuery{Hours: 2, Limit: 200, Status: []string{"open", "resolved"}}, c.ID)
}

// alertWindow: today by default (the production day, 06:00 WITA), the free range of a custom period, hours win when sent.
// simNow is 10:00 WITA.
func TestAlertListPeriod(t *testing.T) {
	e := newEnv(t)
	today := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(3*time.Hour))
	night := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(5*time.Hour)) // before the DS start
	old := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(5*24*time.Hour))
	for _, c := range []struct {
		query string
		want  []int64
	}{
		{"", []int64{today.ID}},
		{"?period=today", []int64{today.ID}},
		{"?period=7d", []int64{today.ID, night.ID, old.ID}},
		{"?period=custom&from=2026-12-04&to=2026-12-04", []int64{night.ID}},
		{"?period=custom&fromAt=2026-11-30T00:00:00Z&toAt=2026-12-05T06:00:00%2B08:00", []int64{night.ID, old.ID}},
		{"?period=today&hours=6", []int64{today.ID, night.ID}},
		{"?period=today&status=open", []int64{today.ID, night.ID, old.ID}},
	} {
		rec := e.call(t, req{method: http.MethodGet, path: "/api/alerts" + c.query, user: safetyUser})
		var body struct {
			Data struct{ Items []struct{ ID int64 } }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%q: status %d: %s (%v)", c.query, rec.Code, rec.Body, err)
		}
		got := []int64{}
		for _, it := range body.Data.Items {
			got = append(got, it.ID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q = %v, want %v", c.query, got, c.want)
		}
	}
}

// alerts.schema.test.ts: hours count back from now, today ends now, a custom range is taken as sent.
func TestListWindow(t *testing.T) {
	cal, err := shift.NewCalendar(shift.InitialSchedule, time.FixedZone("WITA", 8*3600))
	if err != nil {
		t.Fatal(err)
	}
	ctx := sitestate.WithState(t.Context(), sitestate.State{Calendar: cal})
	now := mustTime("2026-11-09T04:00:00Z")
	for _, c := range []struct{ query, from, to string }{
		{"status=open&hours=24", "2026-11-08T04:00:00Z", "2026-11-09T04:00:00Z"},
		{"period=today", "2026-11-08T22:00:00Z", "2026-11-09T04:00:00Z"},
		{"period=custom&fromAt=2026-11-01T00:00:00Z&toAt=2026-11-02T00:00:00Z", "2026-11-01T00:00:00Z", "2026-11-02T00:00:00Z"},
	} {
		v, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		q, errs := parseListQuery(ctx, v)
		if errs != nil {
			t.Fatalf("%s: %v", c.query, errs)
		}
		if w := listWindow(ctx, q, now); !w.from.Equal(mustTime(c.from)) || !w.to.Equal(mustTime(c.to)) {
			t.Errorf("%s = %v to %v, want %s to %s", c.query, w.from, w.to, c.from, c.to)
		}
	}
}

// listAlertsQuery: the first zod issue, in zod's words, in both languages; absent values take the defaults, odd but valid
// numbers (spaces, 0x10) pass like JS Number().
func TestAlertListValidation(t *testing.T) {
	e := newEnv(t)
	const (
		statusID = `Pilihan tidak valid: diharapkan salah satu dari "open"|"acknowledged"|"in_progress"|"resolved"|"dismissed"`
		statusEN = `Invalid option: expected one of "open"|"acknowledged"|"in_progress"|"resolved"|"dismissed"`
		typeID   = `Pilihan tidak valid: diharapkan salah satu dari "breakdown"|"overspeed"|"fuel_anomaly"|"geofence_violation"|"idle"|"offline"|"dispatch_suggestion"|"hm_missing"|"fatigue"|"fit_to_work"|"left_dump_loaded"|"standby_moving"|"system"`
		typeEN   = `Invalid option: expected one of "breakdown"|"overspeed"|"fuel_anomaly"|"geofence_violation"|"idle"|"offline"|"dispatch_suggestion"|"hm_missing"|"fatigue"|"fit_to_work"|"left_dump_loaded"|"standby_moving"|"system"`
		sevID    = `Pilihan tidak valid: diharapkan salah satu dari "info"|"warning"|"critical"`
		sevEN    = `Invalid option: expected one of "info"|"warning"|"critical"`
		unitPat  = `^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`
		naN      = "Input tidak valid: diharapkan number, diterima NaN"
		undef    = "Invalid input: expected number, received undefined"
		safeMax  = "9007199254740991"
		periodID = `Pilihan tidak valid: diharapkan salah satu dari "shift"|"today"|"7d"|"30d"|"mtd"|"custom"`
		periodEN = `Invalid option: expected one of "shift"|"today"|"7d"|"30d"|"mtd"|"custom"`
		customID = "Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"
		customEN = "Custom period is at most 92 days, and the end date cannot be before the start date"
		rangeID  = "Waktu akhir harus setelah waktu awal, maksimal 92 hari"
		rangeEN  = "End time must be after start time, at most 92 days"
	)
	for _, c := range []struct{ query, where, id, en string }{
		{"status=bad", "status.0", statusID, statusEN},
		{"status=open,bad", "status.1", statusID, statusEN},
		{"type=x", "type.0", typeID, typeEN},
		{"severity=x", "severity.0", sevID, sevEN},
		{"unit=", "unit", "String tidak valid: harus sesuai pola /" + unitPat + "/", "Invalid string: must match pattern /" + unitPat + "/"},
		{"unit=dt-1", "unit", "String tidak valid: harus sesuai pola /" + unitPat + "/", "Invalid string: must match pattern /" + unitPat + "/"},
		{"hours=0", "hours", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"hours=", "hours", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"hours=-5", "hours", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"hours=745", "hours", "Terlalu besar: diharapkan number menjadi <=744", "Too big: expected number to be <=744"},
		{"hours=abc", "hours", naN, undef},
		{"hours=1_0", "hours", naN, undef},
		{"hours=1.5", "hours", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
		{"hours=1e400", "hours", "Input tidak valid: diharapkan number, diterima number", undef},
		{"hours=1e300", "hours", "Terlalu besar: diharapkan int menjadi <=" + safeMax, "Too big: expected int to be <=" + safeMax},
		{"hours=2&hours=abc", "hours", naN, undef},
		{"period=x", "period", periodID, periodEN},
		{"period=", "period", periodID, periodEN},
		{"from=1", "from", "tanggal format ISO tidak valid", "Invalid ISO date"},
		{"to=2026-02-30", "to", "tanggal format ISO tidak valid", "Invalid ISO date"},
		{"fromAt=2026-11-01", "fromAt", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"toAt=2026-11-01T00:00:00", "toAt", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"period=custom&from=2026-11-02&to=2026-11-01", "to", customID, customEN},
		{"period=custom&fromAt=2026-11-02T00:00:00Z&toAt=2026-11-01T00:00:00Z", "toAt", rangeID, rangeEN},
		{"period=custom&fromAt=2026-11-02T00:00:00Z", "toAt", rangeID, rangeEN},
		{"period=custom&fromAt=2026-07-01T00:00:00Z&toAt=2026-11-02T00:00:00Z", "toAt", rangeID, rangeEN},
		{"toAt=2026-11-02T00:00:00Z", "toAt", rangeID, rangeEN}, // on every period
		// the period fields come first, the ranges after every field
		{"status=bad&toAt=x", "toAt", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"toAt=2026-11-02T00:00:00Z&limit=0", "limit", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"limit=501", "limit", "Terlalu besar: diharapkan number menjadi <=500", "Too big: expected number to be <=500"},
		{"limit=0", "limit", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		{"limit=", "limit", "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1"},
		// the keys are checked in schema order: status before hours, whatever the order in the URL
		{"hours=0&status=bad", "status.0", statusID, statusEN},
	} {
		r := req{method: http.MethodGet, path: "/api/alerts?" + c.query, user: safetyUser}
		wantError(t, e.call(t, r), http.StatusBadRequest, "VALIDATION", bad+" ("+c.where+"): "+c.id+".")
		r.en = true
		wantError(t, e.call(t, r), http.StatusBadRequest, "VALIDATION", badEN+" ("+c.where+"): "+c.en+".")
	}
	for _, q := range []string{"", "status=,open,,", "status=", "hours=%205%20", "hours=0x10", "hours=%2B5", "hours=5.", "limit=500", "unit=DT-101", "type=breakdown,idle&severity=critical,", "type=standby_moving"} {
		if rec := e.call(t, req{method: http.MethodGet, path: "/api/alerts?" + q, user: safetyUser}); rec.Code != http.StatusOK {
			t.Errorf("?%s = %d: %s", q, rec.Code, rec.Body)
		}
	}
}

// The detail in the exact shape of the old object: AlertLite, the detail columns, the activity and `breakdown`.
func TestAlertDetailShape(t *testing.T) {
	e := newEnv(t)
	n := newAlert(typeOver, ptr(unitA), ago(time.Hour).Add(123*time.Microsecond))
	n.Message, n.LocationLabel, n.Payload = ptr("msg"), ptr("HR-01 KM 3,2"), json.RawMessage(`{"speed": 62.5}`)
	n.Lon, n.Lat = ptr(117.5), ptr(-1.25)
	a := mustInsert(t, e.pool, n)
	var actID int64
	if err := e.pool.QueryRow(t.Context(), `SELECT id FROM alert_activity WHERE alert_id = $1`, a.ID).Scan(&actID); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"data":{"id":%d,"type":"overspeed","severity":"warning","unitId":"DT-101","title":"T","message":"msg",`+
		`"locationLabel":"HR-01 KM 3,2","status":"open","createdAt":"2026-12-05T01:00:00.000Z","targetRoles":["dispatcher"],"lat":-1.25,"lon":117.5,`+
		`"refTable":null,"refId":null,"payload":{"speed":62.5},"acknowledgedAt":null,"acknowledgedBy":null,"resolvedAt":null,"resolvedBy":null,`+
		`"activity":[{"id":%d,"ts":"2026-12-05T01:00:00.000Z","actor":"system","action":"created","note":null}],"breakdown":null}}`, a.ID, actID)
	rec := e.call(t, req{method: http.MethodGet, path: fmt.Sprintf("/api/alerts/%d", a.ID), user: "dispatcher1"})
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
		t.Errorf("detail\n got %d %s\nwant 200 %s", rec.Code, got, want)
	}
	// a breakdown alert carries the stage and the mechanic of its breakdown, and null when that breakdown is gone
	b := e.addBreakdownAlert(t, "mechanic_dispatched", ptr("LV-02"))
	got, err := e.svc.Detail(t.Context(), b.ID, "dispatcher")
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown == nil || got.Breakdown.Status != "mechanic_dispatched" || *got.Breakdown.AssignedTo != "LV-02" || got.RefTable == nil || *got.RefID != staleBD {
		t.Errorf("breakdown part = %+v", got)
	}
	delete(e.flow.state, staleBD)
	if got, err = e.svc.Detail(t.Context(), b.ID, "dispatcher"); err != nil || got.Breakdown != nil {
		t.Errorf("breakdown part of a missing breakdown = %+v, %v", got.Breakdown, err)
	}
}

// An alert not aimed at the role, and one that does not exist, are the same 404; a bad id is the zod issue without a path.
func TestAlertDetailVisibility(t *testing.T) {
	e := newEnv(t)
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(time.Hour))
	path := fmt.Sprintf("/api/alerts/%d", a.ID)
	notFound := "Alert tidak ditemukan. Muat ulang halaman lalu coba lagi."
	wantError(t, e.call(t, req{method: http.MethodGet, path: path, user: "dispatcher1"}), http.StatusNotFound, "NOT_FOUND", notFound)
	wantError(t, e.call(t, req{method: http.MethodGet, path: path, user: "dispatcher1", en: true}), http.StatusNotFound, "NOT_FOUND",
		"Alert not found. Reload the page, then try again.")
	wantError(t, e.call(t, req{method: http.MethodGet, path: "/api/alerts/999999", user: safetyUser}), http.StatusNotFound, "NOT_FOUND", notFound)
	for _, u := range []string{safetyUser, adminUser} {
		if rec := e.call(t, req{method: http.MethodGet, path: path, user: u}); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body)
		}
	}
	for _, c := range []struct{ id, msgID, msgEN string }{
		{"abc", "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"0", "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"1.5", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
	} {
		wantError(t, e.call(t, req{method: http.MethodGet, path: "/api/alerts/" + c.id, user: safetyUser}), http.StatusBadRequest, "VALIDATION", bad+": "+c.msgID+".")
		wantError(t, e.call(t, req{method: http.MethodGet, path: "/api/alerts/" + c.id, user: safetyUser, en: true}), http.StatusBadRequest, "VALIDATION", badEN+": "+c.msgEN+".")
	}
}

// Each action on a plain alert: the status it moves to, the activity row, who is stamped, and the `alert_updated` event with
// the alert as it is after the change (a note publishes too, the status stays).
func TestAlertActionAckResolve(t *testing.T) { //nolint:cyclop // one scenario per action, a table with the checks
	e := newEnv(t)
	for _, c := range []struct {
		action, body string
		status       string
		activity     string
		note         *string
		ackBy, resBy bool
	}{
		{"ack", ``, "acknowledged", "acknowledged", nil, true, false},
		{"assign", `{"assignee":" Tim A ","note":" cek "}`, "in_progress", "assigned", ptr("Ditugaskan ke Tim A: cek"), true, false},
		{"assign", `{"assignee":"LV-05"}`, "in_progress", "assigned", ptr("Ditugaskan ke LV-05"), true, false},
		{"note", `{"note":" halo "}`, "open", "note", ptr("halo"), false, false},
		{"resolve", `{"note":"ok"}`, "resolved", "resolved", ptr("ok"), true, true},
		{"dismiss", `{}`, "dismissed", "dismissed", nil, true, true},
		{"ack", `{"note":""}`, "acknowledged", "acknowledged", ptr(""), true, false}, // `input.note ?? null` keeps ""
	} {
		a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
		rec := e.post(t, a.ID, c.action, c.body, "dispatcher1")
		var body struct {
			Data struct {
				ID       int64
				Status   string
				Activity []struct{ Action string }
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s (%v)", c.action, rec.Code, rec.Body, err)
		}
		if body.Data.ID != a.ID || body.Data.Status != c.status {
			t.Errorf("%s: answer id %d status %s, want %d %s", c.action, body.Data.ID, body.Data.Status, a.ID, c.status)
		}
		want := a
		want.Status = c.status
		if got := e.published(t, 1); got[0] != `{"type":"alert_updated","data":`+mustJSON(t, want)+`}` {
			t.Errorf("%s: ui event %s", c.action, got[0])
		}
		acts := activities(t, e.pool, a.ID)
		if len(acts) != 1 || acts[0].Action != c.activity || acts[0].Actor != "dispatcher1" || deref(acts[0].Note) != deref(c.note) {
			t.Errorf("%s: activity = %+v, want %s %s", c.action, acts, c.activity, deref(c.note))
		}
		status, ackBy, resBy := alertRow(t, e.pool, a.ID)
		if status != c.status || (ackBy != nil) != c.ackBy || (resBy != nil) != c.resBy {
			t.Errorf("%s: row = %s ack %v resolved %v", c.action, status, ackBy, resBy)
		}
		if len(body.Data.Activity) != 2 || body.Data.Activity[1].Action != c.activity {
			t.Errorf("%s: answer activity = %+v", c.action, body.Data.Activity)
		}
	}
	if len(e.flow.calls) != 0 {
		t.Errorf("a plain alert reached the breakdown flow: %v", e.flow.calls)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// The rules of act: a finished alert takes only a note, a repeated resolve or dismiss gives the same answer without a write,
// an empty note or assignee is a 400.
func TestAlertActionRules(t *testing.T) {
	e := newEnv(t)
	finished := "Alert ini sudah selesai. Buka alert lain atau tambahkan catatan saja."
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher", "safety"}, ago(time.Hour))
	first := e.post(t, a.ID, "resolve", `{"note":"ok"}`, "dispatcher1")
	e.published(t, 1)
	// the same resolve again, by someone else: the same answer, resolved_by and the activity are not touched, nothing is published
	second := e.post(t, a.ID, "resolve", `{"note":"lain"}`, safetyUser)
	if second.Code != http.StatusOK || second.Body.String() != first.Body.String() {
		t.Errorf("repeat resolve = %d %s, want %s", second.Code, second.Body, first.Body)
	}
	e.published(t, 0)
	if _, _, resBy := alertRow(t, e.pool, a.ID); resBy == nil || *resBy != "dispatcher1" {
		t.Errorf("resolved_by = %v, want dispatcher1", resBy)
	}
	if n := len(activities(t, e.pool, a.ID)); n != 1 {
		t.Errorf("%d activity rows, want 1", n)
	}
	// ack and assign on a finished alert are 409 before anything else is checked, and so are dismiss of a resolved one (the
	// guarded UPDATE finds no open row)
	wantError(t, e.post(t, a.ID, "ack", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", finished)
	wantError(t, e.post(t, a.ID, "assign", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", finished)
	wantError(t, e.post(t, a.ID, "dismiss", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", finished)
	e.published(t, 0)
	// a note is still welcome on a finished alert
	if rec := e.post(t, a.ID, "note", `{"note":"nanti"}`, "dispatcher1"); rec.Code != http.StatusOK {
		t.Errorf("note = %d: %s", rec.Code, rec.Body)
	}
	e.published(t, 1)
	if s := e.status(t, a.ID); s != "resolved" {
		t.Errorf("a note changed the status to %s", s)
	}
	// a repeated dismiss is answered like a repeated resolve; a resolve of a dismissed alert is the 409
	d := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
	firstDismiss := e.post(t, d.ID, "dismiss", ``, "dispatcher1")
	e.published(t, 1)
	if again := e.post(t, d.ID, "dismiss", ``, "dispatcher1"); again.Code != http.StatusOK || again.Body.String() != firstDismiss.Body.String() {
		t.Errorf("repeat dismiss = %d %s, want %s", again.Code, again.Body, firstDismiss.Body)
	}
	wantError(t, e.post(t, d.ID, "resolve", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", finished)
	e.published(t, 0)
	open := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
	for _, c := range []struct{ action, body, id, en string }{
		{"note", ``, "Catatan masih kosong. Tulis catatan lalu kirim lagi.", "The note is empty. Write a note, then send again."},
		{"note", `{"note":"   "}`, "Catatan masih kosong. Tulis catatan lalu kirim lagi.", "The note is empty. Write a note, then send again."},
		{"assign", `{"note":"x"}`, "Pilih tim atau unit yang ditugaskan.", "Select the team or unit to assign."},
		{"assign", `{"assignee":"  "}`, "Pilih tim atau unit yang ditugaskan.", "Select the team or unit to assign."},
	} {
		wantError(t, e.post(t, open.ID, c.action, c.body, "dispatcher1"), http.StatusBadRequest, "BAD_REQUEST", c.id)
		rec := e.call(t, req{method: http.MethodPost, path: fmt.Sprintf("/api/alerts/%d/%s", open.ID, c.action), body: c.body, user: "dispatcher1", en: true})
		wantError(t, rec, http.StatusBadRequest, "BAD_REQUEST", c.en)
	}
	if s := e.status(t, open.ID); s != "open" || len(activities(t, e.pool, open.ID)) != 0 {
		t.Errorf("a refused action wrote something: %s", s)
	}
	// finished by someone else between the read and the write: 409 and nothing published
	race := e.addBreakdownAlert(t, "acknowledged", nil)
	e.flow.onState = func(n int) {
		if n == 2 { // the second read is breakdownAction's, after the alert was read as open
			if _, err := e.pool.Exec(t.Context(), `UPDATE alert SET status = 'resolved' WHERE id = $1`, race.ID); err != nil {
				t.Error(err)
			}
		}
	}
	wantError(t, e.post(t, race.ID, "ack", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", finished)
	e.published(t, 0)
}

// Ported from alerts.controller.test.ts: an empty body is `{}` and the action runs, any other body has to fit the schema
// (parseJsonOrEmpty) and a refused one changes nothing.
func TestAlertActionBody(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{``, "  ", `{}`, `{"extra":1}`} {
		a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
		if rec := e.post(t, a.ID, "ack", body, "dispatcher1"); rec.Code != http.StatusOK {
			t.Errorf("ack with %q = %d: %s", body, rec.Code, rec.Body)
		}
		e.published(t, 1)
		if acts := activities(t, e.pool, a.ID); len(acts) != 1 || acts[0].Note != nil {
			t.Errorf("ack with %q: activity = %+v, want one row without a note", body, acts)
		}
	}
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
	wantError(t, e.post(t, a.ID, "ack", `nope`, "dispatcher1"), http.StatusBadRequest, "BAD_REQUEST", "Body permintaan bukan JSON yang valid.")
	long := `{"note":"` + strings.Repeat("x", 501) + `"}`
	for _, c := range []struct{ body, where, id, en string }{
		{`[]`, "", "Input tidak valid: diharapkan object, diterima array", "Invalid input: expected object, received undefined"},
		{`null`, "", "Input tidak valid: diharapkan object, diterima null", "Invalid input: expected object, received undefined"},
		{`{"note":5}`, " (note)", "Input tidak valid: diharapkan string, diterima number", "Invalid input: expected string, received undefined"},
		{`{"note":null}`, " (note)", "Input tidak valid: diharapkan string, diterima null", "Invalid input: expected string, received undefined"},
		{long, " (note)", "Terlalu besar: diharapkan string memiliki <=500 karakter", "Too big: expected string to have <=500 characters"},
		{`{"note":"ok","assignee":"` + strings.Repeat("y", 81) + `"}`, " (assignee)", "Terlalu besar: diharapkan string memiliki <=80 karakter", "Too big: expected string to have <=80 characters"},
	} {
		wantError(t, e.post(t, a.ID, "resolve", c.body, "dispatcher1"), http.StatusBadRequest, "VALIDATION", "Data yang dikirim tidak valid"+c.where+": "+c.id+".")
		rec := e.call(t, req{method: http.MethodPost, path: fmt.Sprintf("/api/alerts/%d/resolve", a.ID), body: c.body, user: "dispatcher1", en: true})
		wantError(t, rec, http.StatusBadRequest, "VALIDATION", "The submitted data is not valid"+c.where+": "+c.en+".")
	}
	if s := e.status(t, a.ID); s != "open" || len(activities(t, e.pool, a.ID)) != 0 {
		t.Errorf("a refused body wrote something: %s", s)
	}
	e.published(t, 0)
	// unknown keys are stripped and the 500th character is allowed
	if rec := e.post(t, a.ID, "note", `{"note":"`+strings.Repeat("z", 500)+`","extra":1}`, "dispatcher1"); rec.Code != http.StatusOK {
		t.Errorf("note of 500 characters = %d: %s", rec.Code, rec.Body)
	}
}

// An unknown action is the 404 of the old controller (after the id check), an unknown alert the 404 of the alert.
func TestAlertUnknownAction(t *testing.T) {
	e := newEnv(t)
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"dispatcher"}, ago(time.Hour))
	wantError(t, e.post(t, a.ID, "close", `{}`, "dispatcher1"), http.StatusNotFound, "NOT_FOUND", "Aksi alert tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	rec := e.call(t, req{method: http.MethodPost, path: fmt.Sprintf("/api/alerts/%d/close", a.ID), user: "dispatcher1", en: true})
	wantError(t, rec, http.StatusNotFound, "NOT_FOUND", "Alert action not found. Reload the page, then try again.")
	// the id is checked first
	wantError(t, e.call(t, req{method: http.MethodPost, path: "/api/alerts/abc/close", user: "dispatcher1"}), http.StatusBadRequest, "VALIDATION",
		bad+": Input tidak valid: diharapkan number, diterima NaN.")
	// the action names are exact
	wantError(t, e.post(t, a.ID, "ACK", ``, "dispatcher1"), http.StatusNotFound, "NOT_FOUND", "Aksi alert tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	wantError(t, e.post(t, 999999, "ack", ``, "dispatcher1"), http.StatusNotFound, "NOT_FOUND", "Alert tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	// an alert aimed at another role is not there for this one either
	other := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(time.Hour))
	wantError(t, e.post(t, other.ID, "ack", ``, "dispatcher1"), http.StatusNotFound, "NOT_FOUND", "Alert tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	if s := e.status(t, other.ID); s != "open" {
		t.Errorf("status = %s: a 404 changed the alert", s)
	}
}

// Breakdown alerts: ack, assign and resolve go through the breakdown flow, which moves the alert itself; when the breakdown is
// already past the stage (or gone) only the alert is updated.
func TestAlertBreakdownActions(t *testing.T) { //nolint:cyclop // subtests of one scenario table

	e := newEnv(t)
	mech := "Alert breakdown hanya bisa ditugaskan ke mekanik. Pilih mekanik dari daftar."
	t.Run("ack runs the breakdown acknowledge and no alert write", func(t *testing.T) {
		a := e.addBreakdownAlert(t, "reported", nil)
		if rec := e.post(t, a.ID, "ack", `{"note":"x"}`, "dispatcher1"); rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if got := fmt.Sprint(e.flow.calls); got != "[ack:77:dispatcher1]" {
			t.Errorf("calls = %s", got)
		}
		e.published(t, 0) // the breakdown service publishes alert_updated, the fake does not
		if s := e.status(t, a.ID); s != "open" || len(activities(t, e.pool, a.ID)) != 0 {
			t.Errorf("the alert was written: %s", s)
		}
		e.flow.calls = nil
	})
	for _, stage := range []string{"acknowledged", "mechanic_dispatched", "in_repair"} {
		t.Run("ack past the stage "+stage, func(t *testing.T) {
			a := e.addBreakdownAlert(t, stage, nil)
			if rec := e.post(t, a.ID, "ack", ``, "dispatcher1"); rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if len(e.flow.calls) != 0 || e.status(t, a.ID) != "acknowledged" {
				t.Errorf("calls %v status %s", e.flow.calls, e.status(t, a.ID))
			}
			e.published(t, 1)
		})
	}
	t.Run("ack of a breakdown that is gone or resolved only moves the alert", func(t *testing.T) {
		a := e.addBreakdownAlert(t, "", nil)
		if rec := e.post(t, a.ID, "ack", ``, "dispatcher1"); rec.Code != http.StatusOK || e.status(t, a.ID) != "acknowledged" {
			t.Errorf("gone: %d %s", rec.Code, rec.Body)
		}
		e.published(t, 1)
		b := e.addBreakdownAlert(t, "resolved", nil)
		if rec := e.post(t, b.ID, "ack", ``, "dispatcher1"); rec.Code != http.StatusOK || e.status(t, b.ID) != "acknowledged" {
			t.Errorf("resolved: %d %s", rec.Code, rec.Body)
		}
		e.published(t, 1)
		if len(e.flow.calls) != 0 {
			t.Errorf("calls = %v", e.flow.calls)
		}
	})
	t.Run("resolve", func(t *testing.T) {
		for _, stage := range []string{"reported", "in_repair"} {
			a := e.addBreakdownAlert(t, stage, nil)
			if rec := e.post(t, a.ID, "resolve", `{"note":"selesai"}`, "dispatcher1"); rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
		}
		if got := fmt.Sprint(e.flow.calls); got != "[resolve:77:dispatcher1 resolve:77:dispatcher1]" {
			t.Errorf("calls = %s", got)
		}
		e.published(t, 0)
		e.flow.calls = nil
		done := e.addBreakdownAlert(t, "resolved", nil)
		if rec := e.post(t, done.ID, "resolve", ``, "dispatcher1"); rec.Code != http.StatusOK || e.status(t, done.ID) != "resolved" || len(e.flow.calls) != 0 {
			t.Errorf("resolved breakdown: %d %s calls %v", rec.Code, e.status(t, done.ID), e.flow.calls)
		}
		e.published(t, 1)
	})
	t.Run("assign", func(t *testing.T) {
		gone := e.addBreakdownAlert(t, "", nil)
		resolved := "Breakdown ini sudah selesai. Mekanik tidak perlu ditugaskan."
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"LV-02"}`, "dispatcher1"), http.StatusConflict, "CONFLICT", resolved)
		e.flow.state[staleBD] = &BreakdownState{Status: "resolved"}
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"LV-02"}`, "dispatcher1"), http.StatusConflict, "CONFLICT", resolved)
		e.flow.state[staleBD] = &BreakdownState{Status: "acknowledged"}
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"Tim A"}`, "dispatcher1"), http.StatusBadRequest, "BAD_REQUEST", mech)
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"lv-02"}`, "dispatcher1"), http.StatusBadRequest, "BAD_REQUEST", mech)
		e.flow.state[staleBD] = &BreakdownState{Status: "reported"}
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"LV-02"}`, "dispatcher1"), http.StatusConflict, "CONFLICT", "Terima laporan breakdown dulu, lalu tugaskan mekanik.")
		if len(e.flow.calls) != 0 {
			t.Fatalf("a refusal reached the flow: %v", e.flow.calls)
		}
		for _, c := range []struct{ stage, assignee, call string }{
			{"acknowledged", " LV-02 ", "dispatch:77:dispatcher1:LV-02"},
			{"mechanic_dispatched", "Tim Workshop", "dispatch:77:dispatcher1:Tim Workshop"},
		} {
			e.flow.state[staleBD] = &BreakdownState{Status: c.stage}
			e.flow.calls = nil
			if rec := e.post(t, gone.ID, "assign", `{"assignee":"`+c.assignee+`"}`, "dispatcher1"); rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", c.stage, rec.Code, rec.Body)
			}
			if got := fmt.Sprint(e.flow.calls); got != "["+c.call+"]" {
				t.Errorf("%s: calls = %s", c.stage, got)
			}
		}
		e.published(t, 0)
		// an error of the breakdown update (here the 409 of a repair that has begun) is the answer
		e.flow.state[staleBD] = &BreakdownState{Status: "in_repair"}
		e.flow.err = apperr.Conflict("sedang diperbaiki")
		wantError(t, e.post(t, gone.ID, "assign", `{"assignee":"LV-02"}`, "dispatcher1"), http.StatusConflict, "CONFLICT", "sedang diperbaiki")
		e.flow.err = nil
	})
	t.Run("a finished breakdown alert is refused before the breakdown is asked", func(t *testing.T) {
		a := e.addBreakdownAlert(t, "reported", nil)
		if _, err := e.pool.Exec(t.Context(), `UPDATE alert SET status = 'resolved' WHERE id = $1`, a.ID); err != nil {
			t.Fatal(err)
		}
		e.flow.calls = nil
		wantError(t, e.post(t, a.ID, "ack", ``, "dispatcher1"), http.StatusConflict, "CONFLICT", "Alert ini sudah selesai. Buka alert lain atau tambahkan catatan saja.")
		wantError(t, e.post(t, a.ID, "assign", `{"assignee":"LV-02"}`, "dispatcher1"), http.StatusConflict, "CONFLICT", "Alert ini sudah selesai. Buka alert lain atau tambahkan catatan saja.")
		if len(e.flow.calls) != 0 {
			t.Errorf("calls = %v", e.flow.calls)
		}
	})
	t.Run("dismiss and note never use the breakdown flow", func(t *testing.T) {
		a := e.addBreakdownAlert(t, "reported", nil)
		e.flow.calls = nil
		if rec := e.post(t, a.ID, "note", `{"note":"x"}`, "dispatcher1"); rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if rec := e.post(t, a.ID, "dismiss", ``, "dispatcher1"); rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		e.published(t, 2)
		if len(e.flow.calls) != 0 {
			t.Errorf("calls = %v", e.flow.calls)
		}
	})
}

// requireAccess runs first: no session is 401 and a role without the keys is 403, also with an id, action or body that
// would fail (never a 400 or a 404). The list and the detail take alerts, live, safety or maintenance; the action only
// alerts, safety or maintenance.
func TestAccessAlerts(t *testing.T) {
	e := newEnv(t)
	a := e.add(t, typeOver, "warning", ptr(unitA), []string{"safety"}, ago(time.Hour))
	routes := []req{
		{method: http.MethodGet, path: "/api/alerts?hours=abc"},
		{method: http.MethodGet, path: "/api/alerts/abc"},
		{method: http.MethodPost, path: "/api/alerts/abc/nope", body: `nope`},
		{method: http.MethodPost, path: fmt.Sprintf("/api/alerts/%d/ack", a.ID)},
	}
	const unauthorized, forbidden = "Sesi berakhir. Silakan masuk lagi.", "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."
	for _, r := range routes {
		wantError(t, e.call(t, r), http.StatusUnauthorized, "UNAUTHORIZED", unauthorized)
	}
	// a role with only `live` may read (list, detail) but not act
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM test_role_access WHERE role_id = 'safety' AND access_key <> 'live'`); err != nil {
		t.Fatal(err)
	}
	live := serveAgain(t, e)
	for _, r := range routes[:2] {
		r.user = safetyUser
		if r.path == "/api/alerts/abc" {
			wantError(t, live.call(t, r), http.StatusBadRequest, "VALIDATION", bad+": Input tidak valid: diharapkan number, diterima NaN.")
			continue
		}
		wantError(t, live.call(t, r), http.StatusBadRequest, "VALIDATION", bad+" (hours): "+"Input tidak valid: diharapkan number, diterima NaN"+".")
	}
	for _, r := range routes[2:] {
		r.user = safetyUser
		wantError(t, live.call(t, r), http.StatusForbidden, "FORBIDDEN", forbidden)
	}
	if rec := live.call(t, req{method: http.MethodGet, path: "/api/alerts", user: safetyUser}); rec.Code != http.StatusOK {
		t.Errorf("list for live = %d: %s", rec.Code, rec.Body)
	}
	if s := e.status(t, a.ID); s != "open" {
		t.Errorf("status = %s: a refused call changed the alert", s)
	}
	// nothing left: everything is 403
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM test_role_access WHERE role_id = 'safety'`); err != nil {
		t.Fatal(err)
	}
	none := serveAgain(t, e)
	for _, r := range routes {
		r.user = safetyUser
		wantError(t, none.call(t, r), http.StatusForbidden, "FORBIDDEN", forbidden)
	}
}

// serveAgain is the same routes on a new session store: the old one cached the role map.
func serveAgain(t *testing.T, e *env) *env {
	t.Helper()
	store := authtest.Store(t, e.pool, e.rdb)
	again := *e
	again.store, again.h = store, e.serve(store)
	return &again
}
