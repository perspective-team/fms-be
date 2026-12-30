package breakdown

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// The tests of the old breakdown-category, -eta, -hm and -race tests (M:breakdowns/*.test.ts), on a real database with the
// clock pinned at simNow (2026-12-05T02:00:00Z, 10.00 WITA), plus the stage flow, the resolve path and the suggestion.

const (
	unitC      = "DT-103"
	unitD      = "DT-107"
	actorDisp  = "dispatcher"
	actorMaint = "maintenance"
	statusIn   = "in_repair"
)

// endCall is one call of the injected EndSessionsAfterRepair.
type endCall struct {
	UnitID string
	At     time.Time
	Actor  string
}

// boardEnv is apiEnv with the rows the board needs, a fake EndSessionsAfterRepair and a feed of everything published on
// ui:events, ui:unit:* and cmd:sim.
type boardEnv struct {
	apiEnv
	feed *feed

	mu    sync.Mutex
	ended []endCall
	// endHook runs inside the fake before it returns (the order check and the error of the tests).
	endHook func() error
}

func newBoardEnv(t *testing.T) *boardEnv {
	t.Helper()
	base := newAPIEnv(t)
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitC + `', 'M1', 'dump_truck'), ('` + unitD + `', 'M1', 'dump_truck')`,
		`INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin'), ('B02', 'Transmisi'), ('B03', 'Hidrolik'), ('B09', 'Lainnya')`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('` + actorDisp + `', 'Dewi', 'dispatcher', 'x'),
		   ('` + actorMaint + `', 'Made', 'maintenance', 'x'), ('safety', 'Sari', 'safety', 'x')`,
	} {
		if _, err := base.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	live := realtime.KeyLiveUnit("LV-02")
	base.rdb.Del(ctx, live)
	t.Cleanup(func() { base.rdb.Del(context.WithoutCancel(ctx), live) })
	e := &boardEnv{apiEnv: base, feed: subscribe(t, base.rdb)}
	e.svc = NewService(base.pool, base.rdb, WithEndSessions(func(_ context.Context, unitID string, at time.Time, actor string) (bool, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.ended = append(e.ended, endCall{unitID, at, actor})
		if e.endHook != nil {
			return false, e.endHook()
		}
		return true, nil
	}))
	return e
}

// feed collects what is published on the UI and simulator channels, in order, as "<channel> <payload>".
type feed struct{ ch <-chan *redis.Message }

func subscribe(t *testing.T, rdb *redis.Client) *feed {
	t.Helper()
	ps := rdb.PSubscribe(t.Context(), "ui:*", realtime.ChannelSimCommand)
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(t.Context()); err != nil { // the subscribe confirmation
		t.Fatal(err)
	}
	return &feed{ch: ps.Channel()}
}

// take waits for n messages, then checks that nothing else arrives.
func (f *feed) take(t *testing.T, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	for len(out) < n {
		select {
		case m := <-f.ch:
			out = append(out, m.Channel+" "+m.Payload)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d of %d published messages: %q", len(out), n, out)
		}
	}
	select {
	case m := <-f.ch:
		t.Fatalf("unexpected message %s %s after %q", m.Channel, m.Payload, out)
	case <-time.After(200 * time.Millisecond):
	}
	return out
}

func (e *boardEnv) seed(t *testing.T, unit, category, status string, extra ...string) int64 {
	t.Helper()
	cols, vals := "", ""
	for _, kv := range extra { // "column=expression"
		k, v, _ := strings.Cut(kv, "=")
		cols += ", " + k
		vals += ", " + v
	}
	var id int64
	q := fmt.Sprintf(`INSERT INTO breakdown (unit_id, category_code, source, status, reported_at%s)
	  VALUES ($1, $2, 'dispatcher', $3, '2026-12-05T01:00:00Z'%s) RETURNING id`, cols, vals)
	if err := e.pool.QueryRow(t.Context(), q, unit, category, status).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *boardEnv) alertFor(t *testing.T, unit string, id int64) int64 {
	t.Helper()
	var alertID int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO alert (type, severity, unit_id, ref_table, ref_id, title, target_roles, created_at)
	  VALUES ('breakdown', 'critical', $1, 'breakdown', $2, 'T', '{dispatcher}', '2026-12-05T01:00:00Z') RETURNING id`, unit, id).Scan(&alertID)
	if err != nil {
		t.Fatal(err)
	}
	return alertID
}

