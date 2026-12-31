package unit

import (
	"errors"
	"math"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/report"

	"github.com/perspective-team/fms-be/internal/sitestate"
)

var (
	rangeDay = Range{Key: report.Preset7d, From: at("2020-03-01T00:00:00Z"), To: at("2020-03-02T00:00:00Z"), Label: "x"}
	nowDS    = at("2020-03-01T05:00:00Z") // 13.00 WITA on 1 Mar, inside the day shift of 2020-03-01
)

// rfc is an instant of a response in UTC (the database hands them out in the local zone of the machine).
func rfc(t jsjson.Time) string { return time.Time(t).UTC().Format(time.RFC3339) }

func near(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-4 {
		t.Errorf("%s = %v, want about %v", what, got, want)
	}
}

func notFoundStatus(t *testing.T, err error, want string) {
	t.Helper()
	var e *apperr.Error
	if !errors.As(err, &e) || e.GetStatus() != http.StatusNotFound || e.Message != want {
		t.Fatalf("err = %v, want 404 %q", err, want)
	}
}

// Ported from units.test.ts: the shift summary (truck, excavator, fuel), without the keys, the hour meter and the stats.
func TestSummary(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.cycle(t, "2020-03-01T01:00:00Z", 20, "valid")
	f.cycle(t, "2020-03-01T02:00:00Z", 30, "valid")
	f.cycle(t, "2020-03-01T03:00:00Z", 99, "suspect")
	f.fuelHour(t, "2020-03-01T01:00:00Z", 40, 0)
	f.fuelHour(t, "2020-03-01T02:00:00Z", 50, 0)
	f.exec(t, `INSERT INTO telemetry (unit_id, ts, geom, speed_kmh, hm) VALUES
	  ('DT-101', '2020-03-01T01:00:00Z', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326), 0, 1200.0),
	  ('DT-101', '2020-03-01T02:00:00Z', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326), 0, 1200.5),
	  ('DT-101', '2020-03-01T03:00:00Z', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326), 0, NULL)`)

	rows, err := f.svc.Summary(f.ctx, rangeDay.From, rangeDay.To, Access{Production: true, Fuel: true})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]UnitSummaryRowDTO{}
	for _, r := range rows {
		by[r.UnitID] = r
	}
	if len(rows) != 4 {
		t.Errorf("%d rows, want one per active unit (4)", len(rows))
	}
	dt := by["DT-101"]
	if dt.Volume == nil || *dt.Volume != 50 || dt.MaterialUnit == nil || *dt.MaterialUnit != "BCM" || dt.FuelUsedL == nil || *dt.FuelUsedL != 90 {
		t.Errorf("DT-101 = %+v", dt)
	}
	if dt.HmLast != 1200.5 { // the last telemetry hour meter that is filled in, not the newest row
		t.Errorf("DT-101 hmLast = %v, want 1200.5", dt.HmLast)
	}
	if by["DT-102"].HmLast != 77 { // no telemetry: hm_start
		t.Errorf("DT-102 hmLast = %v, want 77", by["DT-102"].HmLast)
	}
	// excavators are not tracked since fleets are keyed on a front: a loader has no production of its own (old 9834d03)
	if ex := by["EX-01"]; ex.Volume == nil || *ex.Volume != 0 || ex.MaterialUnit != nil {
		t.Errorf("EX-01 = %+v, want 0 volume, no unit", ex)
	}
	if lv := by["LV-01"]; lv.Volume == nil || *lv.Volume != 0 || lv.MaterialUnit != nil || lv.FuelUsedL == nil || *lv.FuelUsedL != 0 {
		t.Errorf("LV-01 = %+v, want 0 volume, no unit, 0 fuel", lv)
	}

	rows, err = f.svc.Summary(f.ctx, rangeDay.From, rangeDay.To, Access{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Volume != nil || r.MaterialUnit != nil || r.FuelUsedL != nil {
			t.Errorf("without keys: %+v", r)
		}
	}
}

