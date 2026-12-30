package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/weather"
)

const (
	msPerHour = 3_600_000
	// secondsPerHour turns seconds into hours.
	secondsPerHour = 3600
	// percent turns a fraction into percent.
	percent = 100
	// paretoMaxBars is the number of constraint bars of the overview (the 8th bar merges the rest).
	paretoMaxBars = 8
	// redisTimeout bounds the publish after an overspeed update (the old code had no limit).
	redisTimeout = 5 * time.Second
	// statusAcknowledged is the overspeed status that leaves the alert open.
	statusAcknowledged = "acknowledged"
	statusCoached      = "coached"
	// coachedNote is the activity note of a coached event without a note of its own.
	coachedNote = "Sudah dibina"
	// alertUpdated is the UI event of a resolved alert.
	alertUpdated        = "alert_updated"
	alertStatusResolved = "resolved"
	// defaultScore is the sort key of an operator without a score (`a.score ?? 100`).
	defaultScore = 100
	// defaultAvailability is the sort key of a unit without PA (`a.pa ?? 1`).
	defaultAvailability = 1
	// bdKeyPrefix and dcKeyPrefix start the pareto keys of breakdown categories and delay codes.
	bdKeyPrefix = "bd:"
	dcKeyPrefix = "dc:"
)

// errNoSite is returned when a report is asked without the site state of a request (shift calendar and zone).
var errNoSite = errors.New("report: no site state in the context")

// Service is the report reads of the control room (M:reports/reports.service.ts) and the overspeed patch. Safe for
// concurrent use. The reads run their queries one after another (the old code ran them in parallel with Promise.all).
type Service struct {
	repo     *Repository
	settings *settings.Service
	weather  *weather.Service
	rdb      redis.Cmdable
}

// NewService returns a Service. settings gives the effective config (fuel), weather the rain time (overview).
func NewService(repo *Repository, settings *settings.Service, weather *weather.Service, rdb redis.Cmdable) *Service {
	return &Service{repo: repo, settings: settings, weather: weather, rdb: rdb}
}

// calendarOf is the shift calendar of the request, the old process-wide schedule.
func calendarOf(ctx context.Context) (shift.Calendar, error) {
	cal := sitestate.From(ctx).Calendar
	if cal.Loc == nil {
		return cal, errNoSite
	}
	return cal, nil
}

// TargetShifts is targetShifts: the shifts that start inside [from, to) by the shift schedule, the base of the period target.
func TargetShifts(p Period, cal shift.Calendar) []TargetShift {
	var out []TargetShift
	for _, s := range cal.Between(p.From, p.To) {
		if s.Start.UnixMilli() >= p.From.UnixMilli() {
			out = append(out, TargetShift{ShiftDate: s.ShiftDate, ShiftCode: string(s.Code)})
		}
	}
	return out
}

// ---- seconds per status (timeModelBy) ----

// seconds is a StatusSeconds that keeps its keys in insertion order, like the JS object it ports.
type seconds = jsjson.Object[jsjson.Num]

func addSeconds(o *seconds, status string, v float64) {
	cur, _ := o.Get(status)
	o.Set(status, jsjson.Num(float64(cur)+v))
}

func secondsOf(o seconds, status string) float64 {
	v, _ := o.Get(status)
	return float64(v)
}

// statusMap is the mining.StatusSeconds of an ordered object.
func statusMap(o seconds) mining.StatusSeconds {
	m := mining.StatusSeconds{}
	for _, k := range o.Keys() {
		v, _ := o.Get(k)
		m[mining.UnitStatus(k)] = float64(v)
	}
	return m
}

// sumSeconds is sumStatusSeconds: key by key, in list and key order.
func sumSeconds(list []seconds) seconds {
	var out seconds
	for _, item := range list {
		for _, k := range item.Keys() {
			v, _ := item.Get(k)
			addSeconds(&out, k, float64(v))
		}
	}
	return out
}

type unitModel struct {
	unitID, cls string
	seconds     seconds
	model       mining.TimeModel
}

type classModel struct {
	cls     string
	seconds seconds
	model   mining.TimeModel
}

type timeModels struct {
	overall  mining.TimeModel
	perClass []classModel
	perUnit  []unitModel
}

func isProduction(cls string) bool { return mining.IsHauler(cls) || mining.IsLoader(cls) }

// timeModelBy is timeModelBy of the old service: the time model overall (hauler and loader units), per class and per
// unit. rainStandby is the standby seconds per unit inside the rain windows (S_hujan): UA does not count them.
func timeModelBy(rows []StatusSecondsRow, rainStandby []weather.StandbyRow) timeModels {
	type agg struct {
		cls string
		s   seconds
	}
	var order []string
	byUnit := map[string]*agg{}
	for _, r := range rows {
		a := byUnit[r.UnitID]
		if a == nil {
			a = &agg{cls: r.Cls}
			byUnit[r.UnitID] = a
			order = append(order, r.UnitID)
		}
		addSeconds(&a.s, r.Status, r.Seconds)
	}
	byClass := map[string][]seconds{}
	for _, id := range order {
		a := byUnit[id]
		byClass[a.cls] = append(byClass[a.cls], a.s)
	}
	rainOf := func(pick func(weather.StandbyRow) bool) float64 {
		var sum float64
		for _, r := range rainStandby {
			if pick(r) {
				sum += r.Seconds
			}
		}
		return sum
	}
	var prodLists []seconds
	for _, c := range slices.Concat(mining.HaulerClasses, mining.LoaderClasses) {
		prodLists = append(prodLists, byClass[c]...)
	}
	out := timeModels{overall: mining.ComputeTimeModel(
		statusMap(sumSeconds(prodLists)), rainOf(func(r weather.StandbyRow) bool { return isProduction(r.Cls) }),
	)}
	for _, cls := range mining.UnitClasses {
		list, ok := byClass[cls]
		if !ok {
			continue
		}
		s := sumSeconds(list)
		out.perClass = append(out.perClass, classModel{cls: cls, seconds: s, model: mining.ComputeTimeModel(
			statusMap(s), rainOf(func(r weather.StandbyRow) bool { return r.Cls == cls }),
		)})
	}
	for _, id := range order {
		a := byUnit[id]
		out.perUnit = append(out.perUnit, unitModel{unitID: id, cls: a.cls, seconds: a.s, model: mining.ComputeTimeModel(
			statusMap(a.s), rainOf(func(r weather.StandbyRow) bool { return r.UnitID == id }),
		)})
	}
	return out
}