func (e *boardEnv) must(t *testing.T, id int64, in UpdateInput, actor string) BreakdownUpdateResultDTO {
	t.Helper()
	r, err := e.svc.Update(t.Context(), id, in, actor)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *boardEnv) get(t *testing.T, id int64) BreakdownDTO {
	t.Helper()
	b, err := e.svc.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := jsjson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantMessage(t *testing.T, err error, code apperr.Code, msg string) {
	t.Helper()
	if ae := appErr(t, err, code); ae.Message != msg {
		t.Errorf("message = %q, want %q", ae.Message, msg)
	}
}

func uiEvent(typ, unit string, data string) []string {
	ev := `{"type":"` + typ + `","data":` + data + `}`
	return []string{"ui:events " + ev, "ui:unit:" + unit + " " + ev}
}

func kindEvent(id int64, unit, kind string) []string {
	return uiEvent("breakdown_updated", unit, fmt.Sprintf(`{"id":%d,"unitId":"%s","kind":"%s"}`, id, unit, kind))
}

// breakdown-category.test.ts: B09 from the tablet is replaced by the real category, also after the repair; an unknown
// code is refused; the board hears of it through an event without `status`.
func TestSetCategory(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitC, "B09", statusIn, "hm_at_report=10884.3", "engine_seconds=480")

	r := e.must(t, id, UpdateInput{Action: ActionSetCategory, CategoryCode: "B03"}, actorDisp)
	if got, want := jsonOf(t, r), fmt.Sprintf(`{"id":%d,"status":"in_repair","categoryCode":"B03"}`, id); got != want {
		t.Errorf("result %s, want %s", got, want)
	}
	b := e.get(t, id)
	if b.CategoryCode != "B03" || b.Status != statusIn || b.HMAtReport == nil || float64(*b.HMAtReport) != 10884.3 ||
		b.EngineSeconds == nil || *b.EngineSeconds != 480 {
		t.Errorf("row = %s %s hm %v engine %v", b.CategoryCode, b.Status, b.HMAtReport, b.EngineSeconds)
	}
	if got := e.feed.take(t, 2); !reflect.DeepEqual(got, kindEvent(id, unitC, "category")) {
		t.Errorf("published %q", got)
	}

	done := e.seed(t, unitD, "B01", statusResolved, "resolved_at='2026-12-05T01:30:00Z'")
	e.must(t, done, UpdateInput{Action: ActionSetCategory, CategoryCode: "B02"}, actorDisp)
	e.feed.take(t, 2)
	_, err := e.svc.Update(t.Context(), done, UpdateInput{Action: ActionSetCategory, CategoryCode: "B99"}, actorDisp)
	wantMessage(t, err, apperr.CodeBadRequest, "Kategori breakdown tidak dikenal.")
	if c := e.get(t, done).CategoryCode; c != "B02" {
		t.Errorf("category after the refused change = %s, want B02", c)
	}
	e.feed.take(t, 0)
}

// breakdown-eta.test.ts: saved with the name of the editor and an audit row (old and new), the stage does not change,
// the other boards are told without `status`; a time that has passed or is more than 7 days away is refused.
func TestSetETA(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitC, "B01", statusIn)
	eta := time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC)

	r := e.must(t, id, UpdateInput{Action: ActionSetETA, ETAAt: eta}, actorDisp)
	if got, want := jsonOf(t, r), fmt.Sprintf(`{"id":%d,"status":"in_repair","readyEtaAt":"2026-12-05T03:30:00.000Z"}`, id); got != want {
		t.Errorf("result %s, want %s", got, want)
	}
	b := e.get(t, id)
	if b.ReadyEtaAt == nil || !time.Time(*b.ReadyEtaAt).Equal(eta) || b.ReadyEtaByName == nil || *b.ReadyEtaByName != "Dewi" || b.Status != statusIn {
		t.Errorf("row = eta %v by %v status %s", b.ReadyEtaAt, b.ReadyEtaByName, b.Status)
	}
	if got := e.feed.take(t, 2); !reflect.DeepEqual(got, kindEvent(id, unitC, "eta")) {
		t.Errorf("published %q", got)
	}
	e.auditIs(t, "breakdown.eta", id, actorDisp, `{"from":null,"to":"2026-12-05T03:30:00.000Z"}`)

	// a second estimate keeps the first one in the audit row
	e.must(t, id, UpdateInput{Action: ActionSetETA, ETAAt: eta.Add(time.Hour)}, actorMaint)
	e.feed.take(t, 2)
	e.auditIs(t, "breakdown.eta", id, actorMaint, `{"from":"2026-12-05T03:30:00.000Z","to":"2026-12-05T04:30:00.000Z"}`)
}