func TestStats(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.cycle(t, "2020-03-01T01:00:00Z", 20, "valid")
	f.cycle(t, "2020-03-01T02:00:00Z", 30, "valid")
	f.cycle(t, "2020-03-01T03:00:00Z", 99, "suspect")
	f.fuelHour(t, "2020-03-01T01:00:00Z", 40, 0)
	f.exec(t, `UPDATE cycle SET total_s = 1000, queue_load_s = 60 WHERE payload = 20`)
	f.exec(t, `UPDATE cycle SET total_s = 2000, queue_load_s = 120 WHERE payload = 30`)
	f.exec(t, `INSERT INTO overspeed_event (unit_id, started_at, max_speed_kmh, speed_limit_kmh, severity, geom)
	  VALUES ('DT-101', '2020-03-01T02:00:00Z', 45, 40, 'minor', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326))`)
	f.exec(t, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
	  VALUES ('DT-101', 'OPR-1001', '2020-03-01', 'DS', '2020-03-01T00:30:00Z')`)
	f.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at, hm_at_report, engine_seconds)
	  VALUES ('DT-101', 'B01', 'dispatcher', 'resolved', '2020-02-28T00:00:00Z', '2020-02-28T01:00:00Z', 1234.5, 900)`)

	s, err := f.svc.Stats(f.ctx, "DT-101", nowDS)
	if err != nil {
		t.Fatal(err)
	}
	if s.ShiftDate != "2020-03-01" || s.ShiftCode != "DS" || s.Ritase != 2 || s.Volume != 50 || s.FuelUsedL != 40 || s.Overspeed != 1 {
		t.Errorf("stats = %+v", s)
	}
	near(t, "avgCycleS", (*float64)(s.AvgCycleS), 1500)
	near(t, "avgQueueS", (*float64)(s.AvgQueueS), 90)
	near(t, "hmLast", (*float64)(s.HmLast), 100) // no telemetry hour meter: hm_start
	near(t, "hmBreakdown", (*float64)(s.HmBreakdown), 1234.5)
	if s.HmBreakdownEngineSeconds == nil || *s.HmBreakdownEngineSeconds != 900 || s.HmBreakdownAt == nil || s.LoginAt == nil {
		t.Errorf("breakdown hm and login: %+v", s)
	}
	// a unit with nothing: zeros and nulls, not an error
	z, err := f.svc.Stats(f.ctx, "LV-01", nowDS)
	if err != nil {
		t.Fatal(err)
	}
	if z.Ritase != 0 || z.Volume != 0 || z.AvgCycleS != nil || z.HmBreakdown != nil || z.HmBreakdownAt != nil || z.LoginAt != nil {
		t.Errorf("empty stats = %+v", z)
	}
	_, err = f.svc.Stats(f.ctx, "DT-999", nowDS)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
}

// A trip added by hand (status manual) counts like a valid one: only a suspect one is left out.
func TestManualTripsCount(t *testing.T) {
	f := newFixture(t)
	f.cycle(t, "2020-03-01T01:00:00Z", 20, "manual")
	f.cycle(t, "2020-03-01T02:00:00Z", 99, "suspect")
	s, err := f.svc.Stats(f.ctx, "DT-101", nowDS)
	if err != nil || s.Ritase != 1 || s.Volume != 20 {
		t.Errorf("stats = %+v, %v", s, err)
	}
	from, to := at("2020-03-01T00:00:00Z"), at("2020-03-02T00:00:00Z")
	tr, err := f.svc.Track(f.ctx, "DT-101", from, to)
	if err != nil || len(tr.Events) != 1 {
		t.Errorf("track events = %+v, %v", tr.Events, err)
	}
	days, err := f.svc.repo.RitasePerDay(f.ctx, "DT-101", from, to, "Asia/Makassar")
	if err != nil || len(days) != 1 || days[0].Ritase != 1 {
		t.Errorf("ritase per day = %+v, %v", days, err)
	}
}