func timeModelDTO(m mining.TimeModel) ReportTimeModelDTO {
	return ReportTimeModelDTO{
		W: num(m.W), S: num(m.S), R: num(m.R), T: num(m.T), Delay: num(m.Delay), Offline: num(m.Offline), EWH: num(m.EWH),
		SRain: num(m.SRain), PA: numPtr(m.PA), UA: numPtr(m.UA), EU: numPtr(m.EU),
	}
}

// stripRatio is stripRatio of the old domain: total waste over total product, null without product. Every material
// that is not waste counts as product.
func stripRatio(production []ReportOverviewMaterialDTO) *float64 {
	var waste, product float64
	for _, x := range production {
		if x.Kind == "waste" {
			waste += float64(x.Actual)
		} else {
			product += float64(x.Actual)
		}
	}
	if product > 0 {
		r := waste / product
		return &r
	}
	return nil
}

func fleetCycleDTOs(rows []FleetCycleRow) []ReportFleetCycleDTO {
	out := make([]ReportFleetCycleDTO, len(rows))
	for i, r := range rows {
		out[i] = ReportFleetCycleDTO{
			FleetID: r.FleetID, FleetName: r.FleetName, MaterialCode: r.MaterialCode, Ritase: r.Ritase, Volume: num(r.Volume),
			QueueLoadS: numPtr(r.QueueLoadS), LoadS: numPtr(r.LoadS), HaulS: numPtr(r.HaulS), QueueDumpS: num(r.QueueDumpS),
			DumpS: numPtr(r.DumpS), ReturnS: numPtr(r.ReturnS), TotalS: numPtr(r.TotalS), QueueHours: num(r.QueueHours),
		}
	}
	return out
}

// Overview is overview: the production, ratios, time model, constraints and fuel of the period (GET /api/reports/overview
// and the production and availability Excel reports). view is a haul group or haulAll; without haul groups it does nothing.
func (s *Service) Overview(ctx context.Context, p Period, view string) (OverviewDTO, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return OverviewDTO{}, err
	}
	cfg, err := siteFileConfig(ctx)
	if err != nil {
		return OverviewDTO{}, err
	}
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return OverviewDTO{}, err
	}
	rows, err := s.loadOverview(ctx, p, cal, haul)
	if err != nil {
		return OverviewDTO{}, err
	}
	prod, tgt, hourly, loss, bd, fuelFleet, mats, rain := rows.prod, rows.tgt, rows.hourly, rows.loss, rows.bd, rows.fuelFleet, rows.mats, rows.rain
	fleets := inView(haul, rows.fleets, func(r FleetCycleRow) string { return r.FleetID })
	fleetHourly := inView(haul, rows.fleetHourly, func(r FleetHourlyRow) string { return deref(r.FleetID) })
	fuelUnits := haul.shareFuelUsed(rows.fuelUnits)
	production, err := overviewProduction(cal, mats, prod, tgt)
	if err != nil {
		return OverviewDTO{}, err
	}
	fuelRatio := fuelRatioOf(production, fuelFleet)
	tm := timeModelBy(haul.shareStatus(rows.status), haul.shareRain(rain.Standby))
	constraints := constraintsOf(ctx, bd, loss)

	out := OverviewDTO{
		Period:         periodDTO(p),
		Haul:           haul.report(p, rows.status, rows.fuelUnits, hourly),
		Production:     production,
		StripRatio:     numPtr(stripRatio(production)),
		StripRatioPlan: num(cfg.Targets.StripRatioPlan),
		FuelRatio:      fuelRatio,
		AvailabilityTarget: ReportAvailabilityDTO{
			PA: num(cfg.Targets.AvailabilityPct.PA),
			UA: num(cfg.Targets.AvailabilityPct.UA), EU: num(cfg.Targets.AvailabilityPct.EU),
		},
		TimeModel:   timeModelDTO(tm.overall),
		TimeByClass: []ReportClassTimeDTO{},
		RainS:       num(jsmath.Round(rain.RainS)),
		Hourly:      make([]ReportHourlyDTO, len(hourly)),
		Fleets:      fleetCycleDTOs(fleets),
		FleetHourly: make([]ReportFleetHourDTO, len(fleetHourly)),
		Constraints: constraints,
		UnitModels:  []ReportUnitModelDTO{},
		Fuel:        ReportOverviewFuelDTO{Units: make([]ReportFuelUnitUsedDTO, len(fuelUnits))},
	}
	for _, t := range cfg.Targets.FuelRatio {
		out.FuelRatioTarget.Set(t.Code, num(t.Value))
	}
	for _, c := range tm.perClass {
		out.TimeByClass = append(out.TimeByClass, ReportClassTimeDTO{Cls: c.cls, Seconds: c.seconds, Model: timeModelDTO(c.model)})
	}
	fillOverviewLists(&out, tm, hourly, fleetHourly, fuelUnits)
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// lastShifts is the shift list of the fleet report: the shifts of the period that start inside it, those with the code of
// the last one, the last shift and its number of hour slots (nil and 0 without a shift).
func lastShifts(cal shift.Calendar, p Period) (shifts []shift.Info, last *shift.Info, slots int) {
	var all []shift.Info
	for _, sh := range cal.Between(p.From, p.To) {
		if sh.Start.UnixMilli() >= p.From.UnixMilli() {
			all = append(all, sh)
		}
	}
	if len(all) == 0 {
		return nil, nil, 0
	}
	last = &all[len(all)-1]
	for _, sh := range all {
		if sh.Code == last.Code {
			shifts = append(shifts, sh)
		}
	}
	return shifts, last, int(jsmath.Round(float64(last.End.UnixMilli()-last.Start.UnixMilli()) / msPerHour))
}

