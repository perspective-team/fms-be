// Package kpi is the live KPI of the running shift and the live figures per fleet (match factor, queue), which
// the worker computes every 10 seconds and publishes as the `kpi` UI event. Port of apps/worker/src/kpi.ts.
package kpi

import (
	"log/slog"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

// productionClasses are the classes the time model and the rain standby count (W:kpi.ts:28).
var productionClasses = slices.Concat(mining.HaulerClasses, mining.LoaderClasses)

const (
	// minClosedCycles is how many closed cycles a fleet needs before its median load and cycle times replace
	// the calibration.
	minClosedCycles = 3
	secondsPerMin   = 60
	msPerSecond     = 1000
	hundredths      = 100
	tenths          = 10
)

// roundTo is `Math.round(x * f) / f`.
func roundTo(x, f float64) jsjson.Num { return jsjson.Num(jsmath.Round(x*f) / f) }

// Production is one material of KpiShift.production (S:ui-events.ts:91), in the literal order of W:kpi.ts:136.
type Production struct {
	Actual jsjson.Num `json:"actual"`
	Target jsjson.Num `json:"target"`
	Unit   string     `json:"unit"`
	Label  string     `json:"label"`
	Kind   string     `json:"kind"`
	Sort   int        `json:"sort"`
	Color  string     `json:"color"`
	Active bool       `json:"active"`
}

// UnitCounts is the number of units per status (W:kpi.ts:153).
type UnitCounts struct {
	Operating   int `json:"operating"`
	Delay       int `json:"delay"`
	Standby     int `json:"standby"`
	Breakdown   int `json:"breakdown"`
	Maintenance int `json:"maintenance"`
	Offline     int `json:"offline"`
}

// FleetLive is the live figures of one fleet (S:ui-events.ts:62), in the literal order of W:kpi.ts:187.
type FleetLive struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	LoaderID        *string    `json:"loaderId"`
	Material        string     `json:"material"`
	Active          bool       `json:"active"`
	Trucks          []string   `json:"trucks"`
	OutTrucks       []string   `json:"outTrucks"`
	LoadMin         jsjson.Num `json:"loadMin"`
	CycleMinNoQueue jsjson.Num `json:"cycleMinNoQueue"`
	MF              jsjson.Num `json:"mf"`
	QueueMin        jsjson.Num `json:"queueMin"`
	HangMin         jsjson.Num `json:"hangMin"`
	Ritase          int32      `json:"ritase"`
	Volume          jsjson.Num `json:"volume"`
	ProdPerHour     jsjson.Num `json:"prodPerHour"`
}

// Shift is KpiShift (S:ui-events.ts:84) in the return-literal order of W:kpi.ts:219.
type Shift struct {
	ShiftDate      string                     `json:"shiftDate"`
	ShiftCode      shift.Code                 `json:"shiftCode"`
	ShiftName      string                     `json:"shiftName"`
	Start          jsjson.Time                `json:"start"`
	End            jsjson.Time                `json:"end"`
	Production     jsjson.Object[Production]  `json:"production"`
	Ritase         int32                      `json:"ritase"`
	Units          UnitCounts                 `json:"units"`
	PA             *jsjson.Num                `json:"pa"`
	MA             *jsjson.Num                `json:"ma"`
	UA             *jsjson.Num                `json:"ua"`
	EU             *jsjson.Num                `json:"eu"`
	FuelRatio      jsjson.Object[*jsjson.Num] `json:"fuelRatio"`
	FuelUsedL      jsjson.Num                 `json:"fuelUsedL"`
	OverspeedToday int32                      `json:"overspeedToday"`
	OpenAlerts     int32                      `json:"openAlerts"`
	Fleets         []FleetLive                `json:"fleets"`
	UpdatedAt      jsjson.Time                `json:"updatedAt"`
}

// Computer computes the KPI. It remembers the shift whose targets are ensured (the old module global
// targetShift); use one Computer per worker, from one goroutine.
type Computer struct {
	// Log receives the missing-payload warning of PayloadFor; nil logs nothing.
	Log         *slog.Logger
	targetShift string
}

// ResetTargetShift makes the next Compute ensure the targets of the running shift again (materials or targets
// changed).
func (c *Computer) ResetTargetShift() { c.targetShift = "" }

func num(p *float64) *jsjson.Num {
	if p == nil {
		return nil
	}
	n := jsjson.Num(*p)
	return &n
}

