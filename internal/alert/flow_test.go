package alert_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// The alert actions on a breakdown alert with the real breakdown service behind them (breakdown.Service.ForAlerts): the
// breakdown moves, the alert follows through the breakdown flow, and the events are the breakdown board's.

const (
	flowNow  = "2026-12-05T02:00:00Z"
	flowUnit = "DT-103"
	flowUser = "dispatcher1"
)

type flowEnv struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	svc   *alert.Service
	feed  <-chan *redis.Message
	ended []string
}

func newFlowEnv(t *testing.T) *flowEnv {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + flowUnit + `', 'M1', 'dump_truck')`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('` + flowUser + `', 'D', 'dispatcher', 'x')`,
		`INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	keys := []string{realtime.StreamOps, realtime.KeySimClock}
	rdb.Del(ctx, keys...)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), keys...) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", flowNow).Err(); err != nil {
		t.Fatal(err)
	}
	ps := rdb.PSubscribe(ctx, "ui:*", realtime.ChannelSimCommand)
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	e := &flowEnv{pool: pool, rdb: rdb, feed: ps.Channel()}
	bd := breakdown.NewService(pool, rdb, breakdown.WithEndSessions(func(_ context.Context, unitID string, _ time.Time, actor string) (bool, error) {
		e.ended = append(e.ended, unitID+":"+actor)
		return true, nil
	}))
	e.svc = alert.NewService(pool, rdb, bd.ForAlerts())
	return e
}