// fleetHourlyRows is the fleets with a ritase in the period or a plan (an active fleet without production still shows),
// each with its plan, its actual per hour slot, its volume and its biggest problem productivity.
func fleetHourlyRows(ctx context.Context, plans []FleetPlanRow, fleets []FleetCycleRow, rows []FleetSlotRow, loss []LossFleetRow, starts []time.Time, slots int, to time.Time) []ReportFleetHourlyDTO {
	l := i18n.LocaleFrom(ctx)
	out := []ReportFleetHourlyDTO{}
	for _, f := range plans {
		var c *FleetCycleRow
		if i := slices.IndexFunc(fleets, func(x FleetCycleRow) bool { return x.FleetID == f.FleetID }); i >= 0 {
			c = &fleets[i]
		}
		if c == nil && !(f.PlanPerHour != nil && *f.PlanPerHour > 0) {
			continue
		}
		var slotRows []mining.SlotRow
		for _, r := range rows {
			if r.FleetID == f.FleetID {
				slotRows = append(slotRows, mining.SlotRow{ShiftStart: r.ShiftStart, Slot: int(r.Slot), Volume: r.Volume})
			}
		}
		x := ReportFleetHourlyDTO{
			FleetID: f.FleetID, FleetName: f.FleetName, FrontName: f.FrontName, MaterialCode: f.MaterialCode,
			PlanPerHour: numPtr(f.PlanPerHour), Actual: []*jsjson.Num{},
		}
		if c != nil {
			x.MaterialCode, x.Volume = c.MaterialCode, num(c.Volume)
		}
		for _, v := range mining.PerHourSlots(slotRows, starts, slots, to) {
			x.Actual = append(x.Actual, numPtr(v))
		}
		if i := slices.IndexFunc(loss, func(t LossFleetRow) bool { return t.FleetID == f.FleetID }); i >= 0 {
			top := loss[i]
			x.Problem = ptr(i18n.Tr(ctx, "{0} ({1} jam)", i18n.TrData(ctx, top.Name), format.Number(l, top.Hours, 1)))
		}
		out = append(out, x)
	}
	return out
}

// FleetHourlyReport is fleetHourlyReport: the plan and the actual productivity per hour of the shift, the volume and the
// biggest problem productivity per fleet, one table per material. The hour columns follow the last shift of the period;
// the actual of hour i is the mean of hour i over every shift with that code in the period.
func (s *Service) FleetHourlyReport(ctx context.Context, p Period, view string) (FleetHourlyDTO, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	shifts, last, slots := lastShifts(cal, p)
	spans := make([]ShiftSpan, len(shifts))
	starts := make([]time.Time, len(shifts))
	for i, sh := range shifts {
		spans[i], starts[i] = ShiftSpan{Start: sh.Start, End: sh.End}, sh.Start
	}
	rows, err := s.repo.FleetShiftSlots(ctx, p.From, p.To, spans)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	plans, err := s.repo.FleetPlans(ctx)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	fleets, err := s.repo.CycleByFleet(ctx, p.From, p.To)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	loss, err := s.repo.LossByFleet(ctx, p.From, p.To)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	mats, err := s.repo.Materials(ctx)
	if err != nil {
		return FleetHourlyDTO{}, err
	}
	out := fleetHourlyRows(ctx, haul.fleetPlans(plans, p), fleets, rows, loss, starts, slots, p.To)
	res := FleetHourlyDTO{SlotLabels: []string{}, Materials: []ReportFleetMaterialDTO{}}
	if last != nil {
		res.Shift = &ReportShiftDTO{Name: last.Name, Start: jsjson.Time(last.Start)}
		res.SlotLabels = mining.HourSlotLabels(sitestate.DisplayLocation(ctx, cal.Loc), last.Start, slots)
	}
	for _, m := range mats {
		fl := []ReportFleetHourlyDTO{}
		for _, f := range out {
			if f.MaterialCode == m.Code {
				fl = append(fl, f)
			}
		}
		if len(fl) > 0 {
			res.Materials = append(res.Materials, ReportFleetMaterialDTO{Code: m.Code, Name: m.Name, Fleets: fl})
		}
	}
	return res, nil
}