// The longest trip in the cycle time average is rules.ritase.max_cycle_min of the site: 120 minutes in bka, 600 in mbma.
func TestAvgCycleLimitOfSite(t *testing.T) {
	f := newFixture(t)
	f.cycle(t, "2020-03-01T01:00:00Z", 20, "valid")
	f.exec(t, `UPDATE cycle SET total_s = 20000`)
	p, err := f.svc.Performance(f.ctx, "DT-101", rangeDay)
	if err != nil || p.AvgCycleS != nil {
		t.Errorf("bka avgCycleS = %v, %v", p.AvgCycleS, err)
	}
	mbma := sitestate.WithState(t.Context(), sitestate.State{Calendar: f.cal, Profile: "mbma"})
	if p, err = f.svc.Performance(mbma, "DT-101", rangeDay); err != nil {
		t.Fatal(err)
	}
	near(t, "mbma avgCycleS", (*float64)(p.AvgCycleS), 20000)
}

func (f *fixture) seedTabs(t *testing.T) {
	t.Helper()
	f.stateLog(t, "DT-101", "operating", "", "2020-03-01T01:00:00Z", "2020-03-01T05:00:00Z")
	f.stateLog(t, "DT-101", "delay", "", "2020-03-01T05:00:00Z", "2020-03-01T06:00:00Z")
	f.stateLog(t, "DT-101", "standby", "", "2020-03-01T06:00:00Z", "2020-03-01T08:00:00Z")
	f.stateLog(t, "DT-101", "breakdown", "", "2020-03-01T08:00:00Z", "2020-03-01T09:00:00Z")
	ins := `INSERT INTO cycle (unit_id, loader_unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload,
	    queue_load_s, load_s, haul_s, queue_dump_s, dump_s, return_s, total_s, status)
	  VALUES ('DT-101', 'EX-01', 'OB', '2020-03-01', 'DS', $1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
	f.exec(t, ins, at("2020-03-01T02:00:00Z"), 20, 60, 120, 600, 30, 60, 500, 1370, "valid")
	f.exec(t, ins, at("2020-03-01T03:00:00Z"), 30, 120, 180, 700, nil, 80, 540, 1620, "valid")
	f.exec(t, ins, at("2020-03-01T04:00:00Z"), 99, 10, 10, 10, 10, 10, 10, 60, "suspect")
	f.fuelHour(t, "2020-03-01T01:00:00Z", 40, 5)
	f.fuelHour(t, "2020-03-01T02:00:00Z", 50, 3)
	f.exec(t, `INSERT INTO refuel_event (unit_id, ts, liters, source, hm) VALUES ('DT-101', $1, 300, 'FS', 1240.5)`, at("2020-03-01T03:00:00Z"))
	f.exec(t, `INSERT INTO refuel_event (unit_id, ts, liters, source) VALUES ('DT-102', $1, 200, 'FS')`, at("2020-03-01T03:00:00Z"))
}

// Ported from unit-tabs.test.ts: the performance of a truck, an excavator (rated by what it loaded), a daily period and a
// unit without data.
func TestPerformance(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.seedTabs(t)
	p, err := f.svc.Performance(f.ctx, "DT-101", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if p.AsLoader || p.Ritase == nil || *p.Ritase != 2 || p.Volume != 50 || p.MaterialUnit == nil || *p.MaterialUnit != "BCM" {
		t.Errorf("truck = %+v", p)
	}
	near(t, "avgCycleS", (*float64)(p.AvgCycleS), 1495)
	near(t, "ritPerHour", (*float64)(p.RitPerHour), 0.4)
	if p.Phases == nil {
		t.Fatal("a truck has phases")
	}
	for name, pair := range map[string][2]*float64{
		"queueLoadS": {(*float64)(p.Phases.QueueLoadS), ptr(90.0)}, "loadS": {(*float64)(p.Phases.LoadS), ptr(150.0)},
		"haulS": {(*float64)(p.Phases.HaulS), ptr(650.0)}, "queueDumpS": {(*float64)(p.Phases.QueueDumpS), ptr(30.0)},
		"dumpS": {(*float64)(p.Phases.DumpS), ptr(70.0)}, "returnS": {(*float64)(p.Phases.ReturnS), ptr(520.0)},
	} {
		near(t, name, pair[0], *pair[1])
	}
	if p.Hours != (UnitHoursDTO{Operating: 14400, Delay: 3600, Standby: 7200, Breakdown: 3600}) {
		t.Errorf("hours = %+v", p.Hours)
	}
	if !reflect.DeepEqual(p.Daily, []UnitDailyDTO{{Date: "2020-03-01", Ritase: 2, Volume: 50}}) {
		t.Errorf("daily = %+v", p.Daily)
	}
	near(t, "PA", (*float64)(p.Model.PA), 0.875)
	near(t, "EU", (*float64)(p.Model.EU), 0.625)
	near(t, "UA", (*float64)(p.Model.UA), 0.7143)

	ex, err := f.svc.Performance(f.ctx, "EX-01", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if !ex.AsLoader || ex.Ritase != nil || ex.Volume != 50 || ex.Phases != nil {
		t.Errorf("excavator = %+v", ex)
	}

	today := rangeDay
	today.Key = report.PresetToday
	d, err := f.svc.Performance(f.ctx, "DT-101", today)
	if err != nil {
		t.Fatal(err)
	}
	if d.Daily == nil || len(d.Daily) != 0 {
		t.Errorf("a daily period has no per-day chart: %#v", d.Daily)
	}

	lv, err := f.svc.Performance(f.ctx, "LV-01", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if lv.Ritase == nil || *lv.Ritase != 0 || lv.Volume != 0 || lv.RitPerHour != nil || lv.AvgCycleS != nil || lv.Model.PA != nil {
		t.Errorf("unit without data = %+v", lv)
	}
	_, err = f.svc.Performance(f.ctx, "DT-999", rangeDay)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
}

func TestFuelTab(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.seedTabs(t)
	got, err := f.svc.Fuel(f.ctx, "DT-101", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if got.UsedL != 90 || got.IdleFuelL != 8 || got.Bucket != "day" || !reflect.DeepEqual(got.Series, []UnitFuelPointDTO{{At: "2020-03-01", UsedL: 90}}) {
		t.Errorf("fuel = %+v", got)
	}
	near(t, "rateLph", (*float64)(got.RateLph), 45)
	near(t, "lPerUnit", (*float64)(got.LPerUnit), 1.8)
	if len(got.Refuels) != 1 || got.Refuels[0].Liters != 300 || got.Refuels[0].Hm == nil || *got.Refuels[0].Hm != 1240.5 {
		t.Errorf("refuels = %+v", got.Refuels)
	}
	today := rangeDay
	today.Key = report.PresetToday
	h, err := f.svc.Fuel(f.ctx, "DT-101", today)
	if err != nil {
		t.Fatal(err)
	}
	if h.Bucket != "hour" || len(h.Series) != 2 || h.Series[0].At != "2020-03-01T01:00:00.000Z" {
		t.Errorf("hourly fuel = %+v", h)
	}
	empty, err := f.svc.Fuel(f.ctx, "LV-01", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if empty.UsedL != 0 || empty.RateLph != nil || empty.LPerUnit != nil || len(empty.Refuels) != 0 || empty.Series == nil || empty.Refuels == nil {
		t.Errorf("unit without fuel = %+v", empty)
	}
}

func (f *fixture) seedSafety(t *testing.T) {
	t.Helper()
	f.seedTabs(t)
	for _, u := range []string{"DT-101", "DT-102"} {
		f.exec(t, `INSERT INTO overspeed_event (unit_id, operator_id, started_at, max_speed_kmh, speed_limit_kmh, severity, geom)
		  VALUES ($1, 'OPR-1001', '2020-03-01T02:00:00Z', 45, 40, 'minor', ST_SetSRID(ST_MakePoint(117.5, 0.5), 4326))`, u)
	}
	f.exec(t, `INSERT INTO alert (type, severity, unit_id, title, created_at, payload)
	  VALUES ('fatigue', 'warning', 'DT-101', 'x', '2020-03-01T03:00:00Z', '{"operatorId":"OPR-1001"}')`)
	var sid int64
	if err := f.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, p2h)
	  VALUES ('DT-101', 'OPR-1001', '2020-03-01', 'DS', '2020-03-01T00:30:00Z', '2020-03-01T10:00:00Z', '{"failed":["lampu"]}') RETURNING id`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
	  VALUES ('DT-101', 'OPR-1001', '2020-03-01', 'DS', '2020-03-01T10:00:00Z')`)
	f.exec(t, `INSERT INTO fit_check (session_id, operator_id, unit_id, slept_6h, on_medication, has_problem, ready, risks, submitted_at)
	  VALUES ($1, 'OPR-1001', 'DT-101', false, false, false, true, '{slept_6h}', '2020-03-01T00:40:00Z')`, sid)
	bd := `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at, hm_at_report, hm_at_resolve, engine_seconds)
	  VALUES ('DT-101', 'B01', 'dispatcher', $1, $2, $3, $4, $5, $6)`
	f.exec(t, bd, "resolved", at("2020-03-01T08:00:00Z"), at("2020-03-01T09:30:00Z"), 1234.5, 1236.0, 900)
	f.exec(t, bd, "reported", at("2020-02-29T20:00:00Z"), nil, nil, nil, nil)
}

func TestSafetyTab(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.seedSafety(t)
	s, err := f.svc.Safety(f.ctx, "DT-101", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Overspeeds) != 1 || s.Overspeeds[0].MaxSpeedKmh != 45 || s.Overspeeds[0].SpeedLimitKmh != 40 || s.Overspeeds[0].Severity != "minor" {
		t.Errorf("overspeeds = %+v", s.Overspeeds)
	}
	if len(s.Fatigue) != 1 || len(s.Sessions) != 2 {
		t.Fatalf("fatigue %d, sessions %d, want 1 and 2", len(s.Fatigue), len(s.Sessions))
	}
	// an old session without a template: the label is the key; newest login first
	old, open := s.Sessions[1], s.Sessions[0]
	if old.P2H != "fail" || len(old.P2HFailed) != 1 || old.P2HFailed[0].Key != "lampu" || old.P2HFailed[0].Label != "lampu" || old.P2HFailed[0].Code != nil ||
		old.P2HWarnings == nil || len(old.P2HWarnings) != 0 || !reflect.DeepEqual(old.FitRisks, []string{"slept_6h"}) {
		t.Errorf("old session = %+v", old)
	}
	if open.P2H != "none" || open.P2HFailed == nil || len(open.P2HFailed) != 0 || open.FitRisks != nil || open.LogoutAt != nil {
		t.Errorf("open session = %+v", open)
	}
}

func TestMaintenanceTab(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	f.seedSafety(t)
	m, err := f.svc.Maintenance(f.ctx, "DT-101", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Breakdowns) != 2 { // the open one was reported before the window and still counts
		t.Fatalf("%d breakdowns, want 2", len(m.Breakdowns))
	}
	b := m.Breakdowns[0]
	if b.HmAtReport == nil || *b.HmAtReport != 1234.5 || b.EngineSeconds == nil || *b.EngineSeconds != 900 || b.Seconds != 5400 {
		t.Errorf("breakdown = %+v", b)
	}
	// the open breakdown lasts until the end of the window: 2020-02-29T20:00Z to 2020-03-02T00:00Z
	if got := m.Breakdowns[1].Seconds; got != 28*3600 {
		t.Errorf("open breakdown seconds = %v, want %d", got, 28*3600)
	}
	// MTBF: operating plus delay seconds over the breakdowns reported in the period (1); MTTR: the resolved ones
	if m.Reliability.Count != 1 || m.Reliability.MtbfH == nil || *m.Reliability.MtbfH != 5 || m.Reliability.MttrH == nil || *m.Reliability.MttrH != 1.5 {
		t.Errorf("reliability = %+v", m.Reliability)
	}
	none, err := f.svc.Maintenance(f.ctx, "LV-01", rangeDay)
	if err != nil {
		t.Fatal(err)
	}
	if none.Reliability.Count != 0 || none.Reliability.MtbfH != nil || none.Reliability.MttrH != nil || none.Breakdowns == nil || len(none.Breakdowns) != 0 {
		t.Errorf("without breakdowns = %+v", none)
	}
	_, err = f.svc.Maintenance(f.ctx, "DT-999", rangeDay)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
}

var (
	nowHistory = at("2020-03-02T05:00:00Z") // 13.00 WITA on 2 Mar
	day1       = at("2020-02-29T16:00:00Z") // 00.00 WITA on 1 Mar
	day2       = at("2020-03-01T16:00:00Z") // 00.00 WITA on 2 Mar
)

// Ported from history.test.ts (historyDayStarts).
func TestHistoryDayStarts(t *testing.T) {
	loc := zone(t, "Asia/Makassar")
	for name, c := range map[string]struct {
		from, to time.Time
		want     []int64
	}{
		"2 hours":                 {at("2020-03-01T01:00:00Z"), at("2020-03-01T03:00:00Z"), []int64{day1.UnixMilli()}},
		"night shift to 02.00":    {at("2020-03-01T10:00:00Z"), at("2020-03-01T18:00:00Z"), []int64{day1.UnixMilli(), day2.UnixMilli()}},
		"ends at midnight":        {day1, day2, []int64{day1.UnixMilli()}},
		"empty range keeps 1 row": {day2, day2, []int64{day2.UnixMilli()}},
	} {
		if got := historyDayStarts(c.from, c.to, loc); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got := historyDayStarts(at("2020-01-01T01:00:00Z"), at("2020-04-02T01:00:00Z"), loc); len(got) != 93 {
		t.Errorf("92 days: %d rows, want 93", len(got))
	}
}

// Ported from history.test.ts: gaps and islands of the status log, cut to the window, exact totals, the daily bars, the
// events and the breakdown columns.
func TestHistory(t *testing.T) { //nolint:cyclop // one long scenario
	f := newFixture(t)
	// 1 Mar 00.00 WITA is 29 Feb 16.00 UTC; the first row starts before the 2 day window
	f.stateLog(t, "DT-101", "standby", "S06", "2020-02-29T15:00:00Z", "2020-02-29T17:00:00Z")
	f.stateLog(t, "DT-101", "operating", "", "2020-02-29T17:00:00Z", "2020-02-29T18:00:00Z")
	f.stateLog(t, "DT-101", "operating", "", "2020-02-29T18:00:00Z", "2020-02-29T19:00:00Z")
	f.stateLog(t, "DT-101", "delay", "D01", "2020-02-29T19:00:00Z", "2020-02-29T19:01:00Z")
	f.stateLog(t, "DT-101", "operating", "", "2020-02-29T19:01:00Z", "2020-02-29T20:00:00Z")
	f.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at, hm_at_report, hm_at_resolve, engine_seconds)
	  VALUES ('DT-101', 'B01', 'dispatcher', 'resolved', '2020-03-01T02:00:00Z', '2020-03-01T03:30:00Z', 1234.5, 1236.0, 900)`)
	f.exec(t, `INSERT INTO cycle (unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload)
	  VALUES ('DT-101', 'OB', '2020-03-01', 'DS', '2020-03-01T01:00:00Z', '2020-03-01T01:20:00Z', 20)`)

	h, err := f.svc.History(f.ctx, "DT-101", day1, nowHistory)
	if err != nil {
		t.Fatal(err)
	}
	if rfc(h.From) != "2020-02-29T16:00:00Z" {
		t.Errorf("from = %s", rfc(h.From))
	}
	if len(h.Days) != 2 || h.Days[0].Date != "2020-03-01" || h.Days[1].Date != "2020-03-02" || h.Days[0].Ritase != 1 {
		t.Fatalf("days = %+v", h.Days)
	}
	// standby is cut to the start of the window (1 hour), operating is 3 hours minus the 1 minute delay
	totals := map[string]float64{}
	for _, x := range h.Totals {
		totals[x.Status] = float64(x.Seconds)
	}
	if !reflect.DeepEqual(totals, map[string]float64{"standby": 3600, "operating": 3*3600 - 60, "delay": 60}) {
		t.Errorf("totals = %v", totals)
	}
	// the daily bar: the 1 minute delay is absorbed, two operating logs in a row are one span
	var statuses []string
	for _, s := range h.Days[0].Segments {
		statuses = append(statuses, s.Status)
	}
	if !reflect.DeepEqual(statuses, []string{"standby", "operating"}) || h.Days[1].Segments == nil || len(h.Days[1].Segments) != 0 {
		t.Errorf("segments day 1 %v, day 2 %#v", statuses, h.Days[1].Segments)
	}
	// events: only non-operating spans of 5 minutes or more, newest first
	if len(h.Events) != 1 || h.Events[0].Status != "standby" || h.Events[0].ReasonCode == nil || *h.Events[0].ReasonCode != "S06" ||
		h.Events[0].Seconds != 3600 || h.Events[0].ReasonName == nil || *h.Events[0].ReasonName != "Menunggu perintah" || h.Events[0].Ongoing {
		t.Errorf("events = %+v", h.Events)
	}
	if len(h.Breakdowns) != 1 {
		t.Fatalf("breakdowns = %+v", h.Breakdowns)
	}
	if b := h.Breakdowns[0]; b.HmAtReport == nil || *b.HmAtReport != 1234.5 || b.HmAtResolve == nil || *b.HmAtResolve != 1236 ||
		b.EngineSeconds == nil || *b.EngineSeconds != 900 || b.Seconds != 5400 || b.CategoryName != "Engine" {
		t.Errorf("breakdown = %+v", b)
	}
	if len(h.Operators) != 0 {
		t.Errorf("operators = %+v", h.Operators)
	}
}

