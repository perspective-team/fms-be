package unit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/perspective-team/fms-be/internal/attendance"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	secondsPerHour   = 3600
	secondsPerMinute = 60
	msPerSecond      = 1000
)

// loaderOf is the class check of every tab: 404 for an unknown unit, else whether the unit is a loader (excavator or
// wheel loader), which is rated by the cycles it loaded.
func (s *Service) loaderOf(ctx context.Context, id string) (bool, error) {
	cls, found, err := s.repo.Class(ctx, id)
	if err != nil {
		return false, err
	}
	if !found {
		return false, notFound(ctx, id)
	}
	return mining.IsLoader(cls), nil
}

// seconds is Math.round((to - from) / 1000) on JS Dates.
func seconds(from, to int64) jsjson.Num { return num(jsmath.Round(float64(to-from) / msPerSecond)) }

// production is unitProduction with the cycle limit of the site (rules.ritase.max_cycle_min, 10 hours at mbma).
func (s *Service) production(ctx context.Context, id string, r Range, asLoader bool) (Production, error) {
	cfg, err := siteconfig.Load(sitestate.From(ctx).Profile)
	if err != nil {
		return Production{}, err
	}
	return s.repo.UnitProduction(ctx, id, r.From, r.To, asLoader, cfg.Rules.Ritase.MaxCycleMin*secondsPerMinute)
}

// Performance is unitPerformance: ritase, volume, cycle phases, the time model and the hours of a unit in a period. A
// loader has no ritase and no phases (its volume is what it loaded).
func (s *Service) Performance(ctx context.Context, id string, r Range) (UnitPerformanceDTO, error) {
	asLoader, err := s.loaderOf(ctx, id)
	if err != nil {
		return UnitPerformanceDTO{}, err
	}
	prod, err := s.production(ctx, id, r, asLoader)
	if err != nil {
		return UnitPerformanceDTO{}, err
	}
	totals, err := s.repo.StateTotals(ctx, id, r.From, r.To)
	if err != nil {
		return UnitPerformanceDTO{}, err
	}
	daily := []DailyRow{}
	if r.Key == report.Preset7d || r.Key == report.Preset30d {
		if daily, err = s.repo.Daily(ctx, id, r.From, r.To, asLoader); err != nil {
			return UnitPerformanceDTO{}, err
		}
	}
	wet, err := s.weather.Rain(ctx, r.From, r.To, &id)
	if err != nil {
		return UnitPerformanceDTO{}, err
	}
	sec := mining.StatusSeconds{}
	for _, t := range totals {
		sec[mining.UnitStatus(t.Status)] = t.Seconds
	}
	// standby in rain hours does not lower UA, same as the overview
	rainStandby := 0.0
	if len(wet.Standby) > 0 {
		rainStandby = wet.Standby[0].Seconds
	}
	m := mining.ComputeTimeModel(sec, rainStandby)
	out := UnitPerformanceDTO{
		Period: periodDTO(r), AsLoader: asLoader, MaterialUnit: prod.MaterialUnit, Volume: num(prod.Volume), AvgCycleS: numPtr(prod.AvgCycleS),
		Model: UnitTimeModelDTO{PA: numPtr(m.PA), UA: numPtr(m.UA), EU: numPtr(m.EU), EWH: num(m.EWH)},
		Hours: UnitHoursDTO{Operating: num(sec[mining.StatusOperating]), Delay: num(m.Delay), Standby: num(m.S), Breakdown: num(m.R)},
		Daily: make([]UnitDailyDTO, len(daily)),
	}
	if !asLoader {
		out.Ritase = &prod.Ritase
		if m.W > 0 {
			out.RitPerHour = ptr(num(float64(prod.Ritase) / (m.W / secondsPerHour)))
		}
		out.Phases = &UnitPhasesDTO{
			QueueLoadS: numPtr(prod.QueueLoadS), LoadS: numPtr(prod.LoadS), HaulS: numPtr(prod.HaulS),
			QueueDumpS: numPtr(prod.QueueDumpS), DumpS: numPtr(prod.DumpS), ReturnS: numPtr(prod.ReturnS),
		}
	}
	for i, d := range daily {
		out.Daily[i] = UnitDailyDTO{Date: string(d.Date), Ritase: d.Ritase, Volume: num(d.Volume)}
	}
	return out, nil
}