// find is the first row of a material (TS `rows.find(x => x.materialCode === code)`).
func find(rs []matValue, code string) (matValue, bool) {
	if i := slices.IndexFunc(rs, func(x matValue) bool { return x.code == code }); i >= 0 {
		return rs[i], true
	}
	return matValue{}, false
}

// build is the part of computeKpi after the reads (W:kpi.ts:130-238).
func build(sc *sitectx.Ctx, log *slog.Logger, sh shift.Info, now time.Time, units []sitectx.UnitStatusView, r rows) Shift {
	var production jsjson.Object[Production]
	sc.Materials.Each(func(code string, m sitectx.MaterialInfo) {
		p := Production{
			Unit: mining.UnitLabel(m.Unit), Label: m.Name, Kind: m.Kind, Sort: m.Sort, Color: m.Color, Active: m.IsActive,
		}
		if x, ok := find(r.prod, code); ok {
			p.Actual = jsjson.Num(jsmath.Round(x.value))
		}
		if x, ok := find(r.targets, code); ok {
			p.Target = jsjson.Num(x.value)
		}
		production.Set(code, p)
	})
	// standby of production units during rain does not lower UA (03-domain section 3)
	rainStandby := 0.0
	for _, x := range r.rain.standby {
		if slices.Contains(productionClasses, x.Cls) {
			rainStandby += x.Seconds
		}
	}
	model := mining.ComputeTimeModel(r.secs, rainStandby)

	counts, statusOf, trucksByFleet := countUnits(sc, units)
	workH := mining.EffectiveWorkingHours(float64(now.UnixMilli()-sh.Start.UnixMilli())/msPerSecond, r.rain.rainS)
	fleets := []FleetLive{}
	sc.Fleets.Each(func(_ string, f sitectx.FleetInfo) {
		fleets = append(fleets, fleetLive(sc, log, f, r.fleets, trucksByFleet[f.ID], statusOf, workH))
	})

	var fuelRatio jsjson.Object[*jsjson.Num]
	fuelUsed := 0.0
	sc.Materials.Each(func(code string, _ sitectx.MaterialInfo) {
		x, _ := find(r.fuel, code)
		liter := x.value
		fuelUsed += liter
		p, _ := production.Get(code)
		fuelRatio.Set(code, num(mining.FuelRatio(liter, float64(p.Actual))))
	})
	var ritase int32
	for _, x := range r.prod {
		ritase += x.n
	}
	return Shift{
		ShiftDate:      sh.ShiftDate,
		ShiftCode:      sh.Code,
		ShiftName:      sh.Name,
		Start:          jsjson.Time(sh.Start),
		End:            jsjson.Time(sh.End),
		Production:     production,
		Ritase:         ritase,
		Units:          counts,
		PA:             num(model.PA),
		MA:             num(model.MA),
		UA:             num(model.UA),
		EU:             num(model.EU),
		FuelRatio:      fuelRatio,
		FuelUsedL:      jsjson.Num(jsmath.Round(fuelUsed)),
		OverspeedToday: r.overspeed,
		OpenAlerts:     r.alerts,
		Fleets:         fleets,
		UpdatedAt:      jsjson.Time(now),
	}
}

// targetsToEnsure is shiftTargetsToEnsure(ctx.cfg.targets.per_shift, materials) of W:kpi.ts:44.
func targetsToEnsure(sc *sitectx.Ctx) []mining.Target {
	per := make([]mining.Target, len(sc.Cfg.Targets.PerShift))
	for i, t := range sc.Cfg.Targets.PerShift {
		per[i] = mining.Target{Code: t.Code, Value: t.Value}
	}
	mats := make([]mining.MaterialView, 0, sc.Materials.Len())
	sc.Materials.Each(func(_ string, m sitectx.MaterialInfo) {
		mats = append(mats, mining.MaterialView{Code: m.Code, Kind: m.Kind, Sort: float64(m.Sort), Active: m.IsActive})
	})
	return mining.ShiftTargetsToEnsure(per, mats)
}