// A whole day stops at the end of that day and counts the spans per status.
func TestHistoryWholeDay(t *testing.T) {
	f := newFixture(t)
	f.stateLog(t, "DT-101", "delay", "", "2020-03-01T01:00:00Z", "2020-03-01T01:10:00Z")
	f.stateLog(t, "DT-101", "delay", "", "2020-03-01T02:00:00Z", "2020-03-01T02:10:00Z")
	f.stateLog(t, "DT-101", "delay", "", "2020-03-01T17:00:00Z", "2020-03-01T17:10:00Z") // 2 Mar in WITA, after the day
	h, err := f.svc.History(f.ctx, "DT-101", day1, day2)
	if err != nil {
		t.Fatal(err)
	}
	if rfc(h.From) != "2020-02-29T16:00:00Z" || rfc(h.To) != "2020-03-01T16:00:00Z" {
		t.Errorf("window %s to %s", rfc(h.From), rfc(h.To))
	}
	if len(h.Days) != 1 || h.Days[0].Date != "2020-03-01" {
		t.Errorf("days = %+v", h.Days)
	}
	if !reflect.DeepEqual(h.Totals, []UnitTotalDTO{{Status: "delay", Times: 2, Seconds: 1200}}) {
		t.Errorf("totals = %+v", h.Totals)
	}
	if got := rfc(h.Days[0].End); got != "2020-03-01T16:00:00Z" {
		t.Errorf("a past day ends at midnight: %s", got)
	}
}