// storedP2H reads the p2h jsonb of a session; SQL NULL and a JSON null are both "no P2H".
func storedP2H(raw json.RawMessage) (*attendance.RawP2h, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil //nolint:nilnil // nil means no P2H
	}
	var p attendance.RawP2h
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("unit: stored p2h: %w", err)
	}
	return &p, nil
}

// Safety is unitSafety: the overspeed events, fatigue alerts and operator sessions (with P2H and fit check) of the unit.
func (s *Service) Safety(ctx context.Context, id string, r Range) (UnitSafetyDTO, error) {
	if _, err := s.loaderOf(ctx, id); err != nil {
		return UnitSafetyDTO{}, err
	}
	over, err := s.reports.Overspeeds(ctx, r.From, r.To, &id)
	if err != nil {
		return UnitSafetyDTO{}, err
	}
	fat, err := s.reports.FatigueEvents(ctx, r.From, r.To, &id)
	if err != nil {
		return UnitSafetyDTO{}, err
	}
	sess, err := s.repo.Sessions(ctx, id, r.From, r.To)
	if err != nil {
		return UnitSafetyDTO{}, err
	}
	out := UnitSafetyDTO{
		Period:     periodDTO(r),
		Overspeeds: make([]UnitOverspeedDTO, len(over)),
		Fatigue:    make([]UnitFatigueDTO, len(fat)),
		Sessions:   make([]UnitSessionDTO, len(sess)),
	}
	for i, o := range over {
		out.Overspeeds[i] = UnitOverspeedDTO{
			ID: o.ID, StartedAt: jsjson.Time(o.StartedAt), LocationLabel: o.LocationLabel, MaxSpeedKmh: num(float64(o.MaxSpeedKmh)),
			SpeedLimitKmh: o.SpeedLimitKmh, Severity: o.Severity, OperatorName: o.OperatorName,
		}
	}
	for i, f := range fat {
		out.Fatigue[i] = UnitFatigueDTO{
			ID: f.ID, CreatedAt: jsjson.Time(f.CreatedAt), Severity: f.Severity, LocationLabel: f.LocationLabel,
			OperatorName: f.OperatorName, Status: f.Status,
		}
	}
	for i, x := range sess {
		p2h, err := storedP2H(x.P2h)
		if err != nil {
			return UnitSafetyDTO{}, err
		}
		out.Sessions[i] = UnitSessionDTO{
			ID: x.ID, LoginAt: jsjson.Time(x.LoginAt), LogoutAt: timeOf(x.LogoutAt), OperatorName: x.OperatorName,
			P2H: attendance.P2HState(p2h), P2HFailed: attendance.P2HFindingViews(p2h, attendance.P2HFailed),
			P2HWarnings: attendance.P2HFindingViews(p2h, attendance.P2HWarnings), FitRisks: x.FitRisks,
		}
	}
	return out, nil
}

// breakdownDTO is a breakdown row with the two times as ISO instants and the seconds from the report to its end (the
// resolve time, else `until`).
func breakdownDTO(b BreakdownRow, until int64) UnitBreakdownDTO {
	end := until
	if b.ResolvedAt != nil {
		end = b.ResolvedAt.UnixMilli()
	}
	return UnitBreakdownDTO{
		ID: b.ID, CategoryCode: b.CategoryCode, CategoryName: b.CategoryName, Description: b.Description, Status: b.Status,
		Source: b.Source, LocationLabel: b.LocationLabel, AssignedTo: b.AssignedTo, OperatorName: b.OperatorName,
		ReportedAt: jsjson.Time(b.ReportedAt), ResolvedAt: timeOf(b.ResolvedAt), HmAtReport: numPtr(b.HmAtReport),
		HmAtResolve: numPtr(b.HmAtResolve), EngineSeconds: b.EngineSeconds, Seconds: seconds(b.ReportedAt.UnixMilli(), end),
	}
}