// Production is production: units, fleets, the 30 day production, loading fronts and the suspect cycles of the period.
func (s *Service) Production(ctx context.Context, p Period, view string) (ProductionDTO, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return ProductionDTO{}, err
	}
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return ProductionDTO{}, err
	}
	group := haul.one()
	// 30 whole production days (the same as the 30d preset), not now - 30x24 h which cuts the first day. now - 1 ms: the
	// `to` of a custom period is the start of the next day, which is not part of it yet
	from30 := ResolvePeriod(ctx, PeriodQuery{Period: Preset30d}, p.To.Add(-time.Millisecond), cal).From
	units, err := s.repo.CyclesByUnit(ctx, p.From, p.To, group)
	if err != nil {
		return ProductionDTO{}, err
	}
	fleets, err := s.repo.CycleByFleet(ctx, p.From, p.To)
	if err != nil {
		return ProductionDTO{}, err
	}
	daily, err := s.repo.ProductionDaily(ctx, from30, p.To, group)
	if err != nil {
		return ProductionDTO{}, err
	}
	if err := haul.planTargets(ctx, cal, daily, from30, p.To); err != nil {
		return ProductionDTO{}, err
	}
	fronts, err := s.repo.FrontProduction(ctx, p.From, p.To, group)
	if err != nil {
		return ProductionDTO{}, err
	}
	sus, err := s.repo.Suspects(ctx, p.From, p.To, group)
	if err != nil {
		return ProductionDTO{}, err
	}
	mats, err := s.repo.Materials(ctx)
	if err != nil {
		return ProductionDTO{}, err
	}
	out := ProductionDTO{
		Period:   periodDTO(p),
		Haul:     haul.viewDTO(),
		Units:    unitCycleDTOs(units, haul),
		Fleets:   fleetCycleDTOs(inView(haul, fleets, func(r FleetCycleRow) string { return r.FleetID })),
		Daily:    dailyDTOs(daily, mats),
		Fronts:   make([]ReportFrontDTO, len(fronts)),
		Suspects: make([]ReportSuspectDTO, len(sus)),
	}
	for i, f := range fronts {
		out.Fronts[i] = ReportFrontDTO{FrontID: f.FrontID, FrontName: f.FrontName, Volume: num(f.Volume), MaterialCode: f.MaterialCode, Ritase: f.Ritase}
	}
	for i, r := range sus {
		out.Suspects[i] = ReportSuspectDTO{
			ID: r.ID, UnitID: r.UnitID, DumpEndAt: jsjson.Time(r.DumpEndAt), SuspectReason: r.SuspectReason, FleetID: r.FleetID,
			Payload: num(r.Payload),
		}
	}
	return out, nil
}

// unitCycleDTOs is `units` of production: the work hours are the part of the haul group, the ritase per hour follows them.
func unitCycleDTOs(units []UnitCycleRow, haul *haulContext) []ReportUnitCycleDTO {
	out := make([]ReportUnitCycleDTO, len(units))
	for i, u := range units {
		workH := u.WorkH * haul.share(u.UnitID)
		out[i] = ReportUnitCycleDTO{
			UnitID: u.UnitID, OperatorName: u.OperatorName, FleetID: u.FleetID, FrontName: u.FrontName,
			MaterialCode: u.MaterialCode, Ritase: u.Ritase, Volume: num(u.Volume), AvgPayload: num(u.AvgPayload),
			AvgCycleS: numPtr(u.AvgCycleS), AvgQueueS: numPtr(u.AvgQueueS), WorkH: num(workH),
		}
		if workH > 0 {
			out[i].RitPerHour = ptr(num(float64(u.Ritase) / workH))
		}
	}
	return out
}

// dailyDTOs is `daily` with the material name of each code, the code when the material is gone (`nameOf.get(c) ?? c`).
func dailyDTOs(daily []DailyProductionRow, mats []Material) []ReportDailyDTO {
	nameOf := make(map[string]string, len(mats))
	for _, m := range mats {
		nameOf[m.Code] = m.Name
	}
	out := make([]ReportDailyDTO, len(daily))
	for i, d := range daily {
		name, ok := nameOf[d.MaterialCode]
		if !ok {
			name = d.MaterialCode
		}
		out[i] = ReportDailyDTO{
			Day: d.Day, MaterialCode: d.MaterialCode, Volume: num(d.Volume), Ritase: d.Ritase, Target: numPtr(d.Target), MaterialName: name,
		}
	}
	return out
}

// UnitCycles is unitCycles: the 500 latest cycles of one unit in the period.
func (s *Service) UnitCycles(ctx context.Context, unitID string, p Period, view string) ([]ReportUnitCycleItemDTO, error) {
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.CyclesForUnit(ctx, unitID, p.From, p.To, haul.one())
	if err != nil {
		return nil, err
	}
	out := make([]ReportUnitCycleItemDTO, len(rows))
	for i, c := range rows {
		out[i] = ReportUnitCycleItemDTO{
			ID: c.ID, DumpEndAt: jsjson.Time(c.DumpEndAt), FleetID: c.FleetID, FrontName: c.FrontName, Payload: num(c.Payload),
			PayloadSource: c.PayloadSource, QueueLoadS: c.QueueLoadS, LoadS: c.LoadS, HaulS: c.HaulS, DumpS: c.DumpS,
			ReturnS: c.ReturnS, TotalS: c.TotalS, Status: c.Status, SuspectReason: c.SuspectReason, Source: c.Source,
		}
	}
	return out, nil
}

