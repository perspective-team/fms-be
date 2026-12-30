package report

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/weather"
)

// The hauling internal and external part of the reports (docs/03-domain-mining.md section 11 of the old repo). Production
// follows the group of the fleet of the cycle; the time and the fuel of a truck are split with mining.HaulWeights.

const (
	// haulAll is the tab of both groups; the other views are the groups themselves.
	haulAll = "all"
	// hourlyPointsMax is the longest period whose chart has a point per hour; a longer one has a point per production day.
	hourlyPointsMax = 26 * time.Hour
	// mainShare is the share from which a breakdown or a refuel, which cannot be split, belongs to a group.
	mainShare = 0.5
)

var haulGroups = []string{mining.HaulInternal, mining.HaulExternal}

// haulView is the haul tab of a query value: anything unknown is all (zod `.default('all').catch('all')`).
func haulView(v string) string {
	if slices.Contains(haulGroups, v) {
		return v
	}
	return haulAll
}

// siteFileConfig is loadSiteConfig(): the site file of the request, not the Pengaturan overrides.
func siteFileConfig(ctx context.Context) (siteconfig.Config, error) {
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return cfg, fmt.Errorf("report: site config: %w", err)
	}
	return cfg, nil
}

type haulGroup struct {
	group   string
	trips   []HaulTripRow
	plans   []mining.HaulPlan
	list    []mining.HaulWeight // never nil
	weights map[string]float64  // the same by unit id
}

func newHaulGroup(group string, trips []HaulTripRow, plans []mining.HaulPlan, haulers []mining.HaulUnit) haulGroup {
	g := haulGroup{group: group, weights: map[string]float64{}}
	dist := make([]mining.HaulTrips, len(trips))
	for i, t := range trips {
		dist[i] = mining.HaulTrips{UnitID: t.UnitID, Group: t.HaulGroup, DistanceM: t.DistanceM}
		if t.HaulGroup == group {
			g.trips = append(g.trips, t)
		}
	}
	for _, x := range plans {
		if x.Group == group {
			g.plans = append(g.plans, x)
		}
	}
	g.list = mining.HaulWeights(group, dist, haulers)
	for _, w := range g.list {
		g.weights[w.UnitID] = w.Weight
	}
	return g
}

// haulContext is the haul groups of a period in one view. Nil on a site without groups: its methods then answer for the
// whole site, so the reports stay as they were.
type haulContext struct {
	view         string
	groups       []haulGroup
	groupOfFleet map[string]string
	slots        []mining.PlanSlot
	end          time.Time
}

// one is the single group of the view, "" for the whole site.
func (h *haulContext) one() string {
	if h == nil || h.view == haulAll {
		return ""
	}
	return h.view
}

// unitWeights is the shares of the units in this view, nil for the whole site.
func (h *haulContext) unitWeights() []mining.HaulWeight {
	if h.one() == "" {
		return nil
	}
	return h.groups[0].list
}

// mainUnits is the units that hauled mostly for the group of the view, nil for the whole site.
func (h *haulContext) mainUnits() []string {
	if h.one() == "" {
		return nil
	}
	out := []string{}
	for _, w := range h.unitWeights() {
		if w.Weight >= mainShare {
			out = append(out, w.UnitID)
		}
	}
	return out
}

func (h *haulContext) viewDTO() *HaulViewDTO {
	if h == nil {
		return nil
	}
	return &HaulViewDTO{View: h.view}
}

// share is the part of the unit that counts in this view.
func (h *haulContext) share(unitID string) float64 {
	if h.one() == "" {
		return 1
	}
	return h.groups[0].weights[unitID]
}

// hasFleet tells whether the fleet shows in this view.
func (h *haulContext) hasFleet(id string) bool {
	return h.one() == "" || h.groupOfFleet[id] == h.view
}

// inView keeps the rows whose fleet shows in this view.
func inView[T any](h *haulContext, rows []T, fleetID func(T) string) []T {
	return slices.DeleteFunc(rows, func(r T) bool { return !h.hasFleet(fleetID(r)) })
}

// shareStatus and shareRain scale the seconds of each unit to its share; status rows of 0 seconds drop out.
func (h *haulContext) shareStatus(rows []StatusSecondsRow) []StatusSecondsRow {
	out := make([]StatusSecondsRow, 0, len(rows))
	for _, r := range rows {
		if r.Seconds *= h.share(r.UnitID); r.Seconds > 0 {
			out = append(out, r)
		}
	}
	return out
}

func (h *haulContext) shareRain(rows []weather.StandbyRow) []weather.StandbyRow {
	out := make([]weather.StandbyRow, len(rows))
	for i, r := range rows {
		r.Seconds *= h.share(r.UnitID)
		out[i] = r
	}
	return out
}

