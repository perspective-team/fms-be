package opsession

// Cases ported from W:sessions.test.ts (the opsession part of each; the Processor halves move to the processor
// task) and the DB:sessions.test.ts cases of the helpers the worker calls. Expected values are copied from there.

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
)

// Far in the past so no seed data matches. The day shift ends 18:00 WITA = 10:00Z.
const (
	day      = "2020-03-02"
	dt       = "DT-101"
	loader   = "EX-01"
	opr      = "OPR-1001"
	opr2     = "OPR-1002"
	opr3     = "OPR-1003"
	oprName  = "Agus Setiawan"
	loginTS  = "2020-03-01T22:10:00.000Z" // DS 2020-03-02 sim login 06:10 WITA
	minuteMs = int64(60_000)
)

func at(hhmm string) time.Time {
	t, err := time.Parse(time.RFC3339, day+"T"+hhmm+":00Z")
	if err != nil {
		panic(err)
	}
	return t
}

func ptr[T any](v T) *T { return &v }

func calendar(t *testing.T) shift.Calendar {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Makassar")
	if err != nil {
		t.Fatal(err)
	}
	cal, err := shift.NewCalendar(nil, loc)
	if err != nil {
		t.Fatal(err)
	}
	return cal
}

// newPool is a migrated throwaway database with the units, operators and material the cases use. Session ids
// start at a random high value: tablet:seen:<id> keys then never collide with other tests on the shared Redis.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	base := rand.Int64N(1<<40) + 1<<40 //nolint:gosec // test isolation, not security
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i'),
		   ('M-EX', 'excavator', 'B', 'M', 'i'), ('M-DZ', 'dozer', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class, role) VALUES ('DT-101', 'M-DT', 'dump_truck', NULL),
		   ('DT-102', 'M-DT', 'dump_truck', NULL), ('DT-103', 'M-DT', 'dump_truck', NULL),
		   ('EX-01', 'M-EX', 'excavator', 'loader'), ('EX-02', 'M-EX', 'excavator', 'loader'),
		   ('DZ-01', 'M-DZ', 'dozer', NULL)`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus Setiawan', 'A', 'operator'),
		   ('OPR-1002', 'Budi', 'A', 'operator'), ('OPR-1003', 'Candra', 'B', 'operator')`,
		`INSERT INTO material (code, name, unit, kind) VALUES ('OB', 'Overburden', 'BCM', 'waste') ON CONFLICT DO NOTHING`,
		`ALTER TABLE operator_session ALTER COLUMN id RESTART WITH ` + strconv.FormatInt(base, 10),
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

type sessionOpts struct {
	unit, operator, source string
	loginAt                time.Time
	code                   shift.Code
	hmLogin                *float64
}