// Fuel is fuel: the fuel per unit and per fleet and the refuel events of the period. The reconciliation threshold and the
// fuel ratio targets come from the effective config (site.json plus Pengaturan). On a site with haul groups the ratio is
// liters per ton km against the monthly plan, and view keeps one group.
func (s *Service) Fuel(ctx context.Context, p Period, view string) (FuelDTO, error) {
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return FuelDTO{}, err
	}
	cfg, err := s.settings.EffectiveConfig(ctx)
	if err != nil {
		return FuelDTO{}, fmt.Errorf("report: effective config: %w", err)
	}
	allUnits, err := s.repo.FuelByUnit(ctx, p.From, p.To)
	if err != nil {
		return FuelDTO{}, err
	}
	units := haul.shareFuel(allUnits)
	fleets, err := s.repo.FuelByFleet(ctx, p.From, p.To)
	if err != nil {
		return FuelDTO{}, err
	}
	refuels, err := s.repo.Refuels(ctx, p.From, p.To, nil)
	if err != nil {
		return FuelDTO{}, err
	}
	mats, err := s.repo.Materials(ctx)
	if err != nil {
		return FuelDTO{}, err
	}
	threshold := cfg.Rules.Fuel.RefuelReconciliationPct
	out := FuelDTO{Period: periodDTO(p), Threshold: num(threshold)}
	var perFleet map[string]fleetFuel
	if haul != nil {
		trips, err := s.repo.FleetTrips(ctx, p.From, p.To)
		if err != nil {
			return FuelDTO{}, err
		}
		perFleet = haul.fuelPerFleet(trips, allUnits)
		fleets = slices.DeleteFunc(fleets, func(f FuelFleetRow) bool { _, ok := perFleet[f.FleetID]; return !ok })
		// a refuel cannot be split: it belongs to the group its truck hauled for most
		refuels = slices.DeleteFunc(refuels, func(r RefuelRow) bool { return haul.share(r.UnitID) < mainShare })
		out.Haul = &HaulFuelDTO{View: haul.view, Groups: haul.groupReports(p, nil, allUnits)}
	}
	out.Units, out.Refuels = fuelUnitDTOs(units), refuelDTOs(refuels, threshold)
	out.Fleets = make([]ReportFuelFleetDTO, len(fleets))
	for i, f := range fleets {
		x := ReportFuelFleetDTO{
			FleetID: f.FleetID, MaterialCode: f.MaterialCode, Volume: num(f.Volume), Liter: num(f.Liter),
			MaterialName: f.MaterialCode, MaterialUnit: "BCM", Ratio: numPtr(mining.FuelRatio(f.Liter, f.Volume)),
		}
		if j := slices.IndexFunc(mats, func(m Material) bool { return m.Code == f.MaterialCode }); j >= 0 {
			x.MaterialName, x.MaterialUnit = mats[j].Name, mats[j].Unit
		}
		if haul != nil {
			own := perFleet[f.FleetID]
			x.Liter, x.TonKm, x.Ratio = num(own.liter), ptr(num(own.tonKm)), numPtr(mining.FuelRatio(own.liter, own.tonKm))
			x.Target = numPtr(haul.targetRatio(f.FleetID, p))
		} else if j := slices.IndexFunc(cfg.Targets.FuelRatio, func(t siteconfig.Target) bool { return t.Code == f.MaterialCode }); j >= 0 {
			x.Target = numPtr(&cfg.Targets.FuelRatio[j].Value)
		}
		out.Fleets[i] = x
	}
	return out, nil
}

// fuelUnitDTOs adds the liters per hour and its deviation from the standard of the model to each unit.
func fuelUnitDTOs(units []FuelUnitRow) []ReportFuelUnitDTO {
	out := make([]ReportFuelUnitDTO, len(units))
	for i, u := range units {
		x := ReportFuelUnitDTO{
			UnitID: u.UnitID, Cls: u.Cls, ModelID: u.ModelID, InL: num(u.InL), OutL: num(u.OutL), UsedL: num(u.UsedL),
			EngineH: num(u.EngineH), IdleH: num(u.IdleH), IdleFuelL: num(u.IdleFuelL), StandardLph: numPtr(u.StandardLph),
		}
		if u.EngineH > 0 {
			rate := u.UsedL / u.EngineH
			x.RateLph = numPtr(&rate)
			if u.StandardLph != nil && *u.StandardLph != 0 { // `rate != null && u.standardLph`: 0 and null both skip
				std := *u.StandardLph
				x.DeviationPct = numPtr(ptr(((rate - std) / std) * percent))
			}
		}
		out[i] = x
	}
	return out
}

func refuelDTOs(refuels []RefuelRow, threshold float64) []ReportRefuelDTO {
	out := make([]ReportRefuelDTO, len(refuels))
	for i, r := range refuels {
		flagged := r.DeviationPct != nil && math.Abs(*r.DeviationPct) > threshold
		out[i] = ReportRefuelDTO{
			ID: r.ID, UnitID: r.UnitID, Ts: jsjson.Time(r.Ts), Liters: num(r.Liters), Hm: numPtr(r.Hm),
			ConsumedSincePrevL: numPtr(r.ConsumedSincePrevL), DeviationPct: numPtr(r.DeviationPct), Source: r.Source,
			Fuelman: r.Fuelman, Flagged: flagged,
		}
	}
	return out
}

