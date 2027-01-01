package alert

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const (
	unitA   = "DT-101"
	unitB   = "DT-102"
	userID  = "dispatcher1"
	typeBD  = "breakdown"
	typeOff = "offline"
	// sqlResolvedRows counts the 'resolved' activity rows of an alert.
	sqlResolvedRows = `SELECT count(*) FROM alert_activity WHERE alert_id = $1 AND action = 'resolved'`
)

// t0 has microseconds on purpose: JS Date holds milliseconds, JSON shows .123Z.
var t0 = time.Date(2026, 12, 1, 6, 0, 0, 123456000, time.UTC)

// newPool is a migrated throwaway database with two units and one app user (alert references unit and app_user).
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitA + `', 'M1', 'dump_truck')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitB + `', 'M1', 'dump_truck')`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('` + userID + `', 'D', 'dispatcher', 'x')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func ptr[T any](v T) *T { return &v }

func newAlert(typ string, unit *string, at time.Time) New {
	return New{
		Type: typ, Severity: "warning", UnitID: unit, Title: "T", TargetRoles: []string{"dispatcher"}, CreatedAt: at,
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mustInsert(t *testing.T, pool *pgxpool.Pool, a New) Lite {
	t.Helper()
	l, err := Insert(t.Context(), pool, a)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := jsjson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// setStatus moves alerts out of 'open' to prepare the cases that must not be resolved (or must).
func setStatus(t *testing.T, pool *pgxpool.Pool, status string, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if _, err := pool.Exec(t.Context(), `UPDATE alert SET status = $2 WHERE id = $1`, id, status); err != nil {
			t.Fatal(err)
		}
	}
}

func idsOf(ls []Lite) []int64 {
	out := make([]int64, len(ls))
	for i, l := range ls {
		out[i] = l.ID
	}
	return out
}

// checkNotResolved fails when any of the alerts got a 'resolved' activity row.
func checkNotResolved(t *testing.T, pool *pgxpool.Pool, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if n := count(t, pool, sqlResolvedRows, id); n != 0 {
			t.Errorf("alert %d got %d resolved activity rows, want 0", id, n)
		}
	}
}

// checkResolved checks the returned alerts, in order, and their activity row (actor, note, time) and resolved_at.
func checkResolved(t *testing.T, pool *pgxpool.Pool, got []Lite, want []int64, actor string, note *string, at time.Time) {
	t.Helper()
	if !slices.Equal(idsOf(got), want) {
		t.Fatalf("resolved ids = %v, want %v (in that order)", idsOf(got), want)
	}
	for _, l := range got {
		if l.Status != "resolved" {
			t.Errorf("alert %d status = %s", l.ID, l.Status)
		}
		q := sqlResolvedRows + ` AND actor = $2 AND ts = $3 AND note IS NOT DISTINCT FROM $4`
		if n := count(t, pool, q, l.ID, actor, at, note); n != 1 {
			t.Errorf("alert %d: %d resolved activity rows for actor %s", l.ID, n, actor)
		}
		if n := count(t, pool, `SELECT count(*) FROM alert WHERE id = $1 AND resolved_at = $2`, l.ID, at); n != 1 {
			t.Errorf("alert %d: resolved_at not set", l.ID)
		}
	}
}

func TestLiteIsJSCompatible(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[Lite]())
}