func insertSession(t *testing.T, pool *pgxpool.Pool, o sessionOpts) int64 {
	t.Helper()
	if o.operator == "" {
		o.operator = opr
	}
	if o.source == "" {
		o.source = "tablet"
	}
	if o.code == "" {
		o.code = shift.DS
	}
	var id int64
	err := pool.QueryRow(t.Context(), `
		INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		o.unit, o.operator, day, o.code, o.loginAt, o.hmLogin, o.source).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

type sessionRow struct {
	id         int64
	source     string
	logoutAt   *time.Time
	endReason  *string
	hmLogout   *float64
	hmSource   *string
	p2hFailed  int
	p2hSource  *string
	workSecond *int64
}

func rowsOf(t *testing.T, pool *pgxpool.Pool, where string, args ...any) []sessionRow {
	t.Helper()
	rs, err := pool.Query(t.Context(), `SELECT id, source, logout_at, end_reason, hm_logout, hm_logout_source,
		coalesce(jsonb_array_length(p2h->'failed'), -1), p2h->>'source', (summary->>'workSeconds')::bigint
		FROM operator_session WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []sessionRow
	for rs.Next() {
		var r sessionRow
		if err := rs.Scan(&r.id, &r.source, &r.logoutAt, &r.endReason, &r.hmLogout, &r.hmSource, &r.p2hFailed,
			&r.p2hSource, &r.workSecond); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// --- applySessionEvent, loggedInOperator ---

func TestApplySessionEventOperator(t *testing.T) {
	t.Parallel()
	u := Attribution{NoOperator: true}
	ApplySessionEvent(&u, ptr(opr), false)
	if deref(u.SessionOperatorID) != opr || u.NoOperator {
		t.Errorf("got %+v, want operator %s and NoOperator false", u, opr)
	}
}

func TestApplySessionEventHold(t *testing.T) {
	t.Parallel()
	u := Attribution{SessionOperatorID: ptr(opr)}
	ApplySessionEvent(&u, nil, true)
	if u.SessionOperatorID != nil || !u.NoOperator {
		t.Errorf("got %+v, want no operator and NoOperator true", u)
	}
}

func TestApplySessionEventRelease(t *testing.T) {
	t.Parallel()
	u := Attribution{SessionOperatorID: ptr(opr), NoOperator: true}
	ApplySessionEvent(&u, nil, false)
	if u.SessionOperatorID != nil || u.NoOperator {
		t.Errorf("got %+v, want both cleared", u)
	}
	// "" is falsy in the TS: treated like null
	u = Attribution{SessionOperatorID: ptr(opr)}
	ApplySessionEvent(&u, ptr(""), true)
	if u.SessionOperatorID != nil || !u.NoOperator {
		t.Errorf("empty operator: got %+v, want held", u)
	}
}

func TestLoggedInOperator(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a    Attribution
		want *string
	}{
		{Attribution{SessionOperatorID: ptr("A")}, ptr("A")},
		{Attribution{SimOperatorID: ptr("B")}, ptr("B")},
		{Attribution{SessionOperatorID: ptr("A"), SimOperatorID: ptr("B")}, ptr("A")},
		{Attribution{}, nil},
		{Attribution{SessionOperatorID: ptr(""), SimOperatorID: ptr("B")}, ptr("B")}, // "" is falsy
		{Attribution{SessionOperatorID: ptr(""), SimOperatorID: ptr("")}, nil},
	} {
		if got := LoggedInOperator(c.a); !reflect.DeepEqual(got, c.want) {
			t.Errorf("LoggedInOperator(%+v) = %v, want %v", c.a, got, c.want)
		}
	}
}

// --- ParseTabletSeen ---

func TestTabletSeenOldFormat(t *testing.T) {
	t.Parallel()
	if got := ParseTabletSeen(ptr("1762309800000")); got != nil {
		t.Errorf("old plain number = %+v, want absent", got)
	}
}

func TestParseTabletSeen(t *testing.T) {
	t.Parallel()
	for _, raw := range []*string{
		nil, ptr(""), ptr("null"), ptr("[1,2]"), ptr(`"x"`), ptr("{bad"), ptr(`{"wall":1}`), ptr(`{"sim":1}`),
		ptr(`{"wall":"1","sim":2}`), ptr(`{"wall":1,"sim":1e400}`), ptr(`{"wall":true,"sim":2}`),
	} {
		if got := ParseTabletSeen(raw); got != nil {
			t.Errorf("ParseTabletSeen(%v) = %+v, want nil", deref(raw), got)
		}
	}
	got := ParseTabletSeen(ptr(`{"wall":1000.25,"sim":1583143200000.9}`))
	if got == nil || got.WallMs != 1000.25 || got.Sim == nil || got.Sim.UnixMilli() != 1583143200000 {
		t.Fatalf("fractional = %+v", got)
	}
	// JS Date beyond +-8.64e15 ms is Invalid Date: the work window then ignores it, like no value
	if got := ParseTabletSeen(ptr(`{"wall":1,"sim":9e15}`)); got == nil || got.Sim != nil {
		t.Fatalf("invalid date = %+v, want wall kept and sim nil", got)
	}
}

func TestLastSeenMsMatchesJSComparison(t *testing.T) {
	t.Parallel()
	const now = int64(1_800_000_000_000)
	idle := 30 * minuteMs
	// JS: now - (now - idle + 0.5) = idle - 0.5 < idle, not idle yet
	if got := lastSeenMs(float64(now-idle) + 0.5); now-got >= idle {
		t.Errorf("fraction above the boundary counts as idle")
	}
	if got := lastSeenMs(float64(now - idle)); now-got < idle {
		t.Errorf("exact boundary not idle")
	}
	if got := lastSeenMs(1e300); now-got >= idle {
		t.Errorf("huge wall counts as idle")
	}
	if got := lastSeenMs(-1e300); now-got < idle {
		t.Errorf("huge negative wall not idle")
	}
}

// --- payload types ---

func TestPayloadTypes(t *testing.T) {
	t.Parallel()
	jsjson.CheckType(t, reflect.TypeFor[OperatorChanged]())
	jsjson.CheckType(t, reflect.TypeFor[Summary]())
	jsjson.CheckType(t, reflect.TypeFor[simP2H]())
}

func TestOperatorChangedJSON(t *testing.T) {
	t.Parallel()
	b, err := jsjson.Marshal(OperatorChanged{
		UnitID: dt, OperatorID: ptr(opr), OperatorName: ptr(oprName), SessionID: ptr(int64(5)), At: loginTS,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"unitId":"DT-101","operatorId":"OPR-1001","operatorName":"Agus Setiawan","sessionId":5,"at":"2020-03-01T22:10:00.000Z"}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	b, err = jsjson.Marshal(OperatorChanged{UnitID: dt, At: loginTS})
	if err != nil {
		t.Fatal(err)
	}
	want = `{"unitId":"DT-101","operatorId":null,"operatorName":null,"sessionId":null,"at":"2020-03-01T22:10:00.000Z"}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestSimP2HJSON(t *testing.T) {
	t.Parallel()
	b, err := jsjson.Marshal(newSimP2H(time.Date(2020, 3, 2, 6, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"items":{},"reasons":{},"hm":null,"note":null,"at":"2020-03-02T06:00:00.000Z","failed":[],"source":"sim"}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

// --- closeTimedOutSessions (shift ends 10:00Z, limit 12:00Z, now 13:00Z sim) ---

const wallNowMs = int64(1_800_000_000_000)

func seen(t *testing.T, rdb *redis.Client, id int64, wall int64, sim time.Time) {
	t.Helper()
	key := realtime.KeyTabletSeen(id)
	v := `{"wall":` + strconv.FormatInt(wall, 10) + `,"sim":` + strconv.FormatInt(sim.UnixMilli(), 10) + `}`
	if err := rdb.Set(t.Context(), key, v, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.Del(t.Context(), key).Err() })
}

func findTimedOut(list []TimedOut, id int64) *TimedOut {
	for i := range list {
		if list[i].Session.ID == id {
			return &list[i]
		}
	}
	return nil
}

func TestCloseTimedOutIdleTablet(t *testing.T) {
	t.Parallel()
	pool, rdb := newPool(t), testenv.Redis(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("00:00"), hmLogin: ptr(100.0)})
	seen(t, rdb, id, wallNowMs-40*minuteMs, at("10:30"))
	res, err := CloseTimedOut(t.Context(), pool, rdb, calendar(t), at("13:00"), wallNowMs)
	if err != nil {
		t.Fatal(err)
	}
	mine := findTimedOut(res, id)
	if mine == nil || mine.Session.UnitID != dt || mine.Summary.HmEnd != nil {
		t.Fatalf("result = %+v, want the session of %s with no HM end", mine, dt)
	}
	// work window cut at the last activity (sim 10:30): 10.5 hours since the 00:00 login
	if mine.Summary.WorkSeconds != 37800 {
		t.Errorf("workSeconds = %d, want 37800", mine.Summary.WorkSeconds)
	}
	r := rowsOf(t, pool, "id = $1", id)[0]
	if deref(r.endReason) != "timeout" || r.hmLogout != nil || r.hmSource != nil || r.logoutAt == nil ||
		!r.logoutAt.Equal(at("13:00")) || deref(r.workSecond) != 37800 {
		t.Errorf("row = %+v, want timeout at 13:00 without HM", r)
	}
}

func TestCloseTimedOutRecentlySeen(t *testing.T) {
	t.Parallel()
	pool, rdb := newPool(t), testenv.Redis(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("00:00"), hmLogin: ptr(100.0)})
	seen(t, rdb, id, wallNowMs-5*minuteMs, at("12:55"))
	res, err := CloseTimedOut(t.Context(), pool, rdb, calendar(t), at("13:00"), wallNowMs)
	if err != nil {
		t.Fatal(err)
	}
	if findTimedOut(res, id) != nil || rowsOf(t, pool, "id = $1", id)[0].logoutAt != nil {
		t.Errorf("session seen 5 minutes ago was closed")
	}
}

func TestCloseTimedOutNeverSeen(t *testing.T) {
	t.Parallel()
	pool, rdb := newPool(t), testenv.Redis(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("00:00"), hmLogin: ptr(100.0)})
	res, err := CloseTimedOut(t.Context(), pool, rdb, calendar(t), at("13:00"), wallNowMs)
	if err != nil {
		t.Fatal(err)
	}
	if findTimedOut(res, id) == nil {
		t.Errorf("never seen session not closed")
	}
}

func TestCloseTimedOutSkipsSim(t *testing.T) {
	t.Parallel()
	pool, rdb := newPool(t), testenv.Redis(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("00:00"), source: "sim"})
	res, err := CloseTimedOut(t.Context(), pool, rdb, calendar(t), at("13:00"), wallNowMs)
	if err != nil {
		t.Fatal(err)
	}
	if findTimedOut(res, id) != nil || rowsOf(t, pool, "id = $1", id)[0].logoutAt != nil {
		t.Errorf("sim session closed by the tablet timeout")
	}
}

func TestCloseTimedOutBeforeDeadline(t *testing.T) {
	t.Parallel()
	pool, rdb := newPool(t), testenv.Redis(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("00:00"), hmLogin: ptr(100.0)})
	res, err := CloseTimedOut(t.Context(), pool, rdb, calendar(t), at("11:30"), wallNowMs)
	if err != nil {
		t.Fatal(err)
	}
	if findTimedOut(res, id) != nil {
		t.Errorf("closed before shift end + 2 h")
	}
}

// --- simulated operator sessions ---

func loginAt(t *testing.T) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, loginTS)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func simLogin(t *testing.T, pool *pgxpool.Pool, operatorID string, when time.Time) *SimOpened {
	t.Helper()
	r, err := OpenSim(t.Context(), pool, OpenSimParams{
		UnitID: dt, OperatorID: operatorID, At: when, ShiftDate: day, ShiftCode: shift.DS,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOpenSimCreates(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	r := simLogin(t, pool, opr, loginAt(t))
	if r == nil || !r.Created || r.OperatorName != oprName {
		t.Fatalf("OpenSim = %+v, want created with name %s", r, oprName)
	}
	rows := rowsOf(t, pool, "unit_id = $1", dt)
	if len(rows) != 1 || rows[0].id != r.ID || rows[0].source != "sim" || rows[0].logoutAt != nil ||
		rows[0].p2hFailed != 0 || deref(rows[0].p2hSource) != "sim" {
		t.Errorf("rows = %+v, want one open sim row with a passed P2H", rows)
	}
	var hm *float64
	if err := pool.QueryRow(t.Context(), `SELECT hm_login FROM operator_session WHERE id = $1`, r.ID).Scan(&hm); err != nil || hm != nil {
		t.Errorf("hm_login = %v, %v, want NULL", hm, err)
	}
}

func TestOpenSimUnknownOperator(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	if r := simLogin(t, pool, "OPR-X", loginAt(t)); r != nil {
		t.Errorf("OpenSim = %+v, want nil", r)
	}
}

func TestOpenSimBlockedByTablet(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertSession(t, pool, sessionOpts{unit: dt, operator: opr3, loginAt: at("05:00"), hmLogin: ptr(100.0)})
	if r := simLogin(t, pool, opr, at("06:10")); r != nil {
		t.Errorf("unit held by a tablet: OpenSim = %+v, want nil", r)
	}
	insertSession(t, pool, sessionOpts{unit: "DT-103", operator: opr2, loginAt: at("05:00"), hmLogin: ptr(100.0)})
	r, err := OpenSim(t.Context(), pool, OpenSimParams{UnitID: "DT-102", OperatorID: opr2, At: at("06:10"), ShiftDate: day, ShiftCode: shift.DS})
	if err != nil || r != nil {
		t.Errorf("operator held by a tablet: OpenSim = %+v, %v, want nil", r, err)
	}
	if n := len(rowsOf(t, pool, "source = 'sim'")); n != 0 {
		t.Errorf("sim rows = %d, want 0", n)
	}
}

func TestOpenSimReplayKeepsOneRow(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	first := simLogin(t, pool, opr, loginAt(t))
	again := simLogin(t, pool, opr, loginAt(t))
	if again == nil || again.Created || again.ID != first.ID {
		t.Fatalf("replay = %+v, want id %d not created", again, first.ID)
	}
	if n := len(rowsOf(t, pool, "unit_id = $1", dt)); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

func TestOpenSimReplacesOtherSim(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	first := simLogin(t, pool, opr, at("06:10"))
	other := simLogin(t, pool, opr2, at("07:00"))
	if other == nil || !other.Created {
		t.Fatalf("other = %+v, want created", other)
	}
	old := rowsOf(t, pool, "id = $1", first.ID)[0]
	if old.logoutAt == nil || !old.logoutAt.Equal(at("07:00")) || deref(old.endReason) != "replaced" || old.hmLogout != nil {
		t.Errorf("old = %+v, want replaced at 07:00 without HM", old)
	}
	// same login_at after the close: not created again
	replay := simLogin(t, pool, opr, at("06:10"))
	if replay == nil || replay.Created || replay.ID != first.ID {
		t.Errorf("replay = %+v, want id %d not created", replay, first.ID)
	}
}

func TestCloseSim(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	s := simLogin(t, pool, opr, loginAt(t))
	closed, err := CloseSim(t.Context(), pool, dt, opr, at("10:00"))
	if err != nil {
		t.Fatal(err)
	}
	if closed == nil || closed.ID != s.ID || closed.Source != "sim" {
		t.Fatalf("CloseSim = %+v, want session %d", closed, s.ID)
	}
	r := rowsOf(t, pool, "id = $1", s.ID)[0]
	// 22:10Z to 10:00Z
	if deref(r.endReason) != "shift_end" || r.hmLogout != nil || r.logoutAt == nil || !r.logoutAt.Equal(at("10:00")) ||
		deref(r.workSecond) != 42600 {
		t.Errorf("row = %+v, want shift_end at 10:00 without HM", r)
	}
	again, err := CloseSim(t.Context(), pool, dt, opr, at("11:00"))
	if err != nil || again != nil {
		t.Errorf("second CloseSim = %+v, %v, want nil", again, err)
	}
}

func TestCloseSimAlreadyClosed(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	simLogin(t, pool, opr, loginAt(t))
	exec(t, pool, `UPDATE operator_session SET logout_at = $1, end_reason = 'replaced' WHERE unit_id = $2`, at("01:00"), dt)
	closed, err := CloseSim(t.Context(), pool, dt, opr, at("10:00"))
	if err != nil || closed != nil {
		t.Errorf("CloseSim = %+v, %v, want nil without error", closed, err)
	}
}

func TestCloseEndedSim(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ds := insertSession(t, pool, sessionOpts{unit: dt, loginAt: loginAt(t), source: "sim"})
	ns := insertSession(t, pool, sessionOpts{unit: "DT-102", operator: opr2, loginAt: at("10:10"), source: "sim", code: shift.NS})
	tab := insertSession(t, pool, sessionOpts{unit: "DT-103", operator: opr3, loginAt: loginAt(t), hmLogin: ptr(100.0)})
	list, err := CloseEndedSim(t.Context(), pool, calendar(t), at("12:00"))
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != ds || list[0].UnitID != dt {
		t.Fatalf("closed = %+v, want only %d", list, ds)
	}
	r := rowsOf(t, pool, "id = $1", ds)[0]
	if r.logoutAt == nil || !r.logoutAt.Equal(at("10:00")) || deref(r.endReason) != "shift_end" {
		t.Errorf("ds row = %+v, want shift_end at 10:00", r)
	}
	for _, id := range []int64{ns, tab} {
		if rowsOf(t, pool, "id = $1", id)[0].logoutAt != nil {
			t.Errorf("session %d closed, want open", id)
		}
	}
}

func TestCloseWithSummaryTwice(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("06:00"), hmLogin: ptr(100.0)})
	sess := OpenSession{
		ID: id, UnitID: dt, OperatorID: opr, ShiftDate: day, ShiftCode: shift.DS, LoginAt: at("06:00"),
		HmLogin: ptr(100.0), Source: "tablet",
	}
	p := CloseParams{Session: sess, At: at("10:00"), Reason: "logout", HM: ptr(104.5), HMSource: ptr("operator")}
	closed, s, err := CloseWithSummary(t.Context(), pool, p)
	if err != nil || !closed || deref(s.HmEnd) != 104.5 || deref(s.HmStart) != 100 || s.WorkSeconds != 14400 {
		t.Fatalf("first = %v, %+v, %v", closed, s, err)
	}
	p.At = at("11:00")
	closed, s, err = CloseWithSummary(t.Context(), pool, p)
	if err != nil || closed || s.WorkSeconds != 18000 {
		t.Errorf("second = %v, %+v, %v, want not closed with a summary", closed, s, err)
	}
	r := rowsOf(t, pool, "id = $1", id)[0]
	if !r.logoutAt.Equal(at("10:00")) || deref(r.hmLogout) != 104.5 || deref(r.hmSource) != "operator" {
		t.Errorf("row = %+v, want the first close", r)
	}
}

// --- sessionSummary (from 06:00 to 08:00) ---

func insertCycle(t *testing.T, pool *pgxpool.Pool, unit, loaderID, hhmm string, payload float64, status string) {
	t.Helper()
	var ld *string
	if loaderID != "" {
		ld = &loaderID
	}
	exec(t, pool, `INSERT INTO cycle (unit_id, loader_unit_id, material_code, shift_date, shift_code, load_end_at,
		dump_end_at, payload, status) VALUES ($1, $2, 'OB', $3, 'DS', $4, $4, $5, $6)`,
		unit, ld, day, at(hhmm), payload, status)
}

func insertState(t *testing.T, pool *pgxpool.Pool, status, from string, to *string) {
	t.Helper()
	var end *time.Time
	if to != nil {
		end = ptr(at(*to))
	}
	exec(t, pool, `INSERT INTO unit_state_log (unit_id, status, started_at, ended_at, source, shift_date, shift_code)
		VALUES ($1, $2, $3, $4, 'auto', $5, 'DS')`, dt, status, at(from), end, day)
}

func summaryOf(t *testing.T, pool *pgxpool.Pool, unit string, from, to time.Time) Summary {
	t.Helper()
	s, err := SessionSummary(t.Context(), pool, SummaryParams{UnitID: unit, From: from, To: to, HmStart: ptr(100.0), HmEnd: ptr(101.5)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func statusJSON(t *testing.T, s Summary) map[string]int {
	t.Helper()
	b, err := jsjson.Marshal(s.StatusSeconds)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]int
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSummaryHauler(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertCycle(t, pool, dt, "", "06:30", 30.5, "valid")
	insertCycle(t, pool, dt, "", "07:10", 31.25, "manual") // corrected by the control room: counts
	insertCycle(t, pool, dt, "", "07:20", 99, "suspect")
	insertCycle(t, pool, dt, "", "08:00", 40, "valid") // upper bound is exclusive
	insertCycle(t, pool, dt, "", "05:59", 40, "valid") // outside
	s := summaryOf(t, pool, dt, at("06:00"), at("08:00"))
	want := []Production{{Material: "OB", Qty: 61.75, Unit: "BCM"}}
	if s.UnitKind != "hauler" || deref(s.Cycles) != 2 || !reflect.DeepEqual(s.Production, want) ||
		s.WorkSeconds != 7200 || deref(s.HmStart) != 100 || deref(s.HmEnd) != 101.5 {
		t.Errorf("summary = %+v", s)
	}
}

func TestSummaryHaulerWithoutCycles(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	s := summaryOf(t, pool, dt, at("06:00"), at("08:00"))
	b, err := jsjson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"workSeconds":7200,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":100,"hmEnd":101.5}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestSummaryLoader(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertCycle(t, pool, dt, loader, "06:15", 20, "valid")
	insertCycle(t, pool, "DT-102", loader, "06:45", 22, "valid")
	insertCycle(t, pool, "DT-103", "EX-02", "07:00", 50, "valid")
	s := summaryOf(t, pool, loader, at("06:00"), at("08:00"))
	want := []Production{{Material: "OB", Qty: 42, Unit: "BCM"}}
	if s.UnitKind != "loader" || deref(s.Cycles) != 2 || !reflect.DeepEqual(s.Production, want) {
		t.Errorf("summary = %+v", s)
	}
}

func TestSummarySupport(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	for _, unit := range []string{"DZ-01", "NOPE"} {
		s := summaryOf(t, pool, unit, at("06:00"), at("08:00"))
		b, err := jsjson.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"workSeconds":7200,"statusSeconds":{},"cycles":null,"production":null,"unitKind":"support","hmStart":100,"hmEnd":101.5}`
		if string(b) != want {
			t.Errorf("%s: got  %s\nwant %s", unit, b, want)
		}
	}
}

func TestSummaryStatusClipped(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertState(t, pool, "operating", "05:00", ptr("07:00"))
	insertState(t, pool, "standby", "07:00", nil)
	s := summaryOf(t, pool, dt, at("06:00"), at("08:00"))
	if got, want := statusJSON(t, s), map[string]int{"operating": 3600, "standby": 3600}; !reflect.DeepEqual(got, want) {
		t.Errorf("statusSeconds = %v, want %v", got, want)
	}
}

func TestSummaryEndBeforeStart(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertState(t, pool, "operating", "05:00", ptr("09:00"))
	s := summaryOf(t, pool, dt, at("08:00"), at("06:00"))
	if got, want := statusJSON(t, s), map[string]int{"operating": 0}; s.WorkSeconds != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("summary = %+v, statusSeconds %v, want 0 and %v", s, got, want)
	}
}

func TestSummaryStatusSums(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	insertState(t, pool, "operating", "04:00", ptr("05:00"))
	insertState(t, pool, "operating", "06:00", ptr("06:30"))
	insertState(t, pool, "delay", "06:30", ptr("06:45"))
	insertState(t, pool, "operating", "06:45", ptr("09:00"))
	s := summaryOf(t, pool, dt, at("06:00"), at("08:00"))
	if got, want := statusJSON(t, s), map[string]int{"operating": 6300, "delay": 900}; !reflect.DeepEqual(got, want) {
		t.Errorf("statusSeconds = %v, want %v", got, want)
	}
}