// Maintenance is unitMaintenance: the breakdowns that were open in the period and the reliability (MTBF and MTTR).
func (s *Service) Maintenance(ctx context.Context, id string, r Range) (UnitMaintenanceDTO, error) {
	if _, err := s.loaderOf(ctx, id); err != nil {
		return UnitMaintenanceDTO{}, err
	}
	rows, err := s.repo.BreakdownHistory(ctx, id, r.From, r.To)
	if err != nil {
		return UnitMaintenanceDTO{}, err
	}
	totals, err := s.repo.StateTotals(ctx, id, r.From, r.To)
	if err != nil {
		return UnitMaintenanceDTO{}, err
	}
	// MTBF: work seconds are operating plus delay (a decision of the spec); only breakdowns reported in the period count.
	workS := 0.0
	for _, t := range totals {
		if t.Status == string(mining.StatusOperating) || t.Status == string(mining.StatusDelay) {
			workS += t.Seconds
		}
	}
	repairs := []mining.RepairSpan{}
	for _, b := range rows {
		if b.ReportedAt.UnixMilli() >= r.From.UnixMilli() {
			span := mining.RepairSpan{ReportedAtMs: b.ReportedAt.UnixMilli()}
			if b.ResolvedAt != nil {
				ms := b.ResolvedAt.UnixMilli()
				span.ResolvedAtMs = &ms
			}
			repairs = append(repairs, span)
		}
	}
	rel := mining.UnitReliability(workS, repairs)
	out := UnitMaintenanceDTO{
		Period:      periodDTO(r),
		Reliability: UnitReliabilityDTO{Count: rel.Count, MtbfH: numPtr(rel.MtbfH), MttrH: numPtr(rel.MttrH)},
		Breakdowns:  make([]UnitBreakdownDTO, len(rows)),
	}
	for i, b := range rows {
		out.Breakdowns[i] = breakdownDTO(b, r.To.UnixMilli())
	}
	return out, nil
}

// Fuel is unitFuel: the liters, the burn rate and the fuel per produced unit of a unit in a period, the hourly (or
// daily, for a 7 or 30 day period) series and the refuel events.
func (s *Service) Fuel(ctx context.Context, id string, r Range) (UnitFuelDTO, error) {
	asLoader, err := s.loaderOf(ctx, id)
	if err != nil {
		return UnitFuelDTO{}, err
	}
	hourly, err := s.reports.FuelHourlyUnit(ctx, id, r.From, r.To)
	if err != nil {
		return UnitFuelDTO{}, err
	}
	prod, err := s.production(ctx, id, r, asLoader)
	if err != nil {
		return UnitFuelDTO{}, err
	}
	refs, err := s.reports.Refuels(ctx, r.From, r.To, &id)
	if err != nil {
		return UnitFuelDTO{}, err
	}
	cal, err := calendarOf(ctx)
	if err != nil {
		return UnitFuelDTO{}, err
	}
	bucket := "hour"
	if r.Key == report.Preset7d || r.Key == report.Preset30d {
		bucket = "day"
	}
	// a Map by insertion order: the points keep the order of the rows
	series := []UnitFuelPointDTO{}
	at := map[string]int{}
	usedL, engineS, idleFuelL := 0.0, 0.0, 0.0
	for _, h := range hourly {
		key := jsjson.ISO(h.Hour)
		if bucket == "day" {
			key = cal.At(h.Hour).ShiftDate
		}
		i, ok := at[key]
		if !ok {
			i = len(series)
			at[key] = i
			series = append(series, UnitFuelPointDTO{At: key})
		}
		series[i].UsedL += num(h.UsedL)
		usedL += h.UsedL
		engineS += float64(h.EngineS)
		idleFuelL += h.IdleFuelL
	}
	out := UnitFuelDTO{
		Period: periodDTO(r), UsedL: num(usedL), RateLph: numPtr(mining.FuelRateLph(usedL, engineS)),
		LPerUnit: numPtr(mining.FuelRatio(usedL, prod.Volume)), MaterialUnit: prod.MaterialUnit, IdleFuelL: num(idleFuelL),
		Bucket: bucket, Series: series, Refuels: make([]UnitRefuelDTO, len(refs)),
	}
	for i, f := range refs {
		out.Refuels[i] = UnitRefuelDTO{
			ID: f.ID, Ts: jsjson.Time(f.Ts), Liters: num(f.Liters), Hm: numPtr(f.Hm), Source: f.Source, Fuelman: f.Fuelman,
			DeviationPct: numPtr(f.DeviationPct),
		}
	}
	return out, nil
}