// FuelUnitHourly is fuelUnitHourly: the fuel_hourly rows of one unit with the fuel rate per hour.
func (s *Service) FuelUnitHourly(ctx context.Context, unitID string, p Period) ([]ReportFuelHourDTO, error) {
	rows, err := s.repo.FuelHourlyUnit(ctx, unitID, p.From, p.To)
	if err != nil {
		return nil, err
	}
	out := make([]ReportFuelHourDTO, len(rows))
	for i, h := range rows {
		out[i] = ReportFuelHourDTO{
			Hour: jsjson.Time(h.Hour), UsedL: num(h.UsedL), RateLph: numPtr(mining.FuelRateLph(h.UsedL, float64(h.EngineS))),
			IdleFuelL: num(h.IdleFuelL),
		}
	}
	return out, nil
}

// Safety is safety: the overspeed events, the safety score per operator, the zone violations and the fatigue alerts of
// the period, the operators worst first.
func (s *Service) Safety(ctx context.Context, p Period) (SafetyDTO, error) {
	events, err := s.repo.Overspeeds(ctx, p.From, p.To, nil)
	if err != nil {
		return SafetyDTO{}, err
	}
	ops, err := s.repo.OperatorSafety(ctx, p.From, p.To)
	if err != nil {
		return SafetyDTO{}, err
	}
	violations, err := s.repo.ZoneViolations(ctx, p.From, p.To)
	if err != nil {
		return SafetyDTO{}, err
	}
	fatigue, err := s.repo.FatigueEvents(ctx, p.From, p.To, nil)
	if err != nil {
		return SafetyDTO{}, err
	}
	out := SafetyDTO{
		Period:     periodDTO(p),
		Events:     make([]ReportOverspeedDTO, len(events)),
		Operators:  make([]ReportOperatorSafetyDTO, len(ops)),
		Violations: make([]ReportZoneViolationDTO, len(violations)),
		Fatigue:    make([]ReportFatigueDTO, len(fatigue)),
	}
	for i, e := range events {
		out.Events[i] = ReportOverspeedDTO{
			ID: e.ID, UnitID: e.UnitID, OperatorID: e.OperatorID, OperatorName: e.OperatorName, StartedAt: jsjson.Time(e.StartedAt),
			DurationS: e.DurationS, MaxSpeedKmh: num(float64(e.MaxSpeedKmh)), SpeedLimitKmh: e.SpeedLimitKmh, Severity: e.Severity,
			LocationLabel: e.LocationLabel, Lon: num(e.Lon), Lat: num(e.Lat), Status: e.Status, Notes: e.Notes, HandledBy: e.HandledBy,
		}
		switch mining.Severity(e.Severity) {
		case mining.SeverityMinor:
			out.Counts.Minor++
		case mining.SeverityMajor:
			out.Counts.Major++
		case mining.SeverityCritical:
			out.Counts.Critical++
		}
	}
	for i, o := range ops {
		x := ReportOperatorSafetyDTO{
			OperatorID: o.OperatorID, Name: o.Name, Crew: o.Crew, Minor: o.Minor, Major: o.Major, Critical: o.Critical, WorkH: num(o.WorkH),
			Score: numPtr(mining.SafetyScore(mining.SeverityCounts{Minor: float64(o.Minor), Major: float64(o.Major), Critical: float64(o.Critical)}, max(o.WorkH, 1))),
		}
		if o.WorkH > 0 {
			x.Per100h = num(float64(o.Minor+o.Major+o.Critical) * 100 / o.WorkH)
		}
		out.Operators[i] = x
	}
	slices.SortStableFunc(out.Operators, func(a, b ReportOperatorSafetyDTO) int {
		return cmp.Compare(orDefault(a.Score, defaultScore), orDefault(b.Score, defaultScore))
	})
	for i, v := range violations {
		out.Violations[i] = ReportZoneViolationDTO{
			ID: v.ID, UnitID: v.UnitID, Title: v.Title, LocationLabel: v.LocationLabel, CreatedAt: jsjson.Time(v.CreatedAt), Status: v.Status,
		}
	}
	for i, f := range fatigue {
		out.Fatigue[i] = ReportFatigueDTO{
			ID: f.ID, UnitID: f.UnitID, OperatorName: f.OperatorName, Severity: f.Severity, LocationLabel: f.LocationLabel,
			CreatedAt: jsjson.Time(f.CreatedAt), Status: f.Status,
		}
	}
	return out, nil
}

// orDefault is `x ?? def` of a nullable number.
func orDefault(n *jsjson.Num, def float64) float64 {
	if n == nil {
		return def
	}
	return float64(*n)
}