// planEnd is the end of the full plan: the running production day (or shift) counts to its end.
func planEnd(p Period, cal shift.Calendar) (time.Time, error) {
	switch p.Preset {
	case PresetCustom:
		return p.To, nil
	case PresetShift:
		return cal.At(p.From).End, nil
	}
	_, end, err := cal.ProductionDay(cal.At(p.To.Add(-time.Millisecond)).ShiftDate)
	return end, err
}

// hasGroups tells whether the site splits its hauling: a unit or a fleet has a group.
func hasGroups(units []HaulUnitRow, fleets map[string]string) bool {
	if slices.ContainsFunc(units, func(u HaulUnitRow) bool { return u.HaulGroup != "" }) {
		return true
	}
	for _, g := range fleets {
		if g != "" {
			return true
		}
	}
	return false
}

// HasHaulGroups is hasHaulGroups.
func (s *Service) HasHaulGroups(ctx context.Context) (bool, error) {
	units, err := s.repo.HaulUnits(ctx)
	if err != nil {
		return false, err
	}
	fleets, err := s.repo.FleetGroups(ctx)
	return hasGroups(units, fleets), err
}

// haulContext is haulContext of the old service, nil on a site without haul groups.
func (s *Service) haulContext(ctx context.Context, p Period, view string) (*haulContext, error) {
	units, err := s.repo.HaulUnits(ctx)
	if err != nil {
		return nil, err
	}
	fleets, err := s.repo.FleetGroups(ctx)
	if err != nil {
		return nil, err
	}
	if !hasGroups(units, fleets) {
		return nil, nil //nolint:nilnil // nil is the site without groups, see haulContext
	}
	trips, err := s.repo.HaulTrips(ctx, p.From, p.To)
	if err != nil {
		return nil, err
	}
	plans, err := s.repo.HaulPlans(ctx)
	if err != nil {
		return nil, err
	}
	h := &haulContext{view: view, groupOfFleet: fleets}
	if h.slots, h.end, err = periodSlots(ctx, p); err != nil {
		return nil, err
	}
	var haulers []mining.HaulUnit
	for _, u := range units {
		if mining.IsHauler(u.Cls) {
			haulers = append(haulers, mining.HaulUnit{UnitID: u.UnitID, Group: u.HaulGroup})
		}
	}
	for _, group := range haulGroups {
		if view == haulAll || view == group {
			h.groups = append(h.groups, newHaulGroup(group, trips, plans, haulers))
		}
	}
	return h, nil
}

// periodSlots is the plan hours of the period up to planEnd, and that end.
func periodSlots(ctx context.Context, p Period) ([]mining.PlanSlot, time.Time, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	end, err := planEnd(p, cal)
	if err != nil {
		return nil, end, fmt.Errorf("report: plan end: %w", err)
	}
	slots, err := planSlots(ctx, cal, p.From, end)
	return slots, end, err
}

func planSlots(ctx context.Context, cal shift.Calendar, from, to time.Time) ([]mining.PlanSlot, error) {
	cfg, err := siteFileConfig(ctx)
	if err != nil {
		return nil, err
	}
	slots, err := mining.PlanSlots(cal, from, to, cfg.Schedule.IshomaWindowMin())
	if err != nil {
		return nil, fmt.Errorf("report: plan slots: %w", err)
	}
	return slots, nil
}

// production is the planned tons of the groups of the view together in [from, to): one group without a plan is nil, not
// half a figure.
func (h *haulContext) production(slots []mining.PlanSlot, from, to time.Time) *float64 {
	total := 0.0
	for _, g := range h.groups {
		v := mining.PlanIn(g.plans, mining.PlanProduction, slots, from, to)
		if v == nil {
			return nil
		}
		total += *v
	}
	return &total
}

