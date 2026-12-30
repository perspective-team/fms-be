package worker

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/interp"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

const (
	// payloadLoadedMin: a measured payload (t or BCM) below this is leftover material or sensor drift, not loaded.
	payloadLoadedMin = 1
	// alertCooldownMs: least time between two alerts of one kind per unit (left dump loaded, fatigue).
	alertCooldownMs = 10 * 60_000
	// hourlyAlertMs: least time between two idle or fuel tamper alerts per unit.
	hourlyAlertMs = 3_600_000
	// engineMaxGapS is engineSecondsBetween's default gap limit.
	engineMaxGapS = 30
	// tamper rule: unit clearly working (faster than this, more fuel in than this).
	tamperMinKmh = 5
	tamperMinLph = 5
	msPerMin     = 60_000
	// standby_moving: a unit the control room set to Standby drives faster than this for this long.
	standbyMoveKmh = 5
	standbyMoveMs  = 60_000
	secPerMin      = 60
	gpsFixNone     = "none"
	dmsDrowsy      = "drowsy"
)

func num(f float64) *jsjson.Num {
	n := jsjson.Num(f)
	return &n
}

func numVal(n *jsjson.Num) *float64 {
	if n == nil {
		return nil
	}
	f := float64(*n)
	return &f
}

// jsNumber is JS String(x) for the plain-number range the worker formats (rule values, limits): no exponent form.
func jsNumber(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func ptr[T any](v T) *T { return &v }

// HandleTelemetry processes one raw sample (W:processor.ts:395).
func (p *Processor) HandleTelemetry(raw realtime.Telemetry) {
	u := p.units[raw.UnitID]
	info, ok := p.sc.Units.Get(raw.UnitID)
	if u == nil || !ok {
		return
	}
	t := raw
	// without a GPS fix the position is not trusted (often 0,0): keep the last one, other sensors still count (#25)
	if raw.GPSFix == gpsFixNone && u.LastTs > 0 {
		t.Lon, t.Lat = float64(u.Lon), float64(u.Lat)
	}
	if raw.HM != nil {
		t.HM = ptr(*raw.HM + info.HmOffset)
	}
	// a payload sensor (PLM, weighbridge) is trusted over the geofence logic when the sample carries it (F-7)
	var sensorLoaded *bool
	if t.Payload != nil {
		sensorLoaded = ptr(*t.Payload >= payloadLoadedMin)
	}
	r := p.it.Process(interp.Sample{
		TS: t.TSMs, Lon: t.Lon, Lat: t.Lat, SpeedKmh: t.SpeedKmh, HeadingDeg: t.HeadingDeg, Ignition: t.Ignition,
		FuelInLph: t.FuelInLph, FuelOutLph: t.FuelOutLph, FuelTotalL: t.FuelTotalL, Payload: t.Payload,
	}, t.UnitID, p.unitMeta(u, info))
	if r == nil {
		return
	}
	ts := r.TS
	if ts > p.Now {
		p.Now = ts
	}
	if u.Offline { // data back after offline (the device buffer comes in too)
		u.Offline = false
		p.resolveOffline(u.ID, ts)
	}
	p.updateUnit(u, info, t, r, sensorLoaded)
	p.splitAtShift(u, ts)
	p.applyStatus(u, r, t.SpeedKmh)
	p.saveTrail(u, t, ts)
	if f := r.Fuel; f != nil {
		p.w.AddFuel(t.UnitID, f.HourStart, dbwriter.FuelAgg{
			InL: f.InL, OutL: f.OutL, UsedL: f.UsedL, EngineS: f.EngineS, IdleS: f.IdleS, IdleFuelL: f.IdleFuelL,
			WorkingS: f.WorkingS, DistanceM: f.DistanceM,
		})
	}
	p.handleZones(u, r)
	p.handleCycleOutputs(u, r, sensorLoaded)
	p.leftLoaded(u, t, r, ts)
	p.checkStandbyMoving(u, t.SpeedKmh, ts)
	if t.DMS != nil {
		p.handleDms(u, *t.DMS, t.Lon, t.Lat, ts)
	}
	p.idleAlert(u, t, r, ts)
	p.tamperAlert(u, t, ts)
}

func (p *Processor) unitMeta(u *LiveUnit, info sitectx.UnitInfo) interp.UnitMeta {
	meta := interp.UnitMeta{ID: info.ID, Cls: info.Cls, FleetID: info.FleetID, OpStatus: u.OpStatus}
	if info.FleetID != nil {
		if f, ok := p.sc.Fleets.Get(*info.FleetID); ok {
			// the truck's own dump area (Assign) replaces the fleet's
			dump := f.DumpGeofenceID
			if info.DumpGeofenceID != nil {
				dump = info.DumpGeofenceID
			}
			meta.Targets = &interp.Targets{LoadGeofenceID: f.LoadGeofenceID, DumpGeofenceID: dump}
		}
	}
	return meta
}

func (p *Processor) resolveOffline(unitID string, ts int64) {
	p.w.Enqueue("offline-resolve", func(ctx context.Context, db dbwriter.DB) error {
		list, err := alert.ResolveOpen(ctx, db, unitID, "offline", time.UnixMilli(ts), "Data kembali masuk")
		if err != nil {
			return err
		}
		p.publishAlertUpdates(ctx, list)
		return nil
	})
}

func (p *Processor) handleCycleOutputs(u *LiveUnit, r *interp.Interpretation, sensorLoaded *bool) {
	if r.Cycle != nil {
		p.handleCycle(u, r.Cycle, r.TS, sensorLoaded)
	}
	if r.CycleClose != nil {
		p.closeCycle(u, *r.CycleClose)
	}
	if r.Overspeed != nil {
		p.handleOverspeed(u, *r.Overspeed)
	}
}

// applyStatus: arrival at an order target, then the status transition of this sample.
func (p *Processor) applyStatus(u *LiveUnit, r *interp.Interpretation, speedKmh float64) {
	// arrived at the target of a go_to/follow_route order: Standby waiting for orders (decided here, not by the sim)
	if u.OpStatus != mining.StatusBreakdown && p.dispatch != nil && p.dispatch.OnPosition(u.ID, r.XY, speedKmh, r.TS) {
		u.OpStatus, u.OpReason, u.OpSource = mining.StatusStandby, ptr(mining.ReadyReason), sourceAuto
	}
	st, rs := effective(u, r.AutoStatus.Status, r.AutoStatus.Reason)
	source := u.OpSource
	if u.OpStatus == mining.StatusOperating {
		source = sourceAuto
	}
	p.transition(u, r.TS, st, rs, ptr(r.Activity), source)
}

// updateUnit copies the sample and its interpretation into the live state.
func (p *Processor) updateUnit(u *LiveUnit, info sitectx.UnitInfo, t realtime.Telemetry, r *interp.Interpretation,
	sensorLoaded *bool,
) {
	u.Lon, u.Lat, u.Spd, u.Hdg, u.Ign = jsjson.Num(t.Lon), jsjson.Num(t.Lat), jsjson.Num(t.SpeedKmh), jsjson.Num(t.HeadingDeg), t.Ignition
	switch {
	case t.Payload != nil:
		u.Payload = num(*t.Payload)
	case !r.Loaded:
		u.Payload = nil
	}
	if t.HM != nil {
		u.Hm = num(*t.HM)
	}
	u.Zones = make([]string, len(r.Zones))
	for i, z := range r.Zones {
		u.Zones[i] = z.ID
	}
	u.Limit = nil
	if r.LimitKmh != nil {
		u.Limit = num(*r.LimitKmh)
	}
	u.Ovs = r.OverspeedActive
	u.Loaded = r.Loaded
	if sensorLoaded != nil {
		u.Loaded = *sensorLoaded
	}
	// next_dump takes effect at the next load end (empty to loaded)
	if mining.IsHauler(info.Cls) && p.dispatch != nil {
		p.dispatch.OnLoadState(u.ID, u.Loaded, r.TS, r.Loaded)
	}
	if t.FuelInLph != nil && t.FuelOutLph != nil {
		u.FuelLph = num(math.Max(0, *t.FuelInLph-*t.FuelOutLph))
	}
	if t.FuelTotalL != nil {
		u.FuelTotal = num(*t.FuelTotalL)
	}
	updateFuelLevel(u, info.Specs.TankL, t.FuelLevelL, r.TS)
	if u.OpStatus == mining.StatusBreakdown {
		p.addBreakdownEngine(u, mining.EngineSecondsBetween(u.LastTs, r.TS, t.Ignition, engineMaxGapS))
	}
	u.LastTs = r.TS
}

// updateFuelLevel smooths the tank sensor reading; only with a reading and a known tank capacity (`tankL` truthy).
func updateFuelLevel(u *LiveUnit, tankL float64, rawL *float64, ts int64) {
	if rawL == nil || tankL == 0 {
		return
	}
	var prev *mining.FuelLevelState
	if u.FuelLevel != nil {
		prev = &mining.FuelLevelState{L: float64(u.FuelLevel.L), TS: u.FuelLevel.TS}
	}
	s := mining.SmoothFuelLevel(prev, *rawL, ts, tankL)
	u.FuelLevel = &FuelLevel{L: jsjson.Num(s.L), TS: s.TS}
}

// saveTrail queues the GPS trail every SaveIntervalS.
func (p *Processor) saveTrail(u *LiveUnit, t realtime.Telemetry, ts int64) {
	if float64(ts-u.LastSavedTs) < p.opt.SaveIntervalS*msPerS {
		return
	}
	u.LastSavedTs = ts
	p.w.AddTelemetry(dbwriter.TelemetryRow{
		UnitID: t.UnitID, TS: time.UnixMilli(ts), Lon: t.Lon, Lat: t.Lat, SpeedKmh: t.SpeedKmh, HeadingDeg: t.HeadingDeg,
		Ignition: t.Ignition, FuelInLph: t.FuelInLph, FuelOutLph: t.FuelOutLph, FuelTotalL: t.FuelTotalL,
		Payload: t.Payload, Hm: t.HM,
	})
}

// leftLoaded: a loaded truck left the dump area before dumping; one alert per 10 min (edge queueing) (C-2).
func (p *Processor) leftLoaded(u *LiveUnit, t realtime.Telemetry, r *interp.Interpretation, ts int64) {
	ll := r.LeftLoaded
	last := int64(0)
	if u.LeftLoadedAlertAt != nil {
		last = *u.LeftLoadedAlertAt
	}
	if ll == nil || ll.ExitedAt-last <= alertCooldownMs {
		return
	}
	u.LeftLoadedAlertAt = ptr(ll.ExitedAt)
	name := ll.DumpGeofenceID
	var label *string
	if g := p.sc.Geofences.Get(ll.DumpGeofenceID); g != nil {
		name, label = g.Name, ptr(g.Name)
	}
	payload := marshalPayload(struct {
		GeofenceID string     `json:"geofenceId"`
		DwellS     jsjson.Num `json:"dwellS"`
		OperatorID *string    `json:"operatorId"`
	}{ll.DumpGeofenceID, jsjson.Num(ll.DwellS), p.operatorFor(u.ID, ts)})
	p.alert(alert.New{
		Type: "left_dump_loaded", Severity: sevWarning, UnitID: ptr(u.ID),
		Title: u.ID + " keluar " + name + " masih bermuatan",
		Message: ptr("Truk masuk area buang lalu keluar sebelum selesai buang. Hubungi operator dan pastikan muatan " +
			"dibuang di area yang benar."),
		LocationLabel: label, Lon: ptr(t.Lon), Lat: ptr(t.Lat), TargetRoles: []string{roleDispatcher},
		CreatedAt: time.UnixMilli(ll.ExitedAt), Payload: payload,
	})
}

// checkStandbyMoving: a unit the control room set to Standby has been driving for more than a minute; one alert until the
// status is set again.
func (p *Processor) checkStandbyMoving(u *LiveUnit, speedKmh float64, ts int64) {
	if u.OpStatus != mining.StatusStandby || u.OpSource != sourceDispatcher || speedKmh <= standbyMoveKmh {
		u.StandbyMoveSince = nil
		return
	}
	if u.StandbyMoveSince == nil {
		u.StandbyMoveSince = &ts
	}
	if (u.StandbyMoveAlerted != nil && *u.StandbyMoveAlerted) || ts-*u.StandbyMoveSince < standbyMoveMs {
		return
	}
	u.StandbyMoveAlerted = ptr(true)
	lon, lat := float64(u.Lon), float64(u.Lat)
	p.alert(alert.New{
		Type: "standby_moving", Severity: sevWarning, UnitID: ptr(u.ID), Title: u.ID + " bergerak saat Standby",
		Message: ptr("Control room mengatur unit ini Standby, tapi unit berjalan lebih dari 1 menit. Ubah statusnya kalau " +
			"unit memang bekerja."),
		LocationLabel: ptr(p.sc.Locator.Describe(lon, lat).Label), Lon: &lon, Lat: &lat,
		TargetRoles: []string{roleDispatcher}, CreatedAt: time.UnixMilli(ts),
	})
}

// handleDms turns a dashcam event into a fatigue alert for the logged-in operator (Safety > Fatigue operator).
func (p *Processor) handleDms(u *LiveUnit, level string, lon, lat float64, ts int64) {
	var last int64
	if u.FatigueAlertAt != nil {
		last, _ = u.FatigueAlertAt.Get(level)
	}
	if ts-last <= alertCooldownMs {
		return
	}
	next := jsjson.Object[int64]{}
	if u.FatigueAlertAt != nil {
		next = *u.FatigueAlertAt
	}
	next.Set(level, ts)
	u.FatigueAlertAt = &next
	drowsy := level == dmsDrowsy
	severity, message := sevWarning, "Dashcam mendeteksi tanda lelah (sering menguap). Hubungi operator dan pantau, "+
		"jadwalkan istirahat kalau berulang."
	if drowsy {
		severity, message = sevCritical, "Dashcam mendeteksi operator mengantuk (mata menutup). Hubungi operator lewat "+
			"radio, minta berhenti di tempat aman dan istirahat."
	}
	p.alert(alert.New{
		Type: "fatigue", Severity: severity, UnitID: ptr(u.ID), Title: "Fatigue operator " + u.ID, Message: &message,
		LocationLabel: ptr(p.sc.Locator.Describe(lon, lat).Label), Lon: &lon, Lat: &lat,
		TargetRoles: []string{"safety", roleDispatcher}, CreatedAt: time.UnixMilli(ts),
		Payload: marshalPayload(struct {
			Level      string  `json:"level"`
			OperatorID *string `json:"operatorId"`
		}{level, p.operatorFor(u.ID, ts)}),
	})
}

// idleAlert: idle only counts when the unit was on duty since before the idle started.
func (p *Processor) idleAlert(u *LiveUnit, t realtime.Telemetry, r *interp.Interpretation, ts int64) {
	if r.Idle == nil || r.Idle.Kind != "idle_start" || u.OpStatus != mining.StatusOperating || r.Idle.Since < u.OpSince ||
		ts-u.IdleAlertAt <= hourlyAlertMs {
		return
	}
	u.IdleAlertAt = ts
	mm := p.sc.Cfg.Rules.Idle.MinMinutes
	p.alert(alert.New{
		Type: "idle", Severity: sevInfo, UnitID: ptr(u.ID),
		Title: u.ID + " idle lebih dari " + jsNumber(mm) + " menit",
		Message: ptr("Mesin hidup tanpa bergerak di luar area kerja. Fuel terbuang selama idle tercatat di laporan " +
			"Fuel."),
		LocationLabel: ptr(p.sc.Locator.Describe(t.Lon, t.Lat).Label), Lon: ptr(t.Lon), Lat: ptr(t.Lat),
		TargetRoles: []string{roleDispatcher},
		// new Date(x) truncates a fractional ms toward zero
		CreatedAt: time.UnixMilli(int64(float64(r.Idle.Since) + float64(mm*msPerMin))),
	})
}

// tamperAlert: return flow almost equal to the inflow while the unit clearly works.
func (p *Processor) tamperAlert(u *LiveUnit, t realtime.Telemetry, ts int64) {
	if t.FuelInLph == nil || t.FuelOutLph == nil || !(t.SpeedKmh > tamperMinKmh) || !(*t.FuelInLph > tamperMinLph) ||
		!(*t.FuelOutLph >= float64(*t.FuelInLph*p.sc.Cfg.Rules.Fuel.TamperReturnRatio)) || ts-u.TamperAlertAt <= hourlyAlertMs {
		return
	}
	u.TamperAlertAt = ts
	p.alert(alert.New{
		Type: "fuel_anomaly", Severity: sevWarning, UnitID: ptr(u.ID), Title: "Sensor fuel " + u.ID + " janggal",
		Message: ptr("Aliran balik hampir sama dengan aliran masuk saat unit bekerja. Cek flow meter, kemungkinan " +
			"dimanipulasi."),
		TargetRoles: []string{roleDispatcher, "maintenance"}, CreatedAt: time.UnixMilli(ts), Lon: ptr(t.Lon), Lat: ptr(t.Lat),
	})
}

// addBreakdownEngine adds engine seconds during a breakdown; each new whole minute is written to the open breakdown.
func (p *Processor) addBreakdownEngine(u *LiveUnit, s float64) {
	if s <= 0 {
		return
	}
	before := 0.0
	if u.BdEngineS != nil {
		before = float64(*u.BdEngineS)
	}
	now := before + s
	u.BdEngineS = num(now)
	if math.Floor(now/secPerMin) == math.Floor(before/secPerMin) {
		return
	}
	secs, unitID := int32(jsmath.Round(now)), u.ID
	p.w.Enqueue("breakdown-engine", func(ctx context.Context, db dbwriter.DB) error {
		return breakdownEngine(ctx, db, unitID, secs)
	})
}

// marshalPayload encodes an alert payload like JSON.stringify (the old driver wrote it so).
func marshalPayload(v any) []byte {
	b, err := jsjson.Marshal(v)
	if err != nil { // only plain strings and numbers: cannot fail
		panic(err)
	}
	return b
}