// BreakdownStats is breakdownStats: breakdowns per category, MTTR, response time, MTBF and the PA, UA, EWH and breakdown hours
// per production unit (worst PA first). UA leaves out the standby in rain hours, like the overview.
func (s *Service) BreakdownStats(ctx context.Context, p Period, view string) (BreakdownStatsDTO, error) {
	haul, err := s.haulContext(ctx, p, view)
	if err != nil {
		return BreakdownStatsDTO{}, err
	}
	stats, err := s.repo.BreakdownStats(ctx, p.From, p.To, haul.mainUnits())
	if err != nil {
		return BreakdownStatsDTO{}, err
	}
	status, err := s.repo.StatusSecondsByUnit(ctx, p.From, p.To)
	if err != nil {
		return BreakdownStatsDTO{}, err
	}
	rain, err := s.weather.Rain(ctx, p.From, p.To, nil)
	if err != nil {
		return BreakdownStatsDTO{}, err
	}
	tm := timeModelBy(haul.shareStatus(status), haul.shareRain(rain.Standby))
	var opH float64
	perUnit := []ReportBreakdownUnitDTO{}
	for _, u := range tm.perUnit {
		if !isProduction(u.cls) {
			continue
		}
		opH += u.model.W / secondsPerHour
		perUnit = append(perUnit, ReportBreakdownUnitDTO{
			UnitID: u.unitID, Cls: u.cls, PA: numPtr(u.model.PA), UA: numPtr(u.model.UA), EwhH: num(u.model.EWH / secondsPerHour),
			BreakdownH: num((secondsOf(u.seconds, string(mining.StatusBreakdown)) + secondsOf(u.seconds, string(mining.StatusMaintenance))) / secondsPerHour),
		})
	}
	slices.SortStableFunc(perUnit, func(a, b ReportBreakdownUnitDTO) int {
		return cmp.Compare(orDefault(a.PA, defaultAvailability), orDefault(b.PA, defaultAvailability))
	})
	out := BreakdownStatsDTO{
		Period:     periodDTO(p),
		Categories: make([]ReportBreakdownCategoryDTO, len(stats.Categories)),
		Summary: ReportBreakdownSummaryDTO{
			Count: stats.Summary.Count, MttrMin: numPtr(stats.Summary.MttrMin), ResponseMin: numPtr(stats.Summary.ResponseMin),
		},
		PerUnit: perUnit,
	}
	for i, c := range stats.Categories {
		out.Categories[i] = ReportBreakdownCategoryDTO{Code: c.Code, Name: c.Name, Count: c.Count, Hours: num(c.Hours)}
	}
	if stats.Summary.Count > 0 {
		out.MtbfH = numPtr(ptr(opH / float64(stats.Summary.Count)))
	}
	return out, nil
}

// OverspeedPatch is the body of the overspeed update: the new status and an optional note.
type OverspeedPatch struct {
	Status string
	Notes  *string
}

// alertUpdatedData is `data` of the alert_updated UI event the update publishes.
type alertUpdatedData struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// UpdateOverspeed is updateOverspeed: the safety team marks an overspeed event as acknowledged, coached or closed, with a
// note. The event, its alert and the activity row are saved together or not at all (issue #44); every status but
// acknowledged also resolves the alert, and the UI gets alert_updated after the commit. A missing event is a 404 and
// nothing is written.
func (s *Service) UpdateOverspeed(ctx context.Context, id int64, in OverspeedPatch, userID string, at time.Time) error {
	u := OverspeedUpdate{ID: id, Status: in.Status, Notes: in.Notes, UserID: userID, At: at, ResolveAlert: in.Status != statusAcknowledged}
	if u.ResolveAlert {
		u.AlertNote = in.Notes
		if u.AlertNote == nil && in.Status == statusCoached {
			u.AlertNote = ptr(coachedNote)
		}
	}
	found, alertID, err := s.repo.UpdateOverspeed(ctx, u)
	if err != nil {
		return err
	}
	if !found {
		return apperr.NotFound(ctx, i18n.Tr(ctx, "Kejadian overspeed"))
	}
	if alertID == nil {
		return nil
	}
	pubCtx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	ev := realtime.Event{Type: alertUpdated, Data: alertUpdatedData{ID: *alertID, Status: alertStatusResolved}}
	if err := realtime.Publish(pubCtx, s.rdb, ev, ""); err != nil {
		return fmt.Errorf("report: publish %s: %w", alertUpdated, err)
	}
	return nil
}

// overviewRows are the query results of one overview.
type overviewRows struct {
	prod        []MaterialProductionRow
	tgt         []ShiftTargetRow
	hourly      []HourlyProductionRow
	fleets      []FleetCycleRow
	status      []StatusSecondsRow
	loss        []LossReasonRow
	bd          []BreakdownHoursRow
	fuelFleet   []FuelFleetRow
	mats        []Material
	fuelUnits   []FuelUnitRow
	fleetHourly []FleetHourlyRow
	rain        weather.RainTime
}

// loadOverview runs the queries of overview, one after another.
func (s *Service) loadOverview(ctx context.Context, p Period, cal shift.Calendar, haul *haulContext) (overviewRows, error) {
	var o overviewRows
	var err error
	r, group, weights := s.repo, haul.one(), haul.unitWeights()
	steps := []func() error{
		func() (e error) { o.prod, e = r.ProductionByMaterial(ctx, p.From, p.To, group); return },
		func() (e error) { o.tgt, e = r.ShiftTargets(ctx, TargetShifts(p, cal)); return },
		func() (e error) { o.hourly, e = r.ProductionHourly(ctx, p.From, p.To, group); return },
		func() (e error) { o.fleets, e = r.CycleByFleet(ctx, p.From, p.To); return },
		func() (e error) { o.status, e = r.StatusSecondsByUnit(ctx, p.From, p.To); return },
		func() (e error) { o.loss, e = r.LossByReason(ctx, p.From, p.To, weights); return },
		func() (e error) { o.bd, e = r.BreakdownHoursByCategory(ctx, p.From, p.To, weights); return },
		func() (e error) { o.fuelFleet, e = r.FuelByFleet(ctx, p.From, p.To); return },
		func() (e error) { o.mats, e = r.Materials(ctx); return },
		func() (e error) { o.fuelUnits, e = r.FuelByUnit(ctx, p.From, p.To); return },
		func() (e error) { o.fleetHourly, e = r.RitaseHourlyByFleet(ctx, p.From, p.To); return },
		func() (e error) { o.rain, e = s.weather.Rain(ctx, p.From, p.To, nil); return },
	}
	for _, step := range steps {
		if err = step(); err != nil {
			return overviewRows{}, err
		}
	}
	return o, nil
}