// groupReports is `groups` of haulReport: production, fuel, effective hours, fuel ratio and trucks per state per group.
func (h *haulContext) groupReports(p Period, status []StatusSecondsRow, fuel []FuelUnitRow) []HaulGroupDTO {
	periodS := max(1, p.To.Sub(p.From).Seconds())
	out := make([]HaulGroupDTO, len(h.groups))
	for i, g := range h.groups {
		seconds := func(want ...mining.UnitStatus) float64 {
			sum := 0.0
			for _, r := range status {
				if mining.IsHauler(r.Cls) && slices.Contains(want, mining.UnitStatus(r.Status)) {
					sum += float64(r.Seconds * g.weights[r.UnitID])
				}
			}
			return sum
		}
		figure := func(actual float64, metric func(mining.HaulPlan) *float64) HaulFigureDTO {
			return HaulFigureDTO{Actual: num(actual), Plan: HaulFigurePlanDTO{
				Now:  numPtr(mining.PlanIn(g.plans, metric, h.slots, p.From, p.To)),
				Full: numPtr(mining.PlanIn(g.plans, metric, h.slots, p.From, h.end)),
			}}
		}
		var ritase, ton, tonKm, liter float64
		for _, t := range g.trips {
			ritase += float64(t.Ritase)
			ton += t.Ton
			tonKm += t.TonKm
		}
		for _, f := range fuel {
			if mining.IsHauler(f.Cls) {
				liter += float64(f.UsedL * g.weights[f.UnitID])
			}
		}
		out[i] = HaulGroupDTO{
			Group: g.group, Ritase: num(ritase),
			Production: figure(ton, mining.PlanProduction),
			Fuel:       figure(liter, mining.PlanFuel),
			Ewh:        figure(seconds(mining.StatusOperating)/secondsPerHour, mining.PlanEWH),
			TonKm:      num(tonKm),
			FuelRatio: HaulRatioDTO{
				Actual: numPtr(mining.FuelRatio(liter, tonKm)), Plan: numPtr(mining.PlanFuelRatio(g.plans, h.slots, p.From, h.end)),
			},
			// the mean number of trucks per state over the period (unit hours over its length)
			Units: HaulUnitsDTO{
				Running:   num(seconds(mining.StatusOperating, mining.StatusDelay) / periodS),
				Breakdown: num(seconds(mining.StatusBreakdown, mining.StatusMaintenance) / periodS),
				Standby:   num(seconds(mining.StatusStandby) / periodS),
			},
		}
	}
	return out
}

// report is haulReport: the groups, and the plan and actual tons per hour, or per production day for a period over a day.
// hourly is the production of the view. Status and fuel are those of the whole site.
func (h *haulContext) report(p Period, status []StatusSecondsRow, fuel []FuelUnitRow, hourly []HourlyProductionRow) *HaulReportDTO {
	if h == nil {
		return nil
	}
	out := &HaulReportDTO{
		View: h.view, Daily: h.end.Sub(p.From) > hourlyPointsMax, Groups: h.groupReports(p, status, fuel), Points: []HaulPointDTO{},
	}
	hourOf := func(t time.Time) int64 { return t.UnixMilli() / msPerHour }
	volume := map[int64]float64{}
	for _, r := range hourly {
		volume[hourOf(r.Hour)] += r.Volume
	}
	date := ""
	for _, s := range h.slots {
		if !s.End.After(p.From) || !s.Start.Before(h.end) {
			continue
		}
		plan := h.production([]mining.PlanSlot{s}, p.From, h.end)
		if n := len(out.Points); n == 0 || !out.Daily || s.Date != date { // the slots are in time order: a day is one run
			out.Points = append(out.Points, HaulPointDTO{T: jsjson.Time(s.Start), Plan: ptr(num(0))})
			date = s.Date
		}
		cur := &out.Points[len(out.Points)-1]
		if cur.Plan == nil || plan == nil {
			cur.Plan = nil
		} else {
			cur.Plan = ptr(num(float64(*cur.Plan) + *plan))
		}
		if s.Start.Before(p.To) {
			actual := volume[hourOf(s.Start)]
			if cur.Actual != nil {
				actual += float64(*cur.Actual)
			}
			cur.Actual = ptr(num(actual))
		}
	}
	return out
}

// fleetPlans is haulFleetPlans: the plan of a group per working hour, split over its active fleets by their calibrated
// capacity, so the fleets add up to the plan of the client. A month without a plan is nil. In the view all, the fleets
// without a group stay in the list without a plan, so the list adds up to the production.
func (h *haulContext) fleetPlans(rows []FleetPlanRow, p Period) []FleetPlanRow {
	if h == nil {
		return rows
	}
	out := []FleetPlanRow{}
	for _, g := range h.groups {
		list, capacity := h.fleetsOf(rows, g.group), 0.0
		for _, f := range list {
			capacity += activeCapacity(f)
		}
		perHour := h.planPerHour(g, p)
		for _, f := range list {
			own := activeCapacity(f)
			f.PlanPerHour = nil
			if perHour != nil && capacity != 0 && f.IsActive {
				f.PlanPerHour = ptr((*perHour * own) / capacity)
			}
			out = append(out, f)
		}
	}
	if h.view == haulAll {
		for _, f := range h.fleetsOf(rows, "") {
			f.PlanPerHour = nil
			out = append(out, f)
		}
	}
	return out
}

func (h *haulContext) fleetsOf(rows []FleetPlanRow, group string) []FleetPlanRow {
	var out []FleetPlanRow
	for _, f := range rows {
		if h.groupOfFleet[f.FleetID] == group {
			out = append(out, f)
		}
	}
	return out
}