func TestHistoryOperatorsAndOngoing(t *testing.T) {
	f := newFixture(t)
	f.stateLog(t, "DT-101", "operating", "", "2020-03-02T02:00:00Z", "2020-03-02T03:00:00Z")
	f.exec(t, `INSERT INTO unit_state_log (unit_id, status, started_at, shift_date, shift_code) VALUES ('DT-101', 'standby', '2020-03-02T03:00:00Z', '2020-03-02', 'DS')`)
	f.exec(t, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at)
	  VALUES ('DT-101', 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T01:00:00Z', '2020-03-02T02:00:00Z'),
	         ('DT-101', 'OPR-1001', '2020-03-02', 'DS', '2020-03-02T03:00:00Z', NULL)`)
	h, err := f.svc.History(f.ctx, "DT-101", day2, nowHistory)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Operators) != 1 || h.Operators[0].ID != "OPR-1001" || h.Operators[0].Sessions != 2 || h.Operators[0].Seconds != 3*3600 ||
		rfc(h.Operators[0].LastLoginAt) != "2020-03-02T03:00:00Z" {
		t.Errorf("operators = %+v", h.Operators)
	}
	// the open standby runs to the site clock: 2 hours, ongoing
	if len(h.Events) != 1 || h.Events[0].Status != "standby" || h.Events[0].Seconds != 7200 || !h.Events[0].Ongoing {
		t.Errorf("events = %+v", h.Events)
	}
}

func TestHistoryAndTabsUnknownUnit(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.History(f.ctx, "DT-999", day1, nowHistory)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	_, err = f.svc.Safety(f.ctx, "DT-999", rangeDay)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	_, err = f.svc.Fuel(f.ctx, "DT-999", rangeDay)
	notFoundStatus(t, err, "Unit DT-999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
}
