package opsession

// Cases ported from DB:sessions.test.ts for the helpers the tablet API calls: openSessions, unitKind and
// fillMissingHmEnd. Expected values are copied from there.

import (
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/shift"
)

func ids(list []OpenSession) []int64 {
	out := make([]int64, len(list))
	for i, s := range list {
		out[i] = s.ID
	}
	return out
}

func closeAt(t *testing.T, pool *pgxpool.Pool, id int64, at time.Time, reason string) {
	t.Helper()
	exec(t, pool, `UPDATE operator_session SET logout_at = $2, end_reason = $3 WHERE id = $1`, id, at, reason)
}

func TestOpenSessionsFilters(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := t.Context()
	a := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("05:00"), hmLogin: ptr(100.0)})
	sim1 := insertSession(t, pool, sessionOpts{unit: "DT-102", operator: opr2, loginAt: at("05:00"), source: SourceSim})
	b := insertSession(t, pool, sessionOpts{unit: "DT-103", operator: opr3, loginAt: at("05:10")})
	closed := insertSession(t, pool, sessionOpts{unit: "EX-01", operator: "OPR-1001", loginAt: at("04:00")})
	closeAt(t, pool, closed, at("04:30"), "logout")

	for _, c := range []struct {
		name string
		f    Filter
		want []int64
	}{
		{"no filter: every open session by login_at, id", Filter{}, []int64{a, sim1, b}},
		{"unit", Filter{UnitID: dt}, []int64{a}},
		{"operator", Filter{OperatorID: opr3}, []int64{b}},
		{"unit or operator", Filter{UnitID: dt, OperatorID: opr3}, []int64{a, b}},
		{"unit and source", Filter{UnitID: "DT-102", Source: SourceSim}, []int64{sim1}},
		{"unit with the wrong source", Filter{UnitID: dt, Source: SourceSim}, []int64{}},
		{"source only", Filter{Source: SourceTablet}, []int64{a, b}},
		{"a closed session is not listed", Filter{UnitID: "EX-01"}, []int64{}},
	} {
		got, err := OpenSessions(ctx, pool, c.f)
		if err != nil {
			t.Fatal(err)
		}
		if g := ids(got); !slices.Equal(g, c.want) {
			t.Errorf("%s: %v, want %v", c.name, g, c.want)
		}
	}
	// the row carries the login data the callers use
	rows, err := OpenSessions(ctx, pool, Filter{UnitID: dt})
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows = %v, err %v", rows, err)
	}
	r := rows[0]
	if r.UnitID != dt || r.OperatorID != opr || r.ShiftDate != day || r.ShiftCode != "DS" ||
		r.HmLogin == nil || *r.HmLogin != 100 || !r.LoginAt.Equal(at("05:00")) || r.Source != SourceTablet {
		t.Errorf("row = %+v", r)
	}
}

func TestUnitKind(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	for unit, want := range map[string]string{
		"EX-01": KindLoader, dt: KindHauler, "DZ-01": KindSupport, "NOPE-01": KindSupport,
	} {
		got, err := UnitKind(t.Context(), pool, unit)
		if err != nil || got != want {
			t.Errorf("UnitKind(%s) = %q, %v; want %q", unit, got, err, want)
		}
	}
}

func TestLoginAt(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	id := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("05:00")})
	got, err := LoginAt(t.Context(), pool, id)
	if err != nil || got == nil || !got.Equal(at("05:00")) {
		t.Fatalf("LoginAt = %v, %v; want 05:00", got, err)
	}
	if got, err := LoginAt(t.Context(), pool, id+1); err != nil || got != nil {
		t.Errorf("LoginAt of a missing session = %v, %v; want nil", got, err)
	}
}

type fillCase struct {
	name string
	// the sessions of DT-101, oldest first; the last one is the current session (open)
	old    []sessionOpts
	reason []string // end reason per old session, "" keeps it open
	hm     float64
	// want is the index in old of the filled session, -1 for none
	want int
	// pre is an extra statement run on old[0] before the call
	pre string
}

// "operatorShiftRitase": valid cycles of one operator in one shift, whatever the unit.
func TestOperatorShiftRitase(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	cycle := func(unit, operator, date, code, dumpAt, status string) {
		t.Helper()
		exec(t, pool, `INSERT INTO cycle (unit_id, operator_id, material_code, shift_date, shift_code, load_end_at, dump_end_at,
			payload, payload_source, status) VALUES ($1, $2, 'OB', $3, $4, $5::timestamptz - interval '10 minutes', $5::timestamptz, 40, 'nominal', $6)`,
			unit, operator, date, code, dumpAt, status)
	}
	cycle(dt, opr, day, "DS", day+"T01:00:00Z", "valid")
	cycle("DT-102", opr, day, "DS", day+"T02:00:00Z", "valid")
	cycle(dt, opr, day, "DS", day+"T03:00:00Z", "suspect")
	cycle(dt, opr2, day, "DS", day+"T03:10:00Z", "valid")
	cycle(dt, opr, day, "NS", day+"T12:00:00Z", "valid")
	for _, c := range []struct {
		operator string
		code     shift.Code
		want     int32
	}{{opr, shift.DS, 2}, {opr, shift.NS, 1}, {opr2, shift.DS, 1}, {opr3, shift.DS, 0}} {
		got, err := OperatorShiftRitase(t.Context(), pool, c.operator, day, c.code)
		if err != nil || got != c.want {
			t.Errorf("%s %s = %d, %v; want %d", c.operator, c.code, got, err, c.want)
		}
	}
}