func activeCapacity(f FleetPlanRow) float64 {
	if f.IsActive && f.PlanPerHour != nil {
		return *f.PlanPerHour
	}
	return 0
}

// planPerHour is the planned tons of a group per working hour of the days the period touches, nil without a plan.
func (h *haulContext) planPerHour(g haulGroup, p Period) *float64 {
	from, hours := p.From, 0.0
	if len(h.slots) > 0 {
		from = h.slots[0].Start
	}
	for _, s := range h.slots {
		if s.Share > 0 {
			hours++
		}
	}
	total := mining.PlanIn(g.plans, mining.PlanProduction, h.slots, from, h.end)
	if total == nil || hours == 0 {
		return nil
	}
	return ptr(*total / hours)
}

// dailyPlans is dailyPlans: the planned tons per production day of the view in [from, to), the running day in full.
func (h *haulContext) dailyPlans(ctx context.Context, cal shift.Calendar, from, to time.Time) (map[string]*float64, error) {
	_, end, err := cal.ProductionDay(cal.At(to.Add(-time.Millisecond)).ShiftDate)
	if err != nil {
		return nil, fmt.Errorf("report: daily plans: %w", err)
	}
	slots, err := planSlots(ctx, cal, from, end)
	if err != nil {
		return nil, err
	}
	byDay := map[string][]mining.PlanSlot{}
	for _, s := range slots {
		byDay[s.Date] = append(byDay[s.Date], s)
	}
	out := make(map[string]*float64, len(byDay))
	for day, list := range byDay {
		out[day] = h.production(list, from, end)
	}
	return out, nil
}

// planTargets replaces the shift targets of the daily production by the plan of the haul groups. That plan is per group,
// not per material: it only fits when the site hauls one material.
func (h *haulContext) planTargets(ctx context.Context, cal shift.Calendar, daily []DailyProductionRow, from, to time.Time) error {
	if h == nil {
		return nil
	}
	plans, err := h.dailyPlans(ctx, cal, from, to)
	if err != nil {
		return err
	}
	one := !slices.ContainsFunc(daily, func(d DailyProductionRow) bool { return d.MaterialCode != daily[0].MaterialCode })
	for i := range daily {
		daily[i].Target = nil
		if one {
			daily[i].Target = plans[daily[i].Day]
		}
	}
	return nil
}

type fleetFuel struct{ liter, tonKm float64 }

// fuelPerFleet is fuelPerFleet: ton km and truck liters per fleet of the view; the liters of a truck are split over its
// fleets by loaded distance.
func (h *haulContext) fuelPerFleet(trips []FleetTripRow, units []FuelUnitRow) map[string]fleetFuel {
	used := make(map[string]float64, len(units))
	for _, u := range units {
		used[u.UnitID] = u.UsedL
	}
	total := map[string]float64{}
	for _, t := range trips {
		total[t.UnitID] += max(1, t.DistanceM)
	}
	out := map[string]fleetFuel{}
	for _, t := range trips {
		if g := h.groupOfFleet[t.FleetID]; g == "" || (h.view != haulAll && g != h.view) {
			continue
		}
		cur := out[t.FleetID]
		cur.liter += (used[t.UnitID] * max(1, t.DistanceM)) / total[t.UnitID]
		cur.tonKm += t.TonKm
		out[t.FleetID] = cur
	}
	return out
}

// targetRatio is the planned liters per ton km of the group of a fleet.
func (h *haulContext) targetRatio(fleetID string, p Period) *float64 {
	for _, g := range h.groups {
		if g.group == h.groupOfFleet[fleetID] {
			return mining.PlanFuelRatio(g.plans, h.slots, p.From, h.end)
		}
	}
	return nil
}

// shareFuelUsed scales the burned liters of each unit to its share; in the view of a group the units without fuel drop out.
func (h *haulContext) shareFuelUsed(units []FuelUnitRow) []FuelUnitRow {
	out := make([]FuelUnitRow, 0, len(units))
	for _, u := range units {
		u.UsedL *= h.share(u.UnitID)
		if h.one() == "" || u.UsedL > 0 {
			out = append(out, u)
		}
	}
	return out
}

// shareFuel scales the liters and hours of each unit to its share; a unit without a share drops out. The rate per hour
// stays the same.
func (h *haulContext) shareFuel(units []FuelUnitRow) []FuelUnitRow {
	out := make([]FuelUnitRow, 0, len(units))
	for _, u := range units {
		w := h.share(u.UnitID)
		if w == 0 {
			continue
		}
		u.InL *= w
		u.OutL *= w
		u.UsedL *= w
		u.EngineH *= w
		u.IdleH *= w
		u.IdleFuelL *= w
		out = append(out, u)
	}
	return out
}
