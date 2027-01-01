package report

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

func approx(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func fnum(n *jsjson.Num) float64 {
	if n == nil {
		return math.NaN()
	}
	return float64(*n)
}

// reports.service.test.ts 'overview per material': the overview lists every material with an actual, a target or a
// ritase (active or not), names and units come from the material rows, the strip ratio and the fuel ratio per material.
func TestOverviewPerMaterial(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	f.exec(t, `INSERT INTO material (code, name, unit, kind, sort, color, is_active) VALUES ('KAPUR', 'Kapur', 'TON', 'product', 3, 'chart-3', false)`)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	f.cycle(t, "DT-101", "", "EX-01", "OB", 100, at(0))
	f.cycle(t, "DT-102", "", "EX-01", "OB", 100, at(1))
	f.cycle(t, "DT-301", "", "EX-01", "COAL", 30, at(2))
	f.cycle(t, "DT-302", "", "EX-01", "COAL", 30, at(3))
	f.cycle(t, "DT-303", "", "EX-01", "KAPUR", 20, at(4))
	f.exec(t, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES ($1::date, 'DS', 'OB', 12500), ($1::date, 'DS', 'COAL', 2000)`, testDay)

	r, err := f.svc.Overview(f.ctx, f.periodOf(t, testDay), haulAll)
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, p := range r.Production {
		codes = append(codes, p.MaterialCode)
	}
	if want := []string{"OB", "COAL", "KAPUR"}; !slices.Equal(codes, want) {
		t.Fatalf("materials %v, want %v", codes, want)
	}
	kapur := r.Production[2]
	if kapur.Name != "Kapur" || kapur.Kind != "product" || kapur.Color != "chart-3" || kapur.Actual != 20 || kapur.Target != 0 || kapur.TargetPerHour != nil {
		t.Errorf("KAPUR = %+v", kapur)
	}
	ob := r.Production[0]
	if ob.Name != "Overburden" || ob.Unit != "BCM" || ob.Kind != "waste" || ob.Actual != 200 || ob.Ritase != 2 {
		t.Errorf("OB = %+v", ob)
	}
	if got := fnum(r.StripRatio); got != 200.0/80 {
		t.Errorf("stripRatio = %v, want %v", got, 200.0/80)
	}
	if want := []string{"OB", "COAL", "KAPUR"}; !slices.Equal(r.FuelRatio.Keys(), want) {
		t.Errorf("fuelRatio keys %v, want %v", r.FuelRatio.Keys(), want)
	}
	if got := fnum(ob.TargetPerHour); got != 12500.0/12 {
		t.Errorf("OB targetPerHour = %v, want %v", got, 12500.0/12)
	}
	if got := float64(r.StripRatioPlan); got != 6.25 {
		t.Errorf("stripRatioPlan = %v, want 6.25 (site.json)", got)
	}
	if want := []string{"OB", "COAL"}; !slices.Equal(r.FuelRatioTarget.Keys(), want) {
		t.Errorf("fuelRatioTarget keys %v, want %v", r.FuelRatioTarget.Keys(), want)
	}
	if r.Period.Label != testDay || r.Period.Preset != PresetCustom {
		t.Errorf("period = %+v", r.Period)
	}
}

// reports.service.test.ts 'laporan per fleet': the actual per hour of the shift, the plan from the calibration, one
// table per material.
func TestFleetHourlyReport(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	f.cycle(t, "DT-101", "F1", "EX-01", "OB", 300, at(10))
	f.cycle(t, "DT-102", "F1", "EX-01", "OB", 200, at(70))
	f.cycle(t, "DT-301", "F3", "EX-03", "COAL", 40, at(15))

	r, err := f.svc.FleetHourlyReport(f.ctx, Period{Preset: PresetCustom, From: ds.Start, To: ds.End, Label: testDay}, haulAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.SlotLabels) != 12 || r.SlotLabels[0] != "06-07" {
		t.Errorf("slotLabels = %v", r.SlotLabels)
	}
	if r.Shift == nil || r.Shift.Name != "Shift Siang" {
		t.Errorf("shift = %+v", r.Shift)
	}
	var ob, coal *ReportFleetMaterialDTO
	for i := range r.Materials {
		switch r.Materials[i].Code {
		case "OB":
			ob = &r.Materials[i]
		case "COAL":
			coal = &r.Materials[i]
		}
	}
	if ob == nil || coal == nil {
		t.Fatalf("materials = %+v", r.Materials)
	}
	fleetIDs := func(m *ReportFleetMaterialDTO) []string {
		var ids []string
		for _, fl := range m.Fleets {
			ids = append(ids, fl.FleetID)
		}
		return ids
	}
	if got := fleetIDs(ob); !slices.Contains(got, "F1") || slices.Contains(got, "F3") {
		t.Errorf("OB fleets %v", got)
	}
	if got := fleetIDs(coal); !slices.Contains(got, "F3") {
		t.Errorf("COAL fleets %v", got)
	}
	f1 := ob.Fleets[0]
	if f1.FleetID != "F1" {
		t.Fatalf("first OB fleet %s", f1.FleetID)
	}
	if got := []float64{fnum(f1.Actual[0]), fnum(f1.Actual[1]), fnum(f1.Actual[2])}; !slices.Equal(got, []float64{300, 200, 0}) {
		t.Errorf("F1 actual %v", got)
	}
	if f1.Volume != 500 || fnum(f1.PlanPerHour) != 400 || f1.FrontName != "GF-LZ-01" { // old: frontName 'Area Front EX-01' (its seed names the front)
		t.Errorf("F1 = %+v", f1)
	}
	if f1.Problem != nil {
		t.Errorf("problem = %v, want null without a loss", *f1.Problem)
	}
}

// reports.service.test.ts 'fuel: nama dan satuan material per fleet' with the fuel of the effective config: the target is
// the fuel_ratio of site.json and the reconciliation threshold is the rule of Pengaturan (TestFuelUsesEffectiveConfig).
func TestFuelUsesEffectiveConfig(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	f.cycle(t, "DT-101", "F1", "EX-01", "OB", 100, at(10))
	f.cycle(t, "DT-301", "F3", "EX-03", "COAL", 50, at(20))
	f.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', $1), ('DT-301', 'F3', $1)`, ds.Start.Add(-time.Hour))
	f.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l, engine_s) VALUES
	  ('DT-101', $1, 60, 3600), ('EX-01', $1, 20, 3600), ('DT-301', $1, 25, 3600), ('EX-03', $1, 5, 1800)`, ds.Start)
	f.exec(t, `INSERT INTO refuel_event (unit_id, ts, liters, source, deviation_pct) VALUES
	  ('DT-101', $1, 100, 'FS', 8), ('DT-301', $2, 100, 'FS', -3), ('EX-01', $3, 100, 'FS', NULL)`, at(30), at(20), at(10))
	p := f.periodOf(t, testDay)

	r, err := f.svc.Fuel(f.ctx, p, haulAll)
	if err != nil {
		t.Fatal(err)
	}
	if float64(r.Threshold) != 5 { // site.json rules.fuel.refuel_reconciliation_pct
		t.Errorf("threshold = %v, want 5", r.Threshold)
	}
	var names []string
	for _, fl := range r.Fleets {
		if fl.MaterialName == "" || (fl.MaterialUnit != "BCM" && fl.MaterialUnit != "TON") {
			t.Errorf("fleet %s: name %q unit %q", fl.FleetID, fl.MaterialName, fl.MaterialUnit)
		}
		names = append(names, fl.FleetID+":"+fl.MaterialName+":"+fl.MaterialUnit)
	}
	if want := []string{"F1:Overburden:BCM", "F3:Coal:TON"}; !slices.Equal(names, want) {
		t.Fatalf("fleets %v, want %v", names, want)
	}
	f1, f3 := r.Fleets[0], r.Fleets[1]
	if float64(f1.Liter) != 80 || fnum(f1.Ratio) != 0.8 || fnum(f1.Target) != 0.8 { // truck 60 + loader 20 over 100 BCM
		t.Errorf("F1 = %+v", f1)
	}
	if float64(f3.Liter) != 30 || fnum(f3.Ratio) != 0.6 || fnum(f3.Target) != 0.6 {
		t.Errorf("F3 = %+v", f3)
	}
	var flags []bool
	for _, rf := range r.Refuels {
		flags = append(flags, rf.Flagged)
	}
	if want := []bool{true, false, false}; !slices.Equal(flags, want) { // 8% is over 5, -3% and no deviation are not
		t.Errorf("flagged %v, want %v (refuels by ts desc)", flags, want)
	}
	// engine hours and the fuel rate per unit: 60 L over 1 h against the standard 50 L/h
	var dt101 ReportFuelUnitDTO
	for _, u := range r.Units {
		if u.UnitID == "DT-101" {
			dt101 = u
		}
	}
	if fnum(dt101.RateLph) != 60 || approx3(fnum(dt101.DeviationPct)) != 20 || fnum(dt101.StandardLph) != 50 {
		t.Errorf("DT-101 = %+v", dt101)
	}

	// Pengaturan raises the threshold: the 8% refuel is no longer flagged, and the config is read again after Invalidate
	f.exec(t, `INSERT INTO site_setting (key, value) VALUES ('rules', '{"fuel":{"refuel_reconciliation_pct":12}}')`)
	f.svc.settings.Invalidate()
	r, err = f.svc.Fuel(f.ctx, p, haulAll)
	if err != nil {
		t.Fatal(err)
	}
	if float64(r.Threshold) != 12 {
		t.Errorf("threshold = %v, want 12 from site_setting", r.Threshold)
	}
	for _, rf := range r.Refuels {
		if rf.Flagged {
			t.Errorf("refuel %d flagged at threshold 12", rf.ID)
		}
	}
}

func approx3(v float64) float64 { return math.Round(v*1000) / 1000 }

// reports.service.test.ts 'pareto': every keyed bar has a key, the hours of that key (ProblemHours) are the hours of
// the bar, ProblemName finds its name, ISHOMA is no constraint, and the EWH of the time model is the sum of the
// operating hours of the units.
func TestParetoKeysAndEWH(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	h := func(n int) time.Time { return ds.Start.Add(time.Duration(n) * time.Hour) }
	f.exec(t, `INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin')`)
	f.stateLog(t, "DT-101", "standby", "S01", h(0), h(2))
	f.stateLog(t, "DT-101", "delay", "D01", h(2), h(3))
	f.stateLog(t, "DT-101", "standby", "S03", h(3), h(4))
	f.stateLog(t, "DT-101", "operating", "", h(4), h(6))
	f.stateLog(t, "EX-01", "operating", "", h(0), h(6))
	f.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at) VALUES ('DT-102', 'B01', 'tablet', 'resolved', $1, $2)`, h(1), h(3))
	p := f.periodOf(t, testDay)

	o, err := f.svc.Overview(f.ctx, p, haulAll)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, c := range o.Constraints {
		if c.Key == nil {
			t.Fatalf("bar %q has no key", c.Label)
		}
		got[*c.Key] = float64(c.Hours)
		hours, err := f.repo.ProblemHours(f.ctx, *c.Key, p.From, p.To)
		if err != nil {
			t.Fatal(err)
		}
		approx(t, "hours of "+*c.Key, hours, float64(c.Hours), 1e-6)
		name, ok, err := f.repo.ProblemName(f.ctx, *c.Key)
		if err != nil || !ok || name == "" {
			t.Errorf("ProblemName(%s) = %q %v %v", *c.Key, name, ok, err)
		}
	}
	if want := map[string]float64{"bd:B01": 2, "dc:S01": 2, "dc:D01": 1}; len(got) != len(want) || got["bd:B01"] != 2 || got["dc:S01"] != 2 || got["dc:D01"] != 1 {
		t.Errorf("constraints %v, want %v", got, want)
	}
	if o.Constraints[0].Label != "Breakdown: Mesin" {
		t.Errorf("first bar %q", o.Constraints[0].Label)
	}
	if _, ok, err := f.repo.ProblemName(f.ctx, "dc:S03"); err != nil || ok {
		t.Errorf("ProblemName(dc:S03) found = %v err %v: ISHOMA is not a constraint", ok, err)
	}
	var sumEWH float64
	for _, u := range o.UnitModels {
		sumEWH += float64(u.EWH)
	}
	approx(t, "EWH", float64(o.TimeModel.EWH), sumEWH, 1e-3)
	if float64(o.TimeModel.EWH) != 8*3600 {
		t.Errorf("EWH = %v, want %v", o.TimeModel.EWH, 8*3600)
	}
}

// reports.service.test.ts 'UA tidak menghitung standby di jam hujan': UA leaves out the standby that fell in rain hours,
// PA stays (03-domain section 3).
func TestRainLowersUAOnly(t *testing.T) {
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	h := func(n int) time.Time { return ds.Start.Add(time.Duration(n) * time.Hour) }
	f.stateLog(t, "DT-101", "operating", "", h(0), h(2))
	f.stateLog(t, "DT-101", "standby", "S01", h(2), h(4))
	f.exec(t, `INSERT INTO weather_log (started_at, ended_at, condition) VALUES ($1, $2, 'hujan_lebat'), ($2, $3, 'cerah')`, h(3), h(5), h(6))

	r, err := f.svc.Overview(f.ctx, f.periodOf(t, testDay), haulAll)
	if err != nil {
		t.Fatal(err)
	}
	if float64(r.RainS) != 2*3600 {
		t.Errorf("rainS = %v, want 7200", r.RainS)
	}
	// W 2 h, S 2 h, 1 h of the standby fell in the rain: UA = 2 / (2 + 2 - 1)
	approx(t, "UA", fnum(r.TimeModel.UA), 2.0/3, 1e-12)
	if fnum(r.TimeModel.PA) != 1 {
		t.Errorf("PA = %v, want 1", fnum(r.TimeModel.PA))
	}
	var dt101 *ReportUnitModelDTO
	for i := range r.UnitModels {
		if r.UnitModels[i].UnitID == "DT-101" {
			dt101 = &r.UnitModels[i]
		}
	}
	if dt101 == nil {
		t.Fatalf("unitModels = %+v", r.UnitModels)
	}
	approx(t, "DT-101 UA", fnum(dt101.UA), 2.0/3, 1e-12)
	// the breakdown stats and the "PA per unit" sheet have the same figure as the overview
	stats, err := f.svc.BreakdownStats(f.ctx, f.periodOf(t, testDay), haulAll)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.PerUnit) != 1 || stats.PerUnit[0].UnitID != "DT-101" {
		t.Fatalf("perUnit = %+v", stats.PerUnit)
	}
	approx(t, "stats UA", fnum(stats.PerUnit[0].UA), 2.0/3, 1e-12)
	approx(t, "stats EWH", float64(stats.PerUnit[0].EwhH), 2, 1e-12)
}

// The average cycle time leaves out the cycles over rules.ritase.max_cycle_min of the site file, which differs per site.
func TestMaxCycleOfSite(t *testing.T) {
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	for i, total := range []int{3600, 9000} { // 1 h and 2.5 h
		f.cycle(t, "DT-101", "F1", "EX-01", "OB", 100, ds.Start.Add(time.Duration(i+1)*time.Hour))
		f.exec(t, `UPDATE cycle SET total_s = $1, return_s = $1 WHERE id = (SELECT max(id) FROM cycle)`, total)
	}
	for profile, want := range map[string]float64{"bka": 3600, "mbma": 6300} { // 120 min and 600 min
		ctx := sitestate.WithState(t.Context(), sitestate.State{Calendar: f.cal, Profile: profile})
		fleets, err := f.repo.CycleByFleet(ctx, ds.Start, ds.End)
		if err != nil || len(fleets) != 1 {
			t.Fatalf("%s: %v %v", profile, fleets, err)
		}
		units, err := f.repo.CyclesByUnit(ctx, ds.Start, ds.End, "")
		if err != nil || len(units) != 1 {
			t.Fatalf("%s: %v %v", profile, units, err)
		}
		if *fleets[0].TotalS != want || *fleets[0].ReturnS != want || *units[0].AvgCycleS != want {
			t.Errorf("%s: total %v return %v unit %v, want %v", profile, *fleets[0].TotalS, *fleets[0].ReturnS, *units[0].AvgCycleS, want)
		}
	}
}

// reports.service.test.ts 'excavator pengganti': after an excavator replacement the fuel and the hours of the loader count in
// one fleet only (the one it loaded most), and the broken excavator does not vanish.
func TestReplacementExcavatorCountsOnce(t *testing.T) {
	f := newFixture(t)
	ds := f.dsInfo(t, testDay)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	// EX-01 broke down in F1, EX-04 of F4 replaced it: F4 is inactive but its loader_unit_id stays EX-04
	f.exec(t, `UPDATE fleet SET is_active = false WHERE id = 'F4'`)
	f.exec(t, `UPDATE fleet SET loader_unit_id = 'EX-04' WHERE id = 'F1'`)
	f.cycle(t, "DT-101", "F1", "EX-01", "OB", 100, at(10))
	f.cycle(t, "DT-102", "F1", "EX-01", "OB", 100, at(20))
	f.cycle(t, "DT-201", "F4", "EX-04", "OB", 100, at(30))
	f.cycle(t, "DT-202", "F4", "EX-04", "OB", 100, at(40))
	f.cycle(t, "DT-203", "F4", "EX-04", "OB", 100, at(50))
	f.cycle(t, "DT-101", "F1", "EX-04", "OB", 100, at(300))
	f.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l) VALUES ('EX-01', $1, 70), ('EX-04', $1, 30)`, ds.Start)
	f.stateLog(t, "EX-04", "delay", "D01", ds.Start, ds.Start.Add(time.Hour))

	fuel, err := f.repo.FuelByFleet(f.ctx, ds.Start, ds.End)
	if err != nil {
		t.Fatal(err)
	}
	liter := func(id string) float64 {
		for _, r := range fuel {
			if r.FleetID == id {
				return r.Liter
			}
		}
		return 0
	}
	if liter("F1") != 70 || liter("F4") != 30 {
		t.Errorf("liters F1 %v F4 %v, want 70 and 30", liter("F1"), liter("F4"))
	}
	loss, err := f.repo.LossByFleet(f.ctx, ds.Start, ds.End)
	if err != nil {
		t.Fatal(err)
	}
	if len(loss) != 1 || loss[0].FleetID != "F4" || loss[0].Hours != 1 {
		t.Errorf("loss = %+v, want one row F4 with 1 hour", loss)
	}
}

