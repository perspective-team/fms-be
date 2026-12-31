package tablet

// Cases ported from M:tablet/tablet-session.test.ts (touchTablet, lastSeen, sessionInfo.workStarted, closeWithSummary)
// plus the service functions Tasks 9 and 10 call.

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const day = "2020-03-02"

func at(hhmm string) time.Time { return ts(day + "T" + hhmm + ":00.000Z") }

// "touchTablet menyimpan JSON jam dinding dan jam simulasi dengan TTL 86400 detik".
func TestTouchTabletStoresWallAndSim(t *testing.T) {
	e := newEnv(t, "2020-03-02T08:00:00.000Z")
	before := time.Now().UnixMilli()
	if err := e.store.TouchTablet(t.Context(), 42); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()
	raw := e.rdb.Get(t.Context(), realtime.KeyTabletSeen(42)).Val()
	var v struct{ Wall, Sim int64 }
	if err := json.Unmarshal([]byte(raw), &v); err != nil || !strings.HasPrefix(raw, `{"wall":`) {
		t.Fatalf("value %q: %v", raw, err)
	}
	if v.Wall < before || v.Wall > after || v.Sim != at("08:00").UnixMilli() {
		t.Errorf("value %q", raw)
	}
	if d := e.rdb.TTL(t.Context(), realtime.KeyTabletSeen(42)).Val(); d != 86400*time.Second {
		t.Errorf("TTL %v", d)
	}
}

// "lastSeen mengembalikan wallMs dan sim (Date), null kalau belum ada, rusak, atau format lama".
func TestLastSeen(t *testing.T) {
	e := newEnv(t, noon)
	key := realtime.KeyTabletSeen(7)
	if s, err := e.svc.LastSeen(t.Context(), 7); err != nil || s != nil {
		t.Fatalf("missing: %v %v", s, err)
	}
	e.rdb.Set(t.Context(), key, `{"wall":1700000000000,"sim":1600000000000}`, 0)
	s, err := e.svc.LastSeen(t.Context(), 7)
	if err != nil || s == nil || s.WallMs != 1_700_000_000_000 || s.Sim == nil || s.Sim.UnixMilli() != 1_600_000_000_000 {
		t.Fatalf("got %+v %v", s, err)
	}
	for _, v := range []string{"1700000000000", "bukan angka", `{"wall":1}`} {
		e.rdb.Set(t.Context(), key, v, 0)
		if s, err := e.svc.LastSeen(t.Context(), 7); err != nil || s != nil {
			t.Errorf("%q: %+v %v", v, s, err)
		}
	}
}

// openRow is the old test's openRow: a session of OPR-1001 on DT-101 logged in at 06:00 with HM 100, and the unit
// Operating since 06:00.
func openRow(t *testing.T, e *env) opsession.OpenSession {
	t.Helper()
	exec(t, e.pool,
		`INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login)
		 VALUES ('DT-101', 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T06:00:00Z', 100)`,
		`INSERT INTO unit_state_log (unit_id, status, started_at, ended_at, source, shift_date, shift_code)
		 VALUES ('DT-101', 'operating', '2020-03-02T06:00:00Z', NULL, 'auto', '2020-03-02', 'DS')`)
	rows, err := opsession.OpenSessions(t.Context(), e.pool, opsession.Filter{UnitID: dt101})
	if err != nil || len(rows) != 1 {
		t.Fatalf("open rows %v %v", rows, err)
	}
	return rows[0]
}

// "sessionInfo.workStarted: true cuma kalau unit Operasi sejak login sesi ini".
func TestSessionInfoWorkStarted(t *testing.T) {
	e := newEnv(t, noon)
	s := openRow(t, e)
	exec(t, e.pool, `UPDATE unit_state_log SET started_at = '2020-03-02T06:01:00Z' WHERE unit_id = 'DT-101'`)
	info, err := sessionInfo(t.Context(), e.pool, s.ID)
	if err != nil || info == nil || !info.WorkStarted {
		t.Fatalf("got %+v %v, want workStarted", info, err)
	}
	for _, c := range []struct {
		started, why string
		p2h, want    bool
	}{
		{"06:00", "same second as the login: left over from the simulator", false, false},
		{"06:00", "same second, P2H sent: the demo clock is paused", true, true},
		{"05:00", "Operating of the operator before", true, false},
	} {
		exec(t, e.pool, `UPDATE unit_state_log SET started_at = '2020-03-02T`+c.started+`:00Z' WHERE unit_id = 'DT-101'`)
		if c.p2h {
			exec(t, e.pool, `UPDATE operator_session SET p2h = '{}'`)
		}
		if info, err = sessionInfo(t.Context(), e.pool, s.ID); err != nil || info.WorkStarted != c.want {
			t.Errorf("%s: %+v %v", c.why, info, err)
		}
	}
	if info, err = sessionInfo(t.Context(), e.pool, 999); err != nil || info != nil {
		t.Errorf("missing session: %+v %v", info, err)
	}
}