// overviewProduction lists the materials that have an actual, a target or a ritase in the period (active or not), in sort
// then code order, with the target of the period and the target per hour of the shifts it covers.
func overviewProduction(cal shift.Calendar, mats []Material, prod []MaterialProductionRow, tgt []ShiftTargetRow) ([]ReportOverviewMaterialDTO, error) {
	production := []ReportOverviewMaterialDTO{}
	for _, m := range mats {
		var hours, target float64
		rows := 0
		for _, t := range tgt {
			if t.MaterialCode != m.Code {
				continue
			}
			rows++
			sh, err := cal.ByDate(t.ShiftDate, shift.Code(t.ShiftCode))
			if err != nil {
				return nil, fmt.Errorf("report: target shift: %w", err)
			}
			hours += float64(sh.End.UnixMilli()-sh.Start.UnixMilli()) / msPerHour
			target += t.Target
		}
		var actual float64
		var ritase int32
		if i := slices.IndexFunc(prod, func(x MaterialProductionRow) bool { return x.MaterialCode == m.Code }); i >= 0 {
			actual, ritase = prod[i].Volume, prod[i].Ritase
		}
		if actual <= 0 && target <= 0 && ritase <= 0 {
			continue
		}
		x := ReportOverviewMaterialDTO{
			MaterialCode: m.Code, Name: m.Name, Unit: m.Unit, Kind: m.Kind, Color: m.Color,
			Actual: num(actual), Target: num(target), Ritase: ritase,
		}
		if rows > 0 && hours > 0 {
			x.TargetPerHour = numPtr(ptr(target / hours))
		}
		production = append(production, x)
	}
	return production, nil
}

// fuelRatioOf is the fuel ratio per material of the production list.
func fuelRatioOf(production []ReportOverviewMaterialDTO, fuelFleet []FuelFleetRow) jsjson.Object[*jsjson.Num] {
	fuelRatio := jsjson.Object[*jsjson.Num]{}
	for _, x := range production {
		var liters, volume float64
		for _, f := range fuelFleet {
			if f.MaterialCode == x.MaterialCode {
				liters += f.Liter
				volume += f.Volume
			}
		}
		fuelRatio.Set(x.MaterialCode, numPtr(mining.FuelRatio(liters, volume)))
	}
	return fuelRatio
}

// constraintsOf is the pareto of the constraints (unit hours): breakdown per category, standby and delay per reason (the
// queues are already recorded by the worker as delays with a reason, so they are not counted again from the cycles).
func constraintsOf(ctx context.Context, bd []BreakdownHoursRow, loss []LossReasonRow) []ReportConstraintDTO {
	var items []mining.ParetoInput
	for _, b := range bd {
		key := bdKeyPrefix + b.Code
		items = append(items, mining.ParetoInput{Label: i18n.Tr(ctx, "Breakdown: {0}", i18n.TrData(ctx, b.Category)), Key: &key, Hours: b.Hours})
	}
	for _, l := range loss {
		key := dcKeyPrefix + l.ReasonCode
		items = append(items, mining.ParetoInput{Label: i18n.TrData(ctx, l.Name), Key: &key, Hours: l.Hours})
	}
	out := []ReportConstraintDTO{}
	for _, c := range mining.Pareto(items, paretoMaxBars, i18n.Tr(ctx, "Kendala lain")) {
		out = append(out, ReportConstraintDTO{Label: c.Label, Key: c.Key, Hours: num(c.Hours), CumPct: num(c.CumPct)})
	}
	return out
}

// fillOverviewLists fills the list fields of the overview: hourly, fleetHourly, the unit models and the fuel per unit.
func fillOverviewLists(out *OverviewDTO, tm timeModels, hourly []HourlyProductionRow, fleetHourly []FleetHourlyRow, fuelUnits []FuelUnitRow) {
	for i, h := range hourly {
		out.Hourly[i] = ReportHourlyDTO{Hour: jsjson.Time(h.Hour), MaterialCode: h.MaterialCode, Volume: num(h.Volume), Ritase: h.Ritase}
	}
	for i, h := range fleetHourly {
		out.FleetHourly[i] = ReportFleetHourDTO{Hour: jsjson.Time(h.Hour), FleetID: deref(h.FleetID), Ritase: h.Ritase}
	}
	// detail of the PA/UA/EU cards: production units (hauler and loader), the same as the combined figure
	for _, u := range tm.perUnit {
		if isProduction(u.cls) {
			out.UnitModels = append(out.UnitModels, ReportUnitModelDTO{
				UnitID: u.unitID, Cls: u.cls, PA: numPtr(u.model.PA), UA: numPtr(u.model.UA),
				EU: numPtr(u.model.EU), EWH: num(u.model.EWH),
			})
		}
	}
	var totalL float64
	for i, u := range fuelUnits {
		totalL += u.UsedL
		out.Fuel.Units[i] = ReportFuelUnitUsedDTO{UnitID: u.UnitID, Cls: u.Cls, UsedL: num(u.UsedL)}
	}
	out.Fuel.TotalL = num(totalL)
}