func TestSetETARejected(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitC, "B01", statusIn)
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC) // simNow
	for _, c := range []struct {
		name string
		eta  time.Time
		want string
	}{
		{"an hour ago", now.Add(-time.Hour), "Estimasi ready harus setelah jam sekarang. Pilih jam lain."},
		{"exactly now", now, "Estimasi ready harus setelah jam sekarang. Pilih jam lain."},
		{"7 days and 1 ms", now.Add(7*24*time.Hour + time.Millisecond), "Estimasi ready paling lama 7 hari dari sekarang."},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := e.svc.Update(t.Context(), id, UpdateInput{Action: ActionSetETA, ETAAt: c.eta}, actorDisp)
			wantMessage(t, err, apperr.CodeBadRequest, c.want)
		})
	}
	if b := e.get(t, id); b.ReadyEtaAt != nil {
		t.Errorf("estimate saved by a refused call: %v", b.ReadyEtaAt)
	}
	e.feed.take(t, 0)
	// 7 days exactly is allowed, 1 ms after now too
	e.must(t, id, UpdateInput{Action: ActionSetETA, ETAAt: now.Add(7 * 24 * time.Hour)}, actorDisp)
	e.must(t, id, UpdateInput{Action: ActionSetETA, ETAAt: now.Add(time.Millisecond)}, actorDisp)
	e.feed.take(t, 4)
	// resolved breakdowns take no estimate (the check before it)
	done := e.seed(t, unitD, "B01", statusResolved)
	_, err := e.svc.Update(t.Context(), done, UpdateInput{Action: ActionSetETA, ETAAt: now.Add(time.Hour)}, actorDisp)
	wantMessage(t, err, apperr.CodeConflict, "Breakdown ini sudah selesai.")
}

func (e *boardEnv) auditIs(t *testing.T, action string, id int64, actor, data string) {
	t.Helper()
	var gotActor string
	var raw json.RawMessage
	err := e.pool.QueryRow(t.Context(), `SELECT actor, data FROM audit_log WHERE action = $1 AND entity = 'breakdown' AND entity_id = $2 ORDER BY id DESC LIMIT 1`,
		action, fmt.Sprint(id)).Scan(&gotActor, &raw)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(data), &want); err != nil {
		t.Fatal(err)
	}
	if gotActor != actor || !reflect.DeepEqual(got, want) {
		t.Errorf("audit %s = %s %s, want %s %s", action, gotActor, raw, actor, data)
	}
}

func f64(v float64) *float64 { return &v }

// hmIs checks the stored HM values (nil: NULL) and the source.
func hmIs(t *testing.T, b BreakdownDTO, report, resolve *float64, source string) {
	t.Helper()
	same := func(got *jsjson.Num, want *float64) bool {
		return (got == nil) == (want == nil) && (got == nil || float64(*got) == *want)
	}
	if !same(b.HMAtReport, report) || !same(b.HMAtResolve, resolve) || b.HMSource != source {
		t.Errorf("hm = %v %v %s, want %v %v %s", b.HMAtReport, b.HMAtResolve, b.HMSource, report, resolve, source)
	}
}

// breakdown-hm.test.ts: report HM filled by hand: stored, source manual, audit with the old and new values, the board is told.
func TestSetHMReport(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitC, "B01", statusIn)
	if b := e.get(t, id); b.HMSource != "auto" {
		t.Fatalf("hmSource = %s, want auto", b.HMSource)
	}
	r := e.must(t, id, UpdateInput{Action: ActionSetHM, HMAtReport: f64(15780.2)}, actorDisp)
	if got, want := jsonOf(t, r), fmt.Sprintf(`{"id":%d,"status":"in_repair","hmAtReport":15780.2,"hmAtResolve":null,"hmSource":"manual"}`, id); got != want {
		t.Errorf("result %s, want %s", got, want)
	}
	b := e.get(t, id)
	hmIs(t, b, f64(15780.2), nil, "manual")
	if b.Status != statusIn {
		t.Errorf("status = %s", b.Status)
	}
	e.auditIs(t, "breakdown.hm", id, actorDisp,
		`{"from":{"hmAtReport":null,"hmAtResolve":null},"to":{"hmAtReport":15780.2,"hmAtResolve":null}}`)
	if got := e.feed.take(t, 2); !reflect.DeepEqual(got, kindEvent(id, unitC, "hm")) {
		t.Errorf("published %q", got)
	}
}