// "replaced dengan tablet terakhir aktif lebih awal: workSeconds sampai terakhir aktif, KEYS.tabletSeen dibaca"; the
// wall clock is far from the sim clock (Demo Panel): the sim time cuts the window.
func TestCloseWithSummaryReplacedStopsAtLastSeen(t *testing.T) {
	e := newEnv(t, noon)
	s := openRow(t, e)
	e.rdb.Set(t.Context(), realtime.KeyTabletSeen(s.ID), `{"wall":`+itoa(time.Now().UnixMilli())+`,"sim":`+itoa(at("08:00").UnixMilli())+`}`, 0)
	closed, sum, err := e.svc.CloseWithSummary(t.Context(), e.pool, CloseInput{Session: s, At: at("10:00"), Reason: opsession.ReasonReplaced})
	if err != nil || !closed {
		t.Fatalf("closed %v err %v", closed, err)
	}
	if sum.WorkSeconds != 7200 || sum.HmStart == nil || float64(*sum.HmStart) != 100 {
		t.Errorf("summary %+v", sum)
	}
}

// "shift_end mengabaikan terakhir aktif".
func TestCloseWithSummaryShiftEndIgnoresLastSeen(t *testing.T) {
	e := newEnv(t, noon)
	s := openRow(t, e)
	e.rdb.Set(t.Context(), realtime.KeyTabletSeen(s.ID), `{"wall":1,"sim":`+itoa(at("08:00").UnixMilli())+`}`, 0)
	hm, src := 104.5, "operator"
	_, sum, err := e.svc.CloseWithSummary(t.Context(), e.pool, CloseInput{Session: s, At: at("10:00"), Reason: opsession.ReasonShiftEnd, HM: &hm, HMSource: &src})
	if err != nil {
		t.Fatal(err)
	}
	if sum.WorkSeconds != 14400 || sum.HmEnd == nil || float64(*sum.HmEnd) != 104.5 {
		t.Errorf("summary %+v", sum)
	}
}

// openSessionOf: the open row of this tablet; closed (or another tablet's) is the 401 of requireTablet.
func TestOpenSessionOf(t *testing.T) {
	e := newEnv(t, noon)
	s := openRow(t, e)
	row, err := e.svc.OpenSessionOf(t.Context(), auth.TabletSession{UnitID: dt101, OperatorID: budi, SessionID: s.ID})
	if err != nil || row.ID != s.ID {
		t.Fatalf("got %+v %v", row, err)
	}
	exec(t, e.pool, `UPDATE operator_session SET logout_at = now()`)
	_, err = e.svc.OpenSessionOf(t.Context(), auth.TabletSession{UnitID: dt101, OperatorID: budi, SessionID: s.ID})
	if ae := appErr(t, err, apperr.CodeTabletLoginRequired); ae.GetStatus() != 401 {
		t.Errorf("status %d", ae.GetStatus())
	}
}

// endSessionsAfterRepair: the unit's tablet sessions close `repaired`, the unit is held without a status change (the
// worker sets S14 later), then the board and the control room; a sim session is left alone; nothing open: false and
// nothing published.
func TestEndSessionsAfterRepair(t *testing.T) {
	e := newEnv(t, noon)
	tab := e.session(t, dt101, budi, "tablet")
	sim := e.session(t, dt101, dedi, "sim")
	when := ts(noon)
	ok, err := e.svc.EndSessionsAfterRepair(t.Context(), dt101, when, "disp1")
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if e.endReason(t, tab) != "repaired" || e.endReason(t, sim) != "" {
		t.Errorf("tablet %q sim %q", e.endReason(t, tab), e.endReason(t, sim))
	}
	e.lines(t, concat([]string{opsSession(noon, "disp1", dt101, "", 0, true), simTablet(dt101, false)},
		assignmentChanged(dt101), []string{operatorChanged(noon, dt101, "", "", 0)})...)

	e.rec.Reset()
	if ok, err := e.svc.EndSessionsAfterRepair(t.Context(), dt101, when, "disp1"); err != nil || ok {
		t.Fatalf("second call: %v %v", ok, err)
	}
	e.lines(t)
}

func TestLive(t *testing.T) {
	e := newEnv(t, noon)
	e.rdb.Del(t.Context(), realtime.KeyLiveUnit(dt101)) // a killed earlier run may have left it
	if u, err := e.svc.Live(t.Context(), dt101); err != nil || u != nil {
		t.Fatalf("missing: %v %v", u, err)
	}
	raw := `{"id":"DT-101","st":"operating","spd":21.5,"hm":1234.5,"loc":"HR-01 KM 3,2","lon":117.5,"lat":-1.25,"x":[1]}`
	e.rdb.Set(t.Context(), realtime.KeyLiveUnit(dt101), raw, 0)
	t.Cleanup(func() { e.rdb.Del(t.Context(), realtime.KeyLiveUnit(dt101)) })
	u, err := e.svc.Live(t.Context(), dt101)
	if err != nil || string(u.Raw) != raw || u.St != "operating" || u.Spd != 21.5 || *u.HM != 1234.5 || *u.Loc != "HR-01 KM 3,2" {
		t.Fatalf("got %+v %v", u, err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