func TestInsertReturnsLite(t *testing.T) {
	pool := newPool(t)
	l := mustInsert(t, pool, New{
		Type: typeBD, Severity: "critical", UnitID: ptr(unitA), RefTable: ptr("breakdown"), RefID: ptr(int64(7)),
		Title: "T", Message: ptr("M<>&"), LocationLabel: ptr("HR-01 KM 3,2"), Lon: ptr(117.5), Lat: ptr(-1.25),
		TargetRoles: []string{"dispatcher", "maintenance"}, CreatedAt: t0, Payload: json.RawMessage(`{"k":1}`),
	})
	want := fmt.Sprintf(`{"id":%d,"type":"breakdown","severity":"critical","unitId":"DT-101","title":"T",`+
		`"message":"M<>&","locationLabel":"HR-01 KM 3,2","status":"open","createdAt":"2026-12-01T06:00:00.123Z",`+
		`"targetRoles":["dispatcher","maintenance"],"lat":-1.25,"lon":117.5}`, l.ID)
	if got := mustJSON(t, l); got != want {
		t.Errorf("lite JSON\n got %s\nwant %s", got, want)
	}
	var actor, action string
	var ts time.Time
	err := pool.QueryRow(t.Context(), `SELECT actor, action, ts FROM alert_activity WHERE alert_id = $1`, l.ID).Scan(&actor, &action, &ts)
	if err != nil {
		t.Fatal(err)
	}
	if actor != "system" || action != "created" || !ts.Equal(t0.Truncate(time.Millisecond)) {
		t.Errorf("activity = %s %s %s", actor, action, ts)
	}
	var payload string
	if err := pool.QueryRow(t.Context(), `SELECT payload::text FROM alert WHERE id = $1`, l.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if payload != `{"k": 1}` {
		t.Errorf("payload = %s", payload)
	}
}

func TestInsertNullsAndDefaults(t *testing.T) {
	pool := newPool(t)
	// No unit, no point, no payload, nil roles: nulls in the JSON, empty (not null) roles, payload {}, given actor.
	a := newAlert("system", nil, t0)
	a.TargetRoles = nil
	a.Actor = userID
	l := mustInsert(t, pool, a)
	want := fmt.Sprintf(`{"id":%d,"type":"system","severity":"warning","unitId":null,"title":"T","message":null,`+
		`"locationLabel":null,"status":"open","createdAt":"2026-12-01T06:00:00.123Z","targetRoles":[],"lat":null,"lon":null}`, l.ID)
	if got := mustJSON(t, l); got != want {
		t.Errorf("lite JSON\n got %s\nwant %s", got, want)
	}
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE id = $1 AND payload = '{}' AND geom IS NULL`, l.ID); n != 1 {
		t.Errorf("payload/geom defaults: %d rows", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM alert_activity WHERE alert_id = $1 AND actor = $2`, l.ID, userID); n != 1 {
		t.Errorf("activity actor: %d rows", n)
	}
	// Only one of lon/lat given: no point.
	half := newAlert("system", nil, t0.Add(time.Second))
	half.Lon = ptr(1.0)
	if l2 := mustInsert(t, pool, half); l2.Lon != nil || l2.Lat != nil {
		t.Errorf("half point: lon %v lat %v", l2.Lon, l2.Lat)
	}
}

func TestInsertOnce(t *testing.T) {
	pool := newPool(t)
	ctx := t.Context()
	a := newAlert("idle", ptr(unitA), t0)
	if first, err := InsertOnce(ctx, pool, a); err != nil || first == nil {
		t.Fatalf("first InsertOnce = %v, %v", first, err)
	}
	if again, err := InsertOnce(ctx, pool, a); err != nil || again != nil {
		t.Fatalf("second InsertOnce = %v, %v; want nil", again, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM alert`); n != 1 {
		t.Errorf("alert rows = %d, want 1", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM alert_activity`); n != 1 {
		t.Errorf("activity rows = %d, want 1", n)
	}
	// Another type, unit or time is a different key.
	other, otherUnit, otherTime := a, a, a
	other.Type = typeOff
	otherUnit.UnitID = ptr(unitB)
	otherTime.CreatedAt = a.CreatedAt.Add(time.Millisecond)
	for _, x := range []New{other, otherUnit, otherTime} {
		if got, err := InsertOnce(ctx, pool, x); err != nil || got == nil {
			t.Errorf("InsertOnce(%+v) = %v, %v; want a row", x, got, err)
		}
	}
	// A nil unit never matches (SQL NULL), so it is inserted again, like the old code.
	noUnit := newAlert("system", nil, t0)
	for range 2 {
		if got, err := InsertOnce(ctx, pool, noUnit); err != nil || got == nil {
			t.Errorf("InsertOnce(no unit) = %v, %v; want a row", got, err)
		}
	}
}

// TestInsertOnceKey (Q-P3-4): the dedupe index alert_worker_once_key also holds the session (ref_id) and the
// geofence, and leaves the refuel deviation alert (fuel_anomaly with ref_table) and other types alone.
func TestInsertOnceKey(t *testing.T) {
	pool := newPool(t)
	ctx := t.Context()
	twice := func(name string, a, b New, wantSecond bool) {
		t.Helper()
		if got, err := InsertOnce(ctx, pool, a); err != nil || got == nil {
			t.Fatalf("%s: first InsertOnce = %v, %v", name, got, err)
		}
		got, err := InsertOnce(ctx, pool, b)
		if err != nil || (got != nil) != wantSecond {
			t.Errorf("%s: second InsertOnce = %v, %v; want a row %v", name, got, err, wantSecond)
		}
	}
	tamper := newAlert("fuel_anomaly", ptr(unitA), t0)
	twice("tamper", tamper, tamper, false)
	refuel := tamper
	refuel.RefTable, refuel.RefID = ptr("refuel_event"), ptr(int64(1))
	twice("refuel deviation", refuel, refuel, true)

	gf := newAlert("geofence_violation", ptr(unitA), t0)
	gf.Payload = json.RawMessage(`{"geofenceId":"GF-1"}`)
	gf2 := gf
	gf2.Payload = json.RawMessage(`{"geofenceId":"GF-2"}`)
	twice("other geofence", gf, gf2, true)

	hm := newAlert("hm_missing", ptr(unitA), t0)
	hm.RefID = ptr(int64(1))
	hm2 := hm
	hm2.RefID = ptr(int64(2))
	twice("other session", hm, hm2, true)

	// Insert (api, tablet, other worker alerts) is unchanged for types outside the index.
	bd := newAlert(typeBD, ptr(unitA), t0)
	mustInsert(t, pool, bd)
	mustInsert(t, pool, bd)
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE type = $1`, typeBD); n != 2 {
		t.Errorf("breakdown rows = %d, want 2", n)
	}
}

// refAlerts inserts five open alerts: three on ref (breakdown, 5), one on (breakdown, 6), one on (operator_session, 5).
func refAlerts(t *testing.T, pool *pgxpool.Pool) (open, ack, done, otherID, otherTable Lite) {
	t.Helper()
	mk := func(refTable string, refID int64, n int) Lite {
		a := newAlert(typeBD, ptr(unitA), t0.Add(time.Duration(n)*time.Second))
		a.RefTable, a.RefID = &refTable, &refID
		return mustInsert(t, pool, a)
	}
	open, ack, done = mk("breakdown", 5, 0), mk("breakdown", 5, 1), mk("breakdown", 5, 2)
	otherID, otherTable = mk("breakdown", 6, 3), mk("operator_session", 5, 4)
	setStatus(t, pool, "acknowledged", ack.ID)
	setStatus(t, pool, "resolved", done.ID)
	return open, ack, done, otherID, otherTable
}

func TestResolveByRef(t *testing.T) {
	pool := newPool(t)
	open, ack, done, otherID, otherTable := refAlerts(t, pool)

	at := t0.Add(time.Hour).Truncate(time.Millisecond) // what the column holds, for the equality checks
	got, err := ResolveByRef(t.Context(), pool, "breakdown", 5, at, userID)
	if err != nil {
		t.Fatal(err)
	}
	checkResolved(t, pool, got, []int64{open.ID, ack.ID}, userID, nil, at)
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE resolved_by = $1`, userID); n != 2 {
		t.Errorf("resolved_by set on %d alerts, want 2", n)
	}
	checkNotResolved(t, pool, done.ID, otherID.ID, otherTable.ID)
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE status = 'open'`); n != 2 {
		t.Errorf("open alerts = %d, want 2 (other ref and other table)", n)
	}
}

func TestResolveByRefNonUserActor(t *testing.T) {
	pool := newPool(t)
	_, _, _, otherID, _ := refAlerts(t, pool)

	// An actor that is not an app user: resolved_by stays NULL, the activity keeps the name.
	at := t0.Add(time.Hour).Truncate(time.Millisecond)
	got, err := ResolveByRef(t.Context(), pool, "breakdown", 6, at, "sim_operator")
	if err != nil {
		t.Fatal(err)
	}
	checkResolved(t, pool, got, []int64{otherID.ID}, "sim_operator", nil, at)
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE id = $1 AND resolved_by IS NULL`, otherID.ID); n != 1 {
		t.Error("resolved_by should be NULL for a non-user actor")
	}
}