// The resolve HM before the breakdown is resolved: refused, the source stays.
func TestSetHMResolveTooEarly(t *testing.T) {
	e := newBoardEnv(t)
	open := e.seed(t, unitD, "B01", statusIn, "hm_at_report=100")
	_, err := e.svc.Update(t.Context(), open, UpdateInput{Action: ActionSetHM, HMAtReport: f64(100), HMAtResolve: OptNum{Set: true, Val: f64(101)}}, actorDisp)
	wantMessage(t, err, apperr.CodeBadRequest, "HM selesai bisa diisi setelah breakdown diselesaikan.")
	if s := e.get(t, open).HMSource; s != "auto" {
		t.Errorf("hmSource after the refused call = %s", s)
	}
	e.feed.take(t, 0)
}

// Correction after the repair: the resolve HM can change, below the report HM is refused (also when it is not sent), and
// null clears it; the result shows what was sent, not the rounded column (15780.25 is stored as 15780.3).
func TestSetHMCorrection(t *testing.T) {
	e := newBoardEnv(t)
	done := e.seed(t, unitD, "B01", statusResolved, "resolved_at='2026-12-05T01:30:00Z'", "hm_at_report=100", "hm_at_resolve=101.5")
	e.must(t, done, UpdateInput{Action: ActionSetHM, HMAtReport: f64(100.2), HMAtResolve: OptNum{Set: true, Val: f64(102)}}, actorDisp)
	e.feed.take(t, 2)
	hmIs(t, e.get(t, done), f64(100.2), f64(102), "manual")
	low := "HM selesai tidak boleh lebih kecil dari HM lapor. Periksa lagi angkanya."
	_, err := e.svc.Update(t.Context(), done, UpdateInput{Action: ActionSetHM, HMAtReport: f64(103), HMAtResolve: OptNum{Set: true, Val: f64(102)}}, actorDisp)
	wantMessage(t, err, apperr.CodeBadRequest, low)
	_, err = e.svc.Update(t.Context(), done, UpdateInput{Action: ActionSetHM, HMAtReport: f64(103)}, actorDisp)
	wantMessage(t, err, apperr.CodeBadRequest, low) // the old 102 is checked too
	r := e.must(t, done, UpdateInput{Action: ActionSetHM, HMAtReport: f64(15780.25), HMAtResolve: OptNum{Set: true}}, actorDisp)
	if got, want := jsonOf(t, r), fmt.Sprintf(`{"id":%d,"status":"resolved","hmAtReport":15780.25,"hmAtResolve":null,"hmSource":"manual"}`, done); got != want {
		t.Errorf("result %s, want %s", got, want)
	}
	hmIs(t, e.get(t, done), f64(15780.3), nil, "manual")
	e.feed.take(t, 2)
}

// breakdown-race.test.ts: two screens move the same breakdown, the first wins and the loser gets a 409 before any
// simulator command goes out.
func TestStageRace(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitD, "B01", "acknowledged", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	// Hold the row lock until both updates have read the row and wait on their write: without this one update could finish
	// before the other reads, and both would be allowed (a replacement).
	lock, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := lock.Exec(t.Context(), `SELECT id FROM breakdown WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, who := range []struct{ assignee, actor string }{{"LV-01", actorMaint}, {"LV-02", actorDisp}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.svc.Update(t.Context(), id, UpdateInput{Action: ActionDispatch, Assignee: who.assignee}, who.actor)
		}()
	}
	admin := migratetest.Admin(t, e.pool) // a site account does not see what other connections run
	waiting := func() int {
		var n int
		err := admin.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
		  WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%UPDATE breakdown SET%'`).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for deadline := time.Now().Add(10 * time.Second); waiting() < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the two updates never waited on the row lock")
		}
	}
	if err := lock.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	var lost error
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
		} else {
			lost = err
		}
	}
	if wins != 1 {
		t.Fatalf("errors = %v, want one winner", errs)
	}
	wantMessage(t, lost, apperr.CodeConflict, "Breakdown ini baru saja diubah. Muat ulang papan untuk melihat status terbaru.")
	b := e.get(t, id)
	msgs := e.feed.take(t, 3) // the winner's go_to, then breakdown_updated on both channels
	if want := fmt.Sprintf(`cmd:sim {"cmd":"go_to","unitId":"%s","lon":117.1,"lat":-0.5,"breakdownId":%d,"onArrive":"standby"}`, *b.AssignedTo, id); msgs[0] != want {
		t.Errorf("first message %s, want %s", msgs[0], want)
	}
}

