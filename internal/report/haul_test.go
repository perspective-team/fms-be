package report

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/mining"
)

// haulData is the site of the old test 'hauling internal/eksternal': F1 hauls internal and F3 external, DT-101 hauled 30 km
// for F1 and 10 km for F3, DT-102 has no trip and no fleet and is external by itself, and March has a plan for internal
// only (22 working hours of 1000 tons a day).
func (f *fixture) haulData(t *testing.T) Period {
	t.Helper()
	p := f.periodOf(t, testDay)
	f.exec(t, `UPDATE fleet SET haul_group = 'internal' WHERE id = 'F1'`)
	f.exec(t, `UPDATE fleet SET haul_group = 'external' WHERE id = 'F3'`)
	f.exec(t, `UPDATE unit SET haul_group = 'external' WHERE id = 'DT-102'`)
	f.haulCycle(t, "F1", 40, 30_000, p.From.Add(10*time.Minute))
	f.haulCycle(t, "F3", 50, 10_000, p.From.Add(70*time.Minute))
	f.stateLog(t, "DT-101", "operating", "", p.From, p.From.Add(12*time.Hour))
	f.stateLog(t, "DT-102", "standby", "", p.From, p.From.Add(24*time.Hour))
	f.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_in_l, fuel_out_l, fuel_used_l, engine_s, idle_s, idle_fuel_l, working_s, distance_m)
	  VALUES ('DT-101', $1, 200, 100, 100, 3600, 0, 0, 3600, 0)`, p.From)
	f.exec(t, `INSERT INTO haul_plan (haul_group, month, production_ton, fuel_l, fuel_ratio, ewh_h) VALUES ('internal', '2020-03-01', 682000, 31000, 0.07, 310)`)
	return p
}

func (f *fixture) haulCycle(t *testing.T, fleet string, payload, distance float64, at time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO cycle (unit_id, fleet_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, distance_loaded_m, status)
	  VALUES ('DT-101', $1, 'COAL', $2::date, 'DS', $3, $3, $4, $5, 'valid')`, fleet, testDay, at, payload, distance)
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func ids[T any](list []T, id func(T) string) string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = id(v)
	}
	return strings.Join(out, ",")
}

