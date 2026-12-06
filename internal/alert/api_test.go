package alert

import (
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	actionAck      = "acknowledged"
	statusResolved = "resolved"
)

type activityRow struct {
	Actor, Action string
	Note          *string
	Ts            time.Time
}

func activities(t *testing.T, pool *pgxpool.Pool, id int64) []activityRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT actor, action, note, ts FROM alert_activity WHERE alert_id = $1 AND action <> 'created' ORDER BY id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []activityRow
	for rows.Next() {
		var r activityRow
		if err := rows.Scan(&r.Actor, &r.Action, &r.Note, &r.Ts); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func alertRow(t *testing.T, pool *pgxpool.Pool, id int64) (status string, ackBy, resBy *string) {
	t.Helper()
	err := pool.QueryRow(t.Context(), `SELECT status, acknowledged_by, resolved_by FROM alert WHERE id = $1`, id).Scan(&status, &ackBy, &resBy)
	if err != nil {
		t.Fatal(err)
	}
	return status, ackBy, resBy
}

// updateAlertStatus (M:alerts/alerts.repository.ts:81): each next value, the activity row, the late call that must not
// reopen or overwrite, and the note-only read.
func TestUpdateStatus(t *testing.T) {
	pool := newPool(t)
	svc := NewAPIService(pool)
	ctx := t.Context()
	a := mustInsert(t, pool, newAlert(typeBD, ptr(unitA), t0))

	step := func(next Next, action, actor string, at time.Time, note *string, wantStatus string) {
		t.Helper()
		l, err := svc.UpdateStatus(ctx, a.ID, next, action, actor, at, note)
		switch {
		case err != nil:
			t.Fatalf("%s: %v", action, err)
		case wantStatus == "" && l != nil:
			t.Fatalf("%s = %+v, want nil", action, l)
		case wantStatus != "" && (l == nil || l.Status != wantStatus):
			t.Fatalf("%s = %+v, want status %s", action, l, wantStatus)
		}
	}
	note := "Mekanik LV-02 ditugaskan"
	step(NextAcknowledged, actionAck, userID, t0, nil, actionAck) // open becomes acknowledged
	step(NextInProgress, "assigned", userID, t0.Add(time.Minute), &note, "in_progress")
	// acknowledging an alert that is already in progress keeps the status (CASE WHEN status = 'open')
	step(NextAcknowledged, actionAck, userID, t0.Add(2*time.Minute), nil, "in_progress")
	// resolve sets resolved_by; a second resolve returns nil, writes nothing and keeps resolved_by
	step(NextResolved, statusResolved, userID, t0.Add(3*time.Minute), nil, statusResolved)
	before := len(activities(t, pool, a.ID))
	step(NextResolved, statusResolved, "other", t0.Add(4*time.Minute), nil, "")
	step(NextInProgress, "assigned", "other", t0.Add(5*time.Minute), nil, "") // a late assign does not reopen it either
	status, ackBy, resBy := alertRow(t, pool, a.ID)
	if status != statusResolved || ackBy == nil || *ackBy != userID || resBy == nil || *resBy != userID {
		t.Errorf("row = %s ack %v res %v", status, ackBy, resBy)
	}
	got := activities(t, pool, a.ID)
	if len(got) != before {
		t.Fatalf("activity rows = %d, were %d before the late calls", len(got), before)
	}
	wantActivities(t, got, []activityRow{
		{Actor: userID, Action: actionAck},
		{Actor: userID, Action: "assigned", Note: &note},
		{Actor: userID, Action: actionAck},
		{Actor: userID, Action: statusResolved},
	})
	// ms precision, like the JS Date
	if !got[1].Ts.Equal(t0.Add(time.Minute).Truncate(time.Millisecond)) {
		t.Errorf("ts = %v", got[1].Ts)
	}
}

// wantActivities compares actor, action and note (not the time).
func wantActivities(t *testing.T, got, want []activityRow) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("activity rows = %+v, want %d", got, len(want))
	}
	for i := range want {
		if got[i].Actor != want[i].Actor || got[i].Action != want[i].Action || !reflect.DeepEqual(got[i].Note, want[i].Note) {
			t.Errorf("activity %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestUpdateStatusDismissAndNote(t *testing.T) {
	pool := newPool(t)
	svc := NewAPIService(pool)
	ctx := t.Context()
	a := mustInsert(t, pool, newAlert(typeOff, ptr(unitA), t0))

	l, err := svc.UpdateStatus(ctx, a.ID, NextDismissed, "dismissed", userID, t0, nil)
	if err != nil || l == nil || l.Status != "dismissed" {
		t.Fatalf("dismiss = %+v, %v", l, err)
	}
	// a note can still be added to a finished alert: NextNote only reads it
	note := "catatan"
	l, err = svc.UpdateStatus(ctx, a.ID, NextNote, "note", userID, t0.Add(time.Minute), &note)
	if err != nil || l == nil || l.Status != "dismissed" || l.ID != a.ID {
		t.Fatalf("note = %+v, %v", l, err)
	}
	if got := activities(t, pool, a.ID); len(got) != 2 || got[1].Action != "note" || got[1].Note == nil || *got[1].Note != note {
		t.Errorf("activities = %+v", got)
	}
	// an alert that does not exist: nil, no error
	if l, err = svc.UpdateStatus(ctx, 987654, NextNote, "note", userID, t0, nil); err != nil || l != nil {
		t.Errorf("missing alert = %+v, %v; want nil", l, err)
	}
}

// The status change and the activity row are one transaction: when the activity insert fails (a trigger makes it
// fail here) the alert is as it was.
func TestUpdateStatusRollsBack(t *testing.T) {
	pool := newPool(t)
	svc := NewAPIService(pool)
	a := mustInsert(t, pool, newAlert(typeBD, ptr(unitA), t0))
	for _, q := range []string{
		`CREATE FUNCTION fail_activity() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no activity'; END $$`,
		`CREATE TRIGGER fail_activity BEFORE INSERT ON alert_activity FOR EACH ROW WHEN (NEW.action = 'assigned') EXECUTE FUNCTION fail_activity()`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.UpdateStatus(t.Context(), a.ID, NextInProgress, "assigned", userID, t0, nil); err == nil {
		t.Fatal("want the activity insert to fail")
	}
	if status, ackBy, _ := alertRow(t, pool, a.ID); status != "open" || ackBy != nil {
		t.Errorf("row = %s ack %v, want it untouched", status, ackBy)
	}
	if n := len(activities(t, pool, a.ID)); n != 0 {
		t.Errorf("%d activity rows after the failure", n)
	}
}

func TestUpdateStatusLiteJSON(t *testing.T) {
	pool := newPool(t)
	a := mustInsert(t, pool, New{
		Type: typeBD, Severity: "critical", UnitID: ptr(unitA), Title: "T", Lon: ptr(117.5), Lat: ptr(-1.25),
		TargetRoles: []string{"dispatcher", "maintenance"}, CreatedAt: t0,
	})
	l, err := NewAPIService(pool).UpdateStatus(t.Context(), a.ID, NextInProgress, "assigned", userID, t0, nil)
	if err != nil || l == nil {
		t.Fatal(err)
	}
	want := mustJSON(t, Lite{
		ID: a.ID, Type: typeBD, Severity: "critical", UnitID: ptr(unitA), Title: "T", Status: "in_progress",
		CreatedAt: a.CreatedAt, TargetRoles: []string{"dispatcher", "maintenance"}, Lat: a.Lat, Lon: a.Lon,
	})
	if got := mustJSON(t, l); got != want {
		t.Errorf("lite\n got %s\nwant %s", got, want)
	}
	if !reflect.DeepEqual(l.TargetRoles, []string{"dispatcher", "maintenance"}) || l.Lon == nil || float64(*l.Lon) != 117.5 {
		t.Errorf("lite = %+v", l)
	}
}