// The stale screen of the old race test: the stage and mechanic the caller read are part of the WHERE, so a row that
// changed since is not written (the old test changed assigned_to between the read and the write of one update).
func TestSetStatusStale(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitD, "B01", "mechanic_dispatched", "assigned_to='LV-01'")
	lv1 := "LV-01"
	if _, err := e.pool.Exec(t.Context(), `UPDATE breakdown SET assigned_to = 'LV-02' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	ok, err := setStatus(t.Context(), e.pool, statusWrite{
		ID: id, Status: statusIn, At: at, AcknowledgedBy: actorDisp, ExpectStatus: "mechanic_dispatched", ExpectAssignedTo: &lv1,
	})
	if err != nil || ok {
		t.Fatalf("setStatus on a stale read = %v, %v; want false", ok, err)
	}
	if s := e.get(t, id).Status; s != "mechanic_dispatched" {
		t.Errorf("status = %s, want it untouched", s)
	}
	lv2 := "LV-02"
	if ok, err = setStatus(t.Context(), e.pool, statusWrite{
		ID: id, Status: statusIn, At: at, AcknowledgedBy: actorDisp, ExpectStatus: "mechanic_dispatched", ExpectAssignedTo: &lv2,
	}); err != nil || !ok {
		t.Fatalf("setStatus on the current row = %v, %v; want true", ok, err)
	}
	// a NULL mechanic is expected as NULL (IS NOT DISTINCT FROM)
	fresh := e.seed(t, unitC, "B01", "acknowledged")
	if ok, err = setStatus(t.Context(), e.pool, statusWrite{ID: fresh, Status: "mechanic_dispatched", At: at, AcknowledgedBy: actorDisp, ExpectStatus: "acknowledged"}); err != nil || !ok {
		t.Fatalf("setStatus with a null mechanic = %v, %v; want true", ok, err)
	}
}

// Every stage with the alert of the breakdown, the simulator commands, the replaced mechanic and the 409 rules.
func TestStageFlow(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitD, "B01", "reported", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	alertID := e.alertFor(t, unitD, id)
	stage := func(status string) []string {
		return uiEvent("breakdown_updated", unitD, fmt.Sprintf(`{"id":%d,"unitId":"%s","status":"%s"}`, id, unitD, status))
	}
	alertEvent := func(t *testing.T, msg, status string) {
		t.Helper()
		prefix := fmt.Sprintf(`ui:events {"type":"alert_updated","data":{"id":%d,"type":"breakdown","severity":"critical","unitId":"%s","title":"T","message":null,"locationLabel":null,"status":"%s","createdAt":"2026-12-05T01:00:00.000Z","targetRoles":["dispatcher"],"lat":null,"lon":null}}`, alertID, unitD, status)
		if msg != prefix {
			t.Errorf("alert event\n got %s\nwant %s", msg, prefix)
		}
	}

	// 1. accepted: breakdown and alert move, no simulator command
	r := e.must(t, id, UpdateInput{Action: ActionAcknowledge}, actorDisp)
	if r.Status != "acknowledged" || r.ID != id {
		t.Errorf("acknowledge = %+v", r)
	}
	got := e.feed.take(t, 3)
	if !reflect.DeepEqual(got[:2], stage("acknowledged")) {
		t.Errorf("published %q", got)
	}
	alertEvent(t, got[2], "acknowledged")
	b := e.get(t, id)
	if b.Status != "acknowledged" || b.AcknowledgedAt == nil || !time.Time(*b.AcknowledgedAt).Equal(time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)) {
		t.Errorf("row = %s ack %v", b.Status, b.AcknowledgedAt)
	}
	e.activityIs(t, alertID, []act{{actorDisp, "acknowledged", ""}})

	// 2. a mechanic is sent: the vehicle drives to the breakdown
	e.must(t, id, UpdateInput{Action: ActionDispatch, Assignee: "LV-02"}, actorDisp)
	got = e.feed.take(t, 4)
	if want := fmt.Sprintf(`cmd:sim {"cmd":"go_to","unitId":"LV-02","lon":117.1,"lat":-0.5,"breakdownId":%d,"onArrive":"standby"}`, id); got[0] != want {
		t.Errorf("sim command %s, want %s", got[0], want)
	}
	if !reflect.DeepEqual(got[1:3], stage("mechanic_dispatched")) {
		t.Errorf("published %q", got)
	}
	alertEvent(t, got[3], "in_progress")
	if b = e.get(t, id); b.AssignedTo == nil || *b.AssignedTo != "LV-02" || b.MechanicDispatchedAt == nil {
		t.Errorf("row = assigned %v dispatched %v", b.AssignedTo, b.MechanicDispatchedAt)
	}
	e.activityIs(t, alertID, []act{{actorDisp, "acknowledged", ""}, {actorDisp, "assigned", "Mekanik LV-02 ditugaskan"}})

	// the same mechanic again: refused, nothing written or published
	_, err := e.svc.Update(t.Context(), id, UpdateInput{Action: ActionDispatch, Assignee: "LV-02"}, actorDisp)
	wantMessage(t, err, apperr.CodeConflict, "LV-02 sudah ditugaskan ke breakdown ini. Pilih mekanik lain.")
	e.feed.take(t, 0)

	// 3. replaced while on the way: the new one goes out, the old one goes back to the workshop
	e.must(t, id, UpdateInput{Action: ActionDispatch, Assignee: "LV-01"}, actorMaint)
	got = e.feed.take(t, 5)
	if want := fmt.Sprintf(`cmd:sim {"cmd":"go_to","unitId":"LV-01","lon":117.1,"lat":-0.5,"breakdownId":%d,"onArrive":"standby"}`, id); got[0] != want {
		t.Errorf("sim command %s, want %s", got[0], want)
	}
	if want := `cmd:sim {"cmd":"go_to","unitId":"LV-02","nodeId":"WS","onArrive":"standby"}`; got[1] != want {
		t.Errorf("sim command %s, want %s", got[1], want)
	}
	alertEvent(t, got[4], "in_progress")
	e.activityIs(t, alertID, []act{
		{actorDisp, "acknowledged", ""},
		{actorDisp, "assigned", "Mekanik LV-02 ditugaskan"},
		{actorMaint, "assigned", "Mekanik diganti dari LV-02 ke LV-01"},
	})
}

// The 409 and 404 rules of the stages: a step back, the mechanic during the repair, a resolved breakdown, an unknown id.
func TestStageRefusals(t *testing.T) {
	e := newBoardEnv(t)
	ctx := t.Context()
	id := e.seed(t, unitD, "B01", "mechanic_dispatched", "assigned_to='LV-01'")
	_, err := e.svc.Update(ctx, id, UpdateInput{Action: ActionAcknowledge}, actorDisp)
	wantMessage(t, err, apperr.CodeConflict, "Tahap ini sudah lewat. Muat ulang papan untuk melihat status terbaru.")

	// the repair starts: the alert-less breakdown moves, the board is told
	e.must(t, id, UpdateInput{Action: ActionStartRepair}, actorMaint)
	if got := e.feed.take(t, 2); !reflect.DeepEqual(got, uiEvent("breakdown_updated", unitD,
		fmt.Sprintf(`{"id":%d,"unitId":"%s","status":"in_repair"}`, id, unitD))) {
		t.Errorf("published %q", got)
	}
	if b := e.get(t, id); b.Status != statusIn || b.MechanicArrivedAt == nil {
		t.Errorf("row = %s arrived %v", b.Status, b.MechanicArrivedAt)
	}
	// the mechanic cannot be replaced during the repair
	_, err = e.svc.Update(ctx, id, UpdateInput{Action: ActionDispatch, Assignee: "LV-03"}, actorDisp)
	wantMessage(t, err, apperr.CodeConflict, "LV-01 sudah mulai memperbaiki DT-107. Mekanik tidak bisa diganti selama perbaikan berjalan.")
	e.feed.take(t, 0)

	// a resolved breakdown takes no stage; an unknown id is a 404 in both languages
	if _, err = e.pool.Exec(ctx, `UPDATE breakdown SET status = 'resolved', resolved_at = now() WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Update(ctx, id, UpdateInput{Action: ActionAcknowledge}, actorDisp)
	wantMessage(t, err, apperr.CodeConflict, "Breakdown ini sudah selesai.")
	_, err = e.svc.Update(ctx, 987654, UpdateInput{Action: ActionAcknowledge}, actorDisp)
	wantMessage(t, err, apperr.CodeNotFound, "Breakdown tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	_, err = e.svc.Update(i18n.WithLocale(ctx, i18n.LocaleEN), 987654, UpdateInput{Action: ActionAcknowledge}, actorDisp)
	wantMessage(t, err, apperr.CodeNotFound, "Breakdown not found. Reload the page, then try again.")
}

type act struct{ actor, action, note string }

func (e *boardEnv) activityIs(t *testing.T, alertID int64, want []act) {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT coalesce(actor, ''), action, coalesce(note, '') FROM alert_activity WHERE alert_id = $1 AND action <> 'created' ORDER BY id`, alertID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []act
	for rows.Next() {
		var a act
		if err := rows.Scan(&a.actor, &a.action, &a.note); err != nil {
			t.Fatal(err)
		}
		got = append(got, a)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("alert activity = %+v, want %+v", got, want)
	}
}

// A mechanic that is not a light vehicle gets no simulator command; a breakdown without a position neither; no alert
// means no alert event.
func TestDispatchWithoutSimCommand(t *testing.T) {
	e := newBoardEnv(t)
	noPos := e.seed(t, unitC, "B01", "acknowledged")
	e.must(t, noPos, UpdateInput{Action: ActionDispatch, Assignee: "LV-03"}, actorDisp) // LV, but nowhere to send it
	e.feed.take(t, 2)
	withPos := e.seed(t, unitD, "B01", "acknowledged", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	e.must(t, withPos, UpdateInput{Action: ActionDispatch, Assignee: "Tim Mekanik A"}, actorDisp) // a team, not a vehicle
	e.feed.take(t, 2)
	e.must(t, withPos, UpdateInput{Action: ActionDispatch, Assignee: "LV-3"}, actorDisp) // not LV-nn: replaced, no command
	e.feed.take(t, 2)
}

// The resolve path: the unit's tablet sessions end first (before the event, the worker reads the session status), then
// breakdown_updated resolved, the repair command and the old mechanic back to the workshop. The row itself is closed by
// the worker, not here.
func TestResolveEndsTabletSessions(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitD, "B01", statusIn, "assigned_to='LV-02'")
	e.endHook = func() error {
		if n := e.rdb.XLen(context.WithoutCancel(t.Context()), realtime.StreamOps).Val(); n != 0 {
			t.Errorf("evt:ops had %d entries when the sessions were ended, want 0", n)
		}
		return nil
	}

	r := e.must(t, id, UpdateInput{Action: ActionResolve}, actorMaint)
	if got, want := jsonOf(t, r), fmt.Sprintf(`{"id":%d,"status":"resolved"}`, id); got != want {
		t.Errorf("result %s, want %s", got, want)
	}
	want := []endCall{{unitD, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC), actorMaint}}
	if !reflect.DeepEqual(e.ended, want) {
		t.Errorf("EndSessionsAfterRepair calls = %+v, want exactly %+v", e.ended, want)
	}
	if got, w := opsData(t, e.rdb), fmt.Sprintf(`{"ts":"2026-12-05T02:00:00.000Z","actor":"maintenance","type":"breakdown_updated","unitId":"DT-107","breakdownId":%d,"status":"resolved"}`, id); len(got) != 1 || got[0] != w {
		t.Errorf("evt:ops = %v, want [%s]", got, w)
	}
	if got, w := e.feed.take(t, 2), []string{`cmd:sim {"cmd":"repair","unitId":"DT-107"}`, `cmd:sim {"cmd":"go_to","unitId":"LV-02","nodeId":"WS","onArrive":"standby"}`}; !reflect.DeepEqual(got, w) {
		t.Errorf("cmd:sim = %q, want %q", got, w)
	}
	if b := e.get(t, id); b.Status != statusIn || b.ResolvedAt != nil {
		t.Errorf("row = %s resolved %v, want it left to the worker", b.Status, b.ResolvedAt)
	}

	// no light vehicle assigned: no go_to
	other := e.seed(t, unitC, "B01", "acknowledged", "assigned_to='Tim A'")
	e.ended, e.endHook = nil, nil
	e.must(t, other, UpdateInput{Action: ActionResolve}, actorMaint)
	if got := e.feed.take(t, 1); got[0] != `cmd:sim {"cmd":"repair","unitId":"DT-103"}` {
		t.Errorf("cmd:sim = %q", got)
	}
	if len(e.ended) != 1 {
		t.Errorf("EndSessionsAfterRepair called %d times, want 1", len(e.ended))
	}
}

// A failing EndSessionsAfterRepair stops the resolve: no event and no command (the old await threw before them).
func TestResolveStopsWhenSessionsFail(t *testing.T) {
	e := newBoardEnv(t)
	id := e.seed(t, unitD, "B01", statusIn)
	e.endHook = func() error { return fmt.Errorf("boom") }
	if _, err := e.svc.Update(t.Context(), id, UpdateInput{Action: ActionResolve}, actorMaint); err == nil {
		t.Fatal("want the error of the sessions")
	}
	if got := opsData(t, e.rdb); len(got) != 0 {
		t.Errorf("evt:ops = %v, want none", got)
	}
	e.feed.take(t, 0)
	// a service without the injected function refuses instead of panicking
	bare := NewService(e.pool, e.rdb)
	if _, err := bare.Update(t.Context(), id, UpdateInput{Action: ActionResolve}, actorMaint); err == nil {
		t.Error("want an error without WithEndSessions")
	}
}

// mechanicSuggestion: LV-02 and its distance in metres; null data without a position.
func TestSuggestion(t *testing.T) {
	e := newBoardEnv(t)
	ctx := t.Context()
	id := e.seed(t, unitD, "B01", "reported", "geom=ST_SetSRID(ST_MakePoint(117.1, -0.5), 4326)")
	check := func(id int64, want string) {
		t.Helper()
		s, err := e.svc.Suggestion(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonOf(t, s); got != want {
			t.Errorf("suggestion %s, want %s", got, want)
		}
	}
	check(id, `{"assignee":"LV-02","distanceM":null}`) // LV-02 has no live position
	e.setLive(t, "LV-02", `{"lon":117.2,"lat":-0.5,"loc":"x","hm":1}`)
	check(id, `{"assignee":"LV-02","distanceM":11132}`) // 0.1 degree of longitude
	e.setLive(t, "LV-02", `{"lon":117.1,"lat":-0.4,"loc":"x","hm":1}`)
	check(id, `{"assignee":"LV-02","distanceM":11057}`) // 0.1 degree of latitude, 11057.4 rounded
	e.setLive(t, "LV-02", `{"lat":-0.4}`)
	check(id, `{"assignee":"LV-02","distanceM":null}`) // no lon: undefined arithmetic, NaN, null
	// no breakdown, or none with a position: data is null, not a 404
	check(987654, `null`)
	check(e.seed(t, unitC, "B01", "reported"), `null`)
}

func TestBoard(t *testing.T) {
	e := newBoardEnv(t)
	ctx := t.Context()
	empty, err := e.svc.Board(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonOf(t, empty); !strings.HasPrefix(got, `{"items":[],"categories":[{"code":"B01","name":"Mesin","icon":null},`) ||
		!strings.HasSuffix(got, `"now":"2026-12-05T02:00:00.000Z"}`) {
		t.Errorf("empty board = %s", got)
	}

	// open, resolved 23 h ago (listed) and 25 h ago (gone), newest report first
	oldest := e.seed(t, unitC, "B01", statusResolved, "resolved_at='2026-12-04T01:00:00Z'") // 25 h before simNow
	recent := e.seed(t, unitD, "B02", statusResolved, "resolved_at='2026-12-04T03:00:00Z'") // 23 h before simNow
	open := e.seed(t, "DT-102", "B03", "acknowledged")
	if _, err := e.pool.Exec(ctx, `UPDATE breakdown SET reported_at = '2026-12-05T01:30:00Z' WHERE id = $1`, open); err != nil {
		t.Fatal(err)
	}
	items, err := e.svc.List(ctx, ListFilter{Since: time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, b := range items {
		ids = append(ids, b.ID)
	}
	if want := []int64{open, recent}; !reflect.DeepEqual(ids, want) {
		t.Errorf("ids = %v, want %v (not %d)", ids, want, oldest)
	}
	board, err := e.svc.Board(ctx)
	if err != nil || len(board.Items) != 2 || len(board.Categories) != 5 { // B01 B02 B03 B09 + categoryOK of newPool
		t.Fatalf("board = %d items, %d categories, %v", len(board.Items), len(board.Categories), err)
	}
}

func TestBoardTypesCheck(t *testing.T) {
	for _, v := range []any{
		BreakdownBoardDTO{}, BreakdownUpdateResultDTO{}, BreakdownSuggestionDTO{}, uiStage{}, uiKind{}, simGoToNode{}, simGoToPoint{}, simRepairCmd{}, etaAudit{}, hmAudit{},
	} {
		jsjson.CheckType(t, reflect.TypeOf(v))
	}
}