// "tabletRitase": the production day of the shift date (06.00 to 06.00 WITA), per operator and per unit; suspect trips do
// not count, corrected ones do.
func TestTabletRitase(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	n := 0
	trips := func(unit string, operator *string, date, code, status string, count int) {
		t.Helper()
		for range count {
			n++
			exec(t, pool, `INSERT INTO cycle (unit_id, operator_id, material_code, shift_date, shift_code, load_end_at, dump_end_at,
				payload, status) VALUES ($1, $2, 'OB', $3, $4, $5::timestamptz, $5::timestamptz, 30, $6)`,
				unit, operator, date, code, at("00:00").Add(time.Duration(n)*time.Minute), status)
		}
	}
	const yesterday = "2020-03-01"
	trips("DT-102", new(opr), day, "DS", "valid", 3)
	trips(dt, new(opr), day, "NS", "valid", 2)
	trips(dt, new(opr), day, "NS", "suspect", 1)
	trips(dt, new(opr2), day, "NS", "manual", 1)
	trips(dt, nil, day, "NS", "valid", 1)
	trips(dt, new(opr), yesterday, "NS", "valid", 4) // dumped 05.50: yesterday's
	for _, c := range []struct {
		name     string
		operator *string
		unit     string
		code     shift.Code
		want     Ritase
	}{
		{"same operator went on into the night shift", new(opr), dt, shift.NS, Ritase{5, 2, 4}},
		{"another operator took the unit", new(opr2), dt, shift.NS, Ritase{1, 1, 4}},
		{"no trips yet, unit total goes on", new(opr3), dt, shift.NS, Ritase{0, 0, 4}},
		{"no operator", nil, dt, shift.NS, Ritase{0, 0, 4}},
		{"any unit counts for the operator", new(opr), "DT-102", shift.DS, Ritase{5, 3, 3}},
	} {
		if got, err := TabletRitase(t.Context(), pool, c.operator, c.unit, day, c.code); err != nil || got != c.want {
			t.Errorf("%s = %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
}

func TestFillMissingHmEnd(t *testing.T) {
	t.Parallel()
	cases := []fillCase{
		{
			name: "replaced without HM is filled and marked next_operator",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"replaced"}, hm: 150.5, want: 0,
		},
		{
			name: "timeout is filled, a NULL summary does not break it",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"timeout"}, hm: 12, want: 0,
			pre: `UPDATE operator_session SET summary = NULL WHERE id = $1`,
		},
		{
			name: "shift_end without HM (a unit without any HM) is filled",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"shift_end"}, hm: 150, want: 0,
		},
		{
			name: "shift_end with its HM is not overwritten",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"shift_end"}, hm: 150, want: -1,
			pre: `UPDATE operator_session SET hm_logout = 120, hm_logout_source = 'system' WHERE id = $1`,
		},
		{
			name: "repaired is left alone",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"repaired"}, hm: 150, want: -1,
		},
		{
			name:   "only the last closed session counts",
			old:    []sessionOpts{{unit: dt, loginAt: at("00:00")}, {unit: dt, loginAt: at("01:30")}},
			reason: []string{"replaced", "shift_end"}, hm: 150, want: 1,
		},
		{
			name:   "a sim session is skipped: the earlier tablet session is filled",
			old:    []sessionOpts{{unit: dt, loginAt: at("00:00")}, {unit: dt, loginAt: at("01:00"), source: SourceSim}},
			reason: []string{"replaced", "replaced"}, hm: 150, want: 0,
		},
		{
			name: "the shift of the session is already closed",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"timeout"}, hm: 150, want: -1,
			pre: `INSERT INTO shift_close (shift_date, shift_code, closed_by, closed_at)
				SELECT shift_date, shift_code, 'dispatcher', now() FROM operator_session WHERE id = $1`,
		},
		{
			name: "an HM already there is not overwritten",
			old:  []sessionOpts{{unit: dt, loginAt: at("01:00")}}, reason: []string{"replaced"}, hm: 150, want: -1,
			pre: `UPDATE operator_session SET hm_logout = 120 WHERE id = $1`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pool := newPool(t)
			var olds []int64
			for i, o := range c.old {
				id := insertSession(t, pool, o)
				olds = append(olds, id)
				closeAt(t, pool, id, o.loginAt.Add(time.Hour), c.reason[i])
				exec(t, pool, `UPDATE operator_session SET summary = '{"workSeconds":3600}'::jsonb WHERE id = $1`, id)
			}
			if c.pre != "" {
				exec(t, pool, c.pre, olds[0])
			}
			current := insertSession(t, pool, sessionOpts{unit: dt, loginAt: at("03:00")})
			got, err := FillMissingHmEnd(t.Context(), pool, dt, current, c.hm)
			if err != nil {
				t.Fatal(err)
			}
			if c.want < 0 {
				if got != nil {
					t.Fatalf("filled session %d, want none", *got)
				}
				return
			}
			if got == nil || *got != olds[c.want] {
				t.Fatalf("filled = %v, want %d", got, olds[c.want])
			}
			var hm float64
			var source string
			var hmEnd float64
			err = pool.QueryRow(t.Context(),
				`SELECT hm_logout, hm_logout_source, (summary->>'hmEnd')::float8 FROM operator_session WHERE id = $1`,
				olds[c.want]).Scan(&hm, &source, &hmEnd)
			if err != nil {
				t.Fatal(err)
			}
			if hm != c.hm || source != "next_operator" || hmEnd != c.hm {
				t.Errorf("row = hm %v source %q summary.hmEnd %v, want %v next_operator %v", hm, source, hmEnd, c.hm, c.hm)
			}
			var cur *float64
			if err := pool.QueryRow(t.Context(), `SELECT hm_logout FROM operator_session WHERE id = $1`, current).Scan(&cur); err != nil || cur != nil {
				t.Errorf("current session hm_logout = %v, %v; want untouched", cur, err)
			}
		})
	}
}