func TestResolveByRefNoMatch(t *testing.T) {
	pool := newPool(t)
	// Nothing matches: an empty, non-nil slice (JSON [] not null).
	got, err := ResolveByRef(t.Context(), pool, "breakdown", 99, t0, userID)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("no match = %#v, %v; want empty non-nil", got, err)
	}
}

func TestResolveOpen(t *testing.T) {
	pool := newPool(t)
	mk := func(typ, unit string, n int) Lite {
		return mustInsert(t, pool, newAlert(typ, ptr(unit), t0.Add(time.Duration(n)*time.Second)))
	}
	a, b, dismissed := mk(typeOff, unitA, 0), mk(typeOff, unitA, 1), mk(typeOff, unitA, 2)
	otherUnit, otherType := mk(typeOff, unitB, 3), mk("idle", unitA, 4)
	setStatus(t, pool, "in_progress", b.ID)
	setStatus(t, pool, "dismissed", dismissed.ID)

	at := t0.Add(time.Hour).Truncate(time.Millisecond)
	const note = "Data kembali masuk"
	got, err := ResolveOpen(t.Context(), pool, unitA, typeOff, at, note)
	if err != nil {
		t.Fatal(err)
	}
	checkResolved(t, pool, got, []int64{a.ID, b.ID}, "system", ptr(note), at)
	if n := count(t, pool, `SELECT count(*) FROM alert WHERE resolved_by IS NOT NULL`); n != 0 {
		t.Errorf("resolved_by set on %d alerts, want 0", n)
	}
	checkNotResolved(t, pool, dismissed.ID, otherUnit.ID, otherType.ID)
	if again, err := ResolveOpen(t.Context(), pool, unitA, typeOff, at, "x"); err != nil || again == nil || len(again) != 0 {
		t.Errorf("second call = %#v, %v; want empty non-nil", again, err)
	}
}