func eq[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// reports.service.test.ts 'hauling internal/eksternal': production follows the fleet, the time and the fuel of a truck are
// split by distance, the plan is per hour.
func TestHaulOverview(t *testing.T) {
	f := newFixture(t)
	p := f.haulData(t)
	internal := must[OverviewDTO](t)(f.svc.Overview(f.ctx, p, mining.HaulInternal))
	external := must[OverviewDTO](t)(f.svc.Overview(f.ctx, p, mining.HaulExternal))
	all := must[OverviewDTO](t)(f.svc.Overview(f.ctx, p, haulAll))

	in, ex := internal.Haul.Groups[0], external.Haul.Groups[0]
	eq(t, "internal", in.Group+" "+external.Haul.View, "internal external")
	eq(t, "internal ritase", in.Ritase, 1)
	eq(t, "internal tons", in.Production.Actual, 40)
	eq(t, "internal ton km", in.TonKm, 1200)
	eq(t, "external tons", ex.Production.Actual, 50)
	eq(t, "external ton km", ex.TonKm, 500)
	// 30 km internal, 10 km external: 75% and 25%
	approx(t, "internal fuel", float64(in.Fuel.Actual), 75, 1e-4)
	approx(t, "external fuel", float64(ex.Fuel.Actual), 25, 1e-4)
	approx(t, "internal ratio", fnum(in.FuelRatio.Actual), 75.0/1200, 1e-6)
	approx(t, "internal ewh", float64(in.Ewh.Actual), 9, 1e-4)
	approx(t, "internal running", float64(in.Units.Running), 12*0.75/24, 1e-6)
	eq(t, "internal standby", in.Units.Standby, 0)
	approx(t, "external standby", float64(ex.Units.Standby), 1, 1e-6)
	approx(t, "internal plan", fnum(in.Production.Plan.Full), 22_000, 1e-3)
	approx(t, "internal plan ratio", fnum(in.FuelRatio.Plan), 0.07, 1e-6)
	if ex.Production.Plan.Full != nil {
		t.Errorf("external plan = %v, want null without a plan", *ex.Production.Plan.Full)
	}

	pts := internal.Haul.Points
	if len(pts) != 24 || internal.Haul.Daily {
		t.Fatalf("%d points daily %v, want 24 hours", len(pts), internal.Haul.Daily)
	}
	approx(t, "first actual", fnum(pts[0].Actual), 40, 0)
	approx(t, "first plan", fnum(pts[0].Plan), 1000, 1e-3)
	approx(t, "ISHOMA plan", fnum(pts[6].Plan), 0, 0)

	// the other lists of the overview keep to the group
	eq(t, "internal fleets", ids(internal.Fleets, func(x ReportFleetCycleDTO) string { return x.FleetID }), "F1")
	eq(t, "internal fleet hours", ids(internal.FleetHourly, func(x ReportFleetHourDTO) string { return x.FleetID }), "F1")
	eq(t, "external tons in production", external.Production[0].Actual, 50)
	approx(t, "internal W", float64(internal.TimeModel.W), 9*3600, 1e-6)
	approx(t, "internal fuel total", float64(internal.Fuel.TotalL), 75, 1e-9)
	eq(t, "groups of all", ids(all.Haul.Groups, func(g HaulGroupDTO) string { return g.Group }), "internal,external")
	if all.Haul.Points[0].Plan != nil {
		t.Error("the plan of all needs the plan of both groups")
	}
	approx(t, "all actual of the first hour", fnum(all.Haul.Points[0].Actual), 40, 0)
}

// The other pages use the same figures as Performance.
func TestHaulOtherReports(t *testing.T) {
	f := newFixture(t)
	p := f.haulData(t)
	prod := must[ProductionDTO](t)(f.svc.Production(f.ctx, p, mining.HaulInternal))
	if len(prod.Units) != 1 || len(prod.Daily) != 1 {
		t.Fatalf("production = %+v", prod)
	}
	eq(t, "unit", prod.Units[0].UnitID, "DT-101")
	eq(t, "unit volume", prod.Units[0].Volume, 40)
	eq(t, "unit hours", prod.Units[0].WorkH, 9)
	eq(t, "day volume", prod.Daily[0].Volume, 40)
	approx(t, "day plan", fnum(prod.Daily[0].Target), 22_000, 1e-3)

	fuel := must[FuelDTO](t)(f.svc.Fuel(f.ctx, p, mining.HaulInternal))
	if len(fuel.Units) != 1 || len(fuel.Fleets) != 1 {
		t.Fatalf("fuel = %+v", fuel)
	}
	eq(t, "unit liters", fuel.Units[0].UsedL, 75)
	eq(t, "unit rate", *fuel.Units[0].RateLph, 100)
	eq(t, "fleet", fuel.Fleets[0].FleetID, "F1")
	eq(t, "fleet liters", fuel.Fleets[0].Liter, 75)
	eq(t, "fleet ton km", *fuel.Fleets[0].TonKm, 1200)
	eq(t, "fleet ratio", *fuel.Fleets[0].Ratio, 75.0/1200)
	approx(t, "fleet target", fnum(fuel.Fleets[0].Target), 0.07, 1e-6)
	approx(t, "group ratio", fnum(fuel.Haul.Groups[0].FuelRatio.Actual), 75.0/1200, 1e-6)
	both := must[FuelDTO](t)(f.svc.Fuel(f.ctx, p, haulAll))
	eq(t, "fleets of all", ids(both.Fleets, func(x ReportFuelFleetDTO) string { return x.FleetID }), "F1,F3")
	eq(t, "F3 liters", both.Fleets[1].Liter, 25)

	cycles := must[[]ReportUnitCycleItemDTO](t)(f.svc.UnitCycles(f.ctx, "DT-101", p, mining.HaulExternal))
	eq(t, "external cycles", ids(cycles, func(c ReportUnitCycleItemDTO) string { return *c.FleetID }), "F3")
	stats := must[BreakdownStatsDTO](t)(f.svc.BreakdownStats(f.ctx, p, mining.HaulInternal))
	eq(t, "internal units", ids(stats.PerUnit, func(u ReportBreakdownUnitDTO) string { return u.UnitID }), "DT-101")
}

// One active fleet in a group has the whole plan of the group per working hour; in all, a fleet without a group stays in
// the list without a plan.
func TestHaulFleetPlans(t *testing.T) {
	f := newFixture(t)
	p := f.haulData(t)
	fleetsOf := func(view string) map[string]ReportFleetHourlyDTO {
		out := map[string]ReportFleetHourlyDTO{}
		for _, m := range must[FleetHourlyDTO](t)(f.svc.FleetHourlyReport(f.ctx, p, view)).Materials {
			for _, x := range m.Fleets {
				out[x.FleetID] = x
			}
		}
		return out
	}
	one := fleetsOf(mining.HaulInternal)
	if len(one) != 1 || one["F1"].PlanPerHour == nil {
		t.Fatalf("internal fleets = %+v", one)
	}
	approx(t, "F1 plan", fnum(one["F1"].PlanPerHour), 1000, 1e-3)
	f.haulCycle(t, "F4", 60, 20_000, p.From.Add(130*time.Minute))
	all := fleetsOf(haulAll)
	if f4 := all["F4"]; len(all) != 3 || f4.Volume != 60 || f4.PlanPerHour != nil {
		t.Errorf("fleets of all = %+v, want F1, F3 and F4 without a plan", all)
	}
}

// A truck belongs to the group of its open fleet assignment, else to its own. The losses count for the share of the truck,
// a breakdown for the group it hauled for most.
func TestHaulWeights(t *testing.T) {
	f := newFixture(t)
	p := f.haulData(t)
	f.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-102', 'F1', $1)`, p.From)
	units := must[[]HaulUnitRow](t)(f.repo.HaulUnits(f.ctx))
	if i := slices.IndexFunc(units, func(u HaulUnitRow) bool { return u.UnitID == "DT-102" }); units[i].HaulGroup != mining.HaulInternal {
		t.Errorf("DT-102 = %+v, want the group of its fleet", units[i])
	}
	f.exec(t, `INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Mesin')`)
	f.exec(t, `INSERT INTO breakdown (unit_id, category_code, source, status, reported_at, resolved_at) VALUES ('DT-101', 'B01', 'tablet', 'resolved', $1, $2)`,
		p.From.Add(12*time.Hour), p.From.Add(16*time.Hour))
	f.stateLog(t, "DT-101", "delay", "D01", p.From.Add(16*time.Hour), p.From.Add(20*time.Hour))
	for view, want := range map[string]struct {
		hours float64
		count int32
	}{mining.HaulInternal: {3, 1}, mining.HaulExternal: {1, 0}, haulAll: {4, 1}} {
		o := must[OverviewDTO](t)(f.svc.Overview(f.ctx, p, view))
		if len(o.Constraints) != 2 {
			t.Fatalf("%s constraints = %+v", view, o.Constraints)
		}
		for _, c := range o.Constraints {
			approx(t, view+" "+*c.Key, float64(c.Hours), want.hours, 1e-9)
		}
		stats := must[BreakdownStatsDTO](t)(f.svc.BreakdownStats(f.ctx, p, view))
		eq(t, view+" breakdowns", stats.Summary.Count, want.count)
	}
}

// reports.service.test.ts 'site tanpa kelompok hauling': the haul tab is ignored on a site without groups.
func TestNoHaulGroups(t *testing.T) {
	f := newFixture(t)
	p := f.periodOf(t, testDay)
	o := must[OverviewDTO](t)(f.svc.Overview(f.ctx, p, mining.HaulInternal))
	prod := must[ProductionDTO](t)(f.svc.Production(f.ctx, p, mining.HaulInternal))
	fuel := must[FuelDTO](t)(f.svc.Fuel(f.ctx, p, mining.HaulInternal))
	book := must[ReportBookDTO](t)(f.svc.Report(f.ctx, typeProduction, p, mining.HaulInternal))
	if o.Haul != nil || prod.Haul != nil || fuel.Haul != nil || book.Haul != nil || book.Title != reportTitles[typeProduction] {
		t.Errorf("haul = %v %v %v %v %q, want null", o.Haul, prod.Haul, fuel.Haul, book.Haul, book.Title)
	}
}

// The `haul` query: a group, all, or anything else (also all); the report files take the group in their title and first
// sheets, P2H and overspeed stay every unit.
func TestHaulReportFiles(t *testing.T) {
	e := newHTTP(t)
	e.haulData(t)
	body := func(path string) string {
		t.Helper()
		rec := e.get(t, path+"?"+dayQuery, "dispatcher")
		if strings.Contains(path, "&") {
			t.Fatal("give the query as a second path part")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if b := body("/api/production"); !strings.Contains(b, `"haul":{"view":"all"},"units":[`) {
		t.Errorf("production %.300s", b)
	}
	for q, want := range map[string]string{"haul=external&": `"haul":{"view":"external"}`, "haul=x&": `"haul":{"view":"all"}`, "haul=&": `"haul":{"view":"all"}`} {
		if b := e.get(t, "/api/production?"+q+dayQuery, "dispatcher").Body.String(); !strings.Contains(b, want) {
			t.Errorf("%s: %.300s", q, b)
		}
	}
	for _, c := range []struct{ path, title, haul, sheets string }{
		{"production?haul=internal&", "Laporan Produksi Harian, Hauling internal", `"internal"`, "Plan vs aktual,Pencapaian per jam,Per fleet Coal,Harian 30 hari"},
		{"production?", "Laporan Produksi Harian", `"all"`, "Plan vs aktual,Pencapaian per jam,Per fleet Coal,Harian 30 hari"},
		{"fuel?haul=external&", "Laporan Fuel & Fuel Ratio, Hauling eksternal", `"external"`, "Plan vs aktual,Per unit,Fuel ratio fleet,Isi ulang"},
		{"timemodel?haul=external&", "Laporan Jam Kerja Unit, Hauling eksternal", `"external"`, "PA per unit,Model waktu per kelas"},
		{"p2h?haul=internal&", "Laporan P2H & Kesiapan Kerja", "null", "Ringkasan,P2H per operator"},
	} {
		rec := e.get(t, "/api/reports/"+c.path+dayQuery, "dispatcher")
		p := previewOf(t, rec)
		eq(t, c.path+" title", p.Data.Title, c.title)
		eq(t, c.path+" sheets", strings.Join(sheetNames(p), ","), c.sheets)
		if want := `"periodLabel":"2 Mar 2020","haul":` + c.haul + `,"sheets":[`; !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %.200s lacks %s", c.path, rec.Body, want)
		}
	}
	prod := e.get(t, "/api/reports/production?haul=internal&"+dayQuery, "dispatcher").Body.String()
	for _, want := range []string{
		`{"name":"Plan vs aktual","note":"Capaian dihitung terhadap plan sampai saat ini.","summary":true,"columns":[{"header":"Kelompok","key":"group","width":20}`,
		`{"group":"Hauling internal","actual":40,"plan":`,
		`{"t":"06.00","actual":40,"plan":`,
		`rata-rata per shift di periode ini. Plan bulanan klien dibagi ke fleet menurut kapasitasnya"`,
		`{"header":"Plan","key":"target","numFmt":"#,##0","width":12}`,
	} {
		if !strings.Contains(prod, want) {
			t.Errorf("production report lacks %s\n%.1500s", want, prod)
		}
	}
	csv := e.get(t, "/api/reports/fuel?haul=internal&format=csv&"+dayQuery, "dispatcher")
	if got := csv.Header().Get("Content-Disposition"); !strings.Contains(got, `"laporan-fuel-fuel-ratio-hauling-internal.csv"`) || !strings.Contains(csv.Body.String(), "Hauling internal") {
		t.Errorf("csv %q %.300s", got, csv.Body)
	}
	openBook(t, e.get(t, "/api/reports/production?haul=all&format=xlsx&"+dayQuery, "dispatcher"))
}