// countUnits counts units per status and lists the hauler ids per fleet, in processor order (W:kpi.ts:153-164).
func countUnits(sc *sitectx.Ctx, units []sitectx.UnitStatusView) (UnitCounts, map[string]mining.UnitStatus, map[string][]string) {
	var n UnitCounts
	statusOf := make(map[string]mining.UnitStatus, len(units))
	trucks := map[string][]string{}
	for _, u := range units {
		statusOf[u.ID] = u.Status
		switch u.Status {
		case mining.StatusOperating:
			n.Operating++
		case mining.StatusDelay:
			n.Delay++
		case mining.StatusStandby:
			n.Standby++
		case mining.StatusBreakdown:
			n.Breakdown++
		case mining.StatusMaintenance:
			n.Maintenance++
		case mining.StatusOffline:
			n.Offline++
		}
		if info, ok := sc.Units.Get(u.ID); ok && mining.IsHauler(info.Cls) && info.FleetID != nil && *info.FleetID != "" {
			trucks[*info.FleetID] = append(trucks[*info.FleetID], u.ID)
		}
	}
	return n, statusOf, trucks
}

// cycleMinutes is the load and no-queue cycle minutes: the shift's medians once the fleet has enough closed
// cycles (a NULL or 0 median falls back, like the TS truthiness test), else the calibration.
func cycleMinutes(c *fleetCycle, cal sitectx.FleetCalibration) (loadMin, cycleMinNoQueue float64) {
	loadMin, cycleMinNoQueue = cal.LoadMin, cal.CycleTimeMinNoQueue
	if c == nil || c.closed < minClosedCycles {
		return loadMin, cycleMinNoQueue
	}
	if c.loadS != nil && *c.loadS != 0 {
		loadMin = *c.loadS / secondsPerMin
	}
	if c.ctS != nil && *c.ctS != 0 {
		cycleMinNoQueue = *c.ctS / secondsPerMin
	}
	return loadMin, cycleMinNoQueue
}

// fleetLive is one fleet of W:kpi.ts:169-206. Broken down or maintained trucks stay listed but do not count in
// MF and queue; a loader out of service makes MF 0 (as on the Dispatch board and the suggestion).
func fleetLive(sc *sitectx.Ctx, log *slog.Logger, f sitectx.FleetInfo, cycles []fleetCycle, ids []string,
	statusOf map[string]mining.UnitStatus, workH float64,
) FleetLive {
	var c *fleetCycle
	if i := slices.IndexFunc(cycles, func(x fleetCycle) bool { return x.fleetID == f.ID }); i >= 0 {
		c = &cycles[i]
	}
	trucks := slices.Clone(ids)
	if trucks == nil {
		trucks = []string{}
	}
	slices.Sort(trucks) // JS sort(): UTF-16 order, equal to byte order for the ASCII unit ids
	working, out := mining.SplitWorkingTrucks(trucks, func(id string) mining.UnitStatus { return statusOf[id] })
	loadMin, cycleMinNoQueue := cycleMinutes(c, f.Calibration)
	modelID := f.Calibration.TruckModel
	if len(trucks) > 0 {
		if info, ok := sc.Units.Get(trucks[0]); ok {
			modelID = info.ModelID
		}
	}
	payload := sc.PayloadFor(modelID, f.MaterialCode, log)
	n := 0
	if f.IsActive && (f.LoaderUnitID == nil || !mining.IsOutOfService(statusOf[*f.LoaderUnitID])) {
		n = len(working)
	}
	fig := mining.Figures(mining.FleetLoadParams{
		Trucks: float64(n), LoadMin: loadMin, CycleMinNoQueue: cycleMinNoQueue, Payload: payload,
	})
	queueMin := roundTo(fig.QueueMin, tenths)
	var ritase int32
	volume := 0.0
	if c != nil {
		if c.queueS != nil {
			queueMin = roundTo(*c.queueS/secondsPerMin, tenths)
		}
		ritase, volume = c.n, c.volume
	}
	return FleetLive{
		ID:              f.ID,
		Name:            f.Name,
		LoaderID:        f.LoaderUnitID,
		Material:        f.MaterialCode,
		Active:          f.IsActive,
		Trucks:          trucks,
		OutTrucks:       out,
		LoadMin:         roundTo(loadMin, hundredths),
		CycleMinNoQueue: roundTo(cycleMinNoQueue, hundredths),
		MF:              roundTo(fig.MF, hundredths),
		QueueMin:        queueMin,
		HangMin:         roundTo(fig.HangMin, tenths),
		Ritase:          ritase,
		Volume:          jsjson.Num(jsmath.Round(volume)),
		ProdPerHour:     jsjson.Num(jsmath.Round(mining.ProdPerWorkHour(volume, workH))),
	}
}