// The daily summary is used for whole production days and the raw log for the rest (stateSeconds of the old repository).
func TestStateSecondsUsesDailySummary(t *testing.T) {
	f := newFixture(t)
	start, end := f.dayBounds(t, testDay)
	// the summary says 2 h operating, the raw log 1 h: the summary wins for the whole day
	f.exec(t, `INSERT INTO unit_state_daily (day_start, unit_id, status, seconds) VALUES ($1, 'DT-101', 'operating', 7200)`, start)
	f.stateLog(t, "DT-101", "operating", "", start, start.Add(time.Hour))
	f.stateLog(t, "DT-101", "operating", "", end, end.Add(time.Hour)) // the next day has no summary: read raw

	seconds := func(from, to time.Time) float64 {
		rows, err := f.repo.StatusSecondsByUnit(f.ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for _, r := range rows {
			if r.UnitID == "DT-101" && r.Status == "operating" {
				sum += r.Seconds
			}
		}
		return sum
	}
	if got := seconds(start, end); got != 7200 {
		t.Errorf("whole day = %v, want 7200 from the summary", got)
	}
	if got := seconds(start, end.Add(2*time.Hour)); got != 7200+3600 {
		t.Errorf("day and a bit = %v, want the summary plus the raw hour (10800)", got)
	}
	if got := seconds(start, start.Add(6*time.Hour)); got != 3600 {
		t.Errorf("half a day = %v, want 3600 from the raw log", got)
	}
	// the same raw intervals cut at the border: an interval that crosses `to` counts up to it
	if got := seconds(end.Add(-time.Hour), end.Add(30*time.Minute)); got != 1800 {
		t.Errorf("across the day end = %v, want 1800", got)
	}
}

// reports-targets.test.ts: the target of a period follows the shift schedule. After a schedule change the day after the
// transition uses the new day shift hour, the transition day the old one.
func TestShiftTargetsFollowSchedule(t *testing.T) {
	f := newFixture(t)
	nowDS := time.Date(2026, 11, 7, 2, 0, 0, 0, time.UTC)
	plan := f.cal.PlanChange(nowDS, shift.ChangeInput{DSStart: "07:00", NSStart: "19:00", DSIshomaStart: "12:30", NSIshomaStart: "00:30"}, 120)
	if !plan.OK {
		t.Fatalf("plan refused: %s", plan.Code)
	}
	sa := shift.Calendar{Schedule: append(slices.Clone(shift.InitialSchedule), plan.Version), Loc: f.cal.Loc}
	f.exec(t, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES
	  ('2026-11-07', 'DS', 'OB', 100), ('2026-11-07', 'NS', 'OB', 200), ('2026-11-08', 'DS', 'OB', 300), ('2026-11-08', 'NS', 'OB', 400)`)
	obTarget := func(from, to string, cal shift.Calendar) float64 {
		p := Period{From: parse(t, from), To: parse(t, to)}
		rows, err := f.repo.ShiftTargets(t.Context(), TargetShifts(p, cal))
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		for _, r := range rows {
			if r.MaterialCode == "OB" {
				sum += r.Target
			}
		}
		return sum
	}
	// the old SQL (fixed 06:00 and 18:00) lost the 8 Nov day shift that starts at 07:00
	if got := obTarget("2026-11-07T23:00:00Z", "2026-11-08T23:00:00Z", sa); got != 700 {
		t.Errorf("8 Nov = %v, want 700", got)
	}
	if got := obTarget("2026-11-06T22:00:00Z", "2026-11-07T23:00:00Z", sa); got != 300 {
		t.Errorf("7 Nov = %v, want 300", got)
	}
	if got := obTarget("2026-11-06T22:00:00Z", "2026-11-07T22:00:00Z", f.cal); got != 300 {
		t.Errorf("7 Nov, initial schedule = %v, want 300", got)
	}
}

func TestShiftTargetsEmptyList(t *testing.T) {
	f := newFixture(t)
	rows, err := f.repo.ShiftTargets(t.Context(), nil)
	if err != nil || rows == nil || len(rows) != 0 {
		t.Errorf("rows = %v err %v, want an empty list", rows, err)
	}
}

// targetShifts keeps only the shifts that start inside the range.
func TestTargetShiftsStartInsideRange(t *testing.T) {
	f := newFixture(t)
	nowDS := time.Date(2026, 11, 7, 2, 0, 0, 0, time.UTC)
	plan := f.cal.PlanChange(nowDS, shift.ChangeInput{DSStart: "07:00", NSStart: "19:00", DSIshomaStart: "12:30", NSIshomaStart: "00:30"}, 120)
	sa := shift.Calendar{Schedule: append(slices.Clone(shift.InitialSchedule), plan.Version), Loc: f.cal.Loc}
	got := TargetShifts(Period{From: parse(t, "2026-11-07T12:00:00Z"), To: parse(t, "2026-11-08T12:00:00Z")}, sa)
	// the NS of 7 Nov (transition) starts at 10:00Z, before the range: it does not count
	want := []TargetShift{{ShiftDate: "2026-11-08", ShiftCode: "DS"}, {ShiftDate: "2026-11-08", ShiftCode: "NS"}}
	if !slices.Equal(got, want) {
		t.Errorf("TargetShifts = %v, want %v", got, want)
	}
}

func parse(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