// seed makes a breakdown in the status (assigned to the mechanic when given) and its open alert.
func (e *flowEnv) seed(t *testing.T, status, assignedTo string) (breakdownID, alertID int64) {
	t.Helper()
	q := `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, assigned_to)
	  VALUES ($1, 'B01', 'dispatcher', $2, '2026-12-05T01:00:00Z', NULLIF($3, '')) RETURNING id`
	if err := e.pool.QueryRow(t.Context(), q, flowUnit, status, assignedTo).Scan(&breakdownID); err != nil {
		t.Fatal(err)
	}
	roles := []string{"dispatcher"}
	bdTable := "breakdown"
	l, err := alert.Insert(t.Context(), e.pool, alert.New{
		Type: "breakdown", Severity: "critical", UnitID: ptr(flowUnit), RefTable: &bdTable, RefID: &breakdownID,
		Title: "Breakdown", TargetRoles: roles, CreatedAt: mustTime("2026-12-05T01:00:00Z"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return breakdownID, l.ID
}

func ptr[T any](v T) *T { return &v }

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func (e *flowEnv) row(t *testing.T, table string, id int64) (status string) {
	t.Helper()
	if err := e.pool.QueryRow(t.Context(), fmt.Sprintf(`SELECT status FROM %s WHERE id = $1`, table), id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// events waits for n messages on the UI and simulator channels, as "<channel> <type>", then checks nothing else came.
func (e *flowEnv) events(t *testing.T, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	for len(out) < n {
		select {
		case m := <-e.feed:
			out = append(out, m.Channel+" "+kindOf(m.Payload))
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d of %d events: %q", len(out), n, out)
		}
	}
	select {
	case m := <-e.feed:
		t.Fatalf("unexpected event %s %s after %q", m.Channel, m.Payload, out)
	case <-time.After(200 * time.Millisecond):
	}
	slices.Sort(out)
	return out
}

// kindOf is the "type" of a UI event or the "cmd" of a simulator command in its JSON.
func kindOf(payload string) string {
	for _, key := range []string{`"type":"`, `"cmd":"`} {
		if _, rest, ok := strings.Cut(payload, key); ok {
			kind, _, _ := strings.Cut(rest, `"`)
			return kind
		}
	}
	return payload
}

func (e *flowEnv) act(t *testing.T, id int64, kind string, in alert.ActionInput) (alert.AlertDetailDTO, error) {
	t.Helper()
	return e.svc.Act(t.Context(), id, kind, in, flowUser, "dispatcher")
}

// ack of a reported breakdown acknowledges the breakdown; its alert is moved by the breakdown flow (acknowledged by the
// actor, one activity row), and the answer is the alert read again, with the stage of the breakdown.
func TestAlertAckThroughBreakdown(t *testing.T) {
	e := newFlowEnv(t)
	bd, al := e.seed(t, "reported", "")
	got, err := e.act(t, al, alert.ActionAck, alert.ActionInput{})
	if err != nil {
		t.Fatal(err)
	}
	if e.row(t, "breakdown", bd) != "acknowledged" || e.row(t, "alert", al) != "acknowledged" {
		t.Errorf("breakdown %s, alert %s", e.row(t, "breakdown", bd), e.row(t, "alert", al))
	}
	if got.Status != "acknowledged" || got.Breakdown == nil || got.Breakdown.Status != "acknowledged" || got.AcknowledgedBy == nil || *got.AcknowledgedBy != flowUser {
		t.Errorf("answer = %+v", got)
	}
	if n := len(got.Activity); n != 2 || got.Activity[1].Action != "acknowledged" || *got.Activity[1].Actor != flowUser {
		t.Errorf("activity = %+v", got.Activity)
	}
	want := []string{"ui:events alert_updated", "ui:events breakdown_updated", "ui:unit:" + flowUnit + " breakdown_updated"}
	if got := e.events(t, 3); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
	// the same ack again: the breakdown is past that stage, so only the alert is written (it is acknowledged already)
	again, err := e.act(t, al, alert.ActionAck, alert.ActionInput{})
	if err != nil || again.Status != "acknowledged" {
		t.Errorf("second ack = %+v, %v", again, err)
	}
}

// assign sends a mechanic through the breakdown (stage mechanic_dispatched, the alert in progress with the note of the
// breakdown flow), a repair that has begun refuses with the breakdown's 409, and an assignee that is not a mechanic is
// refused before the breakdown is touched.
func TestAlertAssignThroughBreakdown(t *testing.T) {
	e := newFlowEnv(t)
	bd, al := e.seed(t, "acknowledged", "")
	got, err := e.act(t, al, alert.ActionAssign, alert.ActionInput{Assignee: ptr("LV-02"), Note: ptr("cepat")})
	if err != nil {
		t.Fatal(err)
	}
	if e.row(t, "breakdown", bd) != "mechanic_dispatched" || got.Status != "in_progress" || got.Breakdown.Status != "mechanic_dispatched" ||
		got.Breakdown.AssignedTo == nil || *got.Breakdown.AssignedTo != "LV-02" {
		t.Errorf("answer = %+v", got)
	}
	// the note is the one the breakdown flow wrote (the typed note is not used), as in the old code
	if n := got.Activity[len(got.Activity)-1]; n.Action != "assigned" || n.Note == nil || *n.Note != "Mekanik LV-02 ditugaskan" {
		t.Errorf("activity = %+v", got.Activity)
	}
	e.events(t, 3) // breakdown_updated on ui:events and ui:unit, alert_updated (no cmd:sim: the breakdown has no position)

	if _, err = e.act(t, al, alert.ActionAssign, alert.ActionInput{Assignee: ptr("Tim A")}); err == nil || !isCode(err, apperr.CodeBadRequest) {
		t.Errorf("assign to a team = %v, want BAD_REQUEST", err)
	}
	if _, err = e.pool.Exec(t.Context(), `UPDATE breakdown SET status = 'in_repair' WHERE id = $1`, bd); err != nil {
		t.Fatal(err)
	}
	if _, err = e.act(t, al, alert.ActionAssign, alert.ActionInput{Assignee: ptr("Tim Workshop")}); err == nil || !isCode(err, apperr.CodeConflict) {
		t.Errorf("assign during the repair = %v, want CONFLICT", err)
	}
	e.events(t, 0)
}

// resolve of an alert whose breakdown is being repaired resolves the breakdown: the tablet sessions of the unit end first,
// the worker is told (the row is closed by the worker), and the alert stays open until then.
func TestAlertResolveThroughBreakdown(t *testing.T) {
	e := newFlowEnv(t)
	bd, al := e.seed(t, "in_repair", "")
	got, err := e.act(t, al, alert.ActionResolve, alert.ActionInput{Note: ptr("selesai")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "open" || e.row(t, "alert", al) != "open" || e.row(t, "breakdown", bd) != "in_repair" {
		t.Errorf("the rows changed: alert %s breakdown %s answer %s", e.row(t, "alert", al), e.row(t, "breakdown", bd), got.Status)
	}
	if !slices.Equal(e.ended, []string{flowUnit + ":" + flowUser}) {
		t.Errorf("ended sessions = %v", e.ended)
	}
	if got := e.events(t, 1); got[0] != "cmd:sim repair" {
		t.Errorf("events = %q", got)
	}
	msgs, err := e.rdb.XRange(t.Context(), realtime.StreamOps, "-", "+").Result()
	if err != nil || len(msgs) != 1 || !strings.Contains(fmt.Sprint(msgs[0].Values[realtime.StreamDataField]), `"type":"breakdown_updated"`) {
		t.Errorf("evt:ops = %v, %v", msgs, err)
	}
}

func isCode(err error, code apperr.Code) bool {
	var ae *apperr.Error
	return errors.As(err, &ae) && ae.Code == code
}
