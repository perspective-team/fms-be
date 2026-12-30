package worker

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/urgent"
)

const (
	cycleValid     = "valid"
	cycleSuspect   = "suspect"
	payloadNominal = "nominal"
	minPathPoints  = 2
	payloadScale   = 100 // payload is stored with 2 decimals
)

// CycleEvent is the `cycle` UI event data (literal order of W:processor.ts handleCycle). Rit counts the trips of the unit
// in the shift, OperatorRit those of the operator in the shift of the cycle, OperatorDayRit and UnitDayRit those of the
// whole production day. The last three are null for a suspect cycle, the operator ones also without an operator.
type CycleEvent struct {
	ID             *int64      `json:"id"`
	UnitID         string      `json:"unitId"`
	FleetID        *string     `json:"fleetId"`
	Material       string      `json:"material"`
	Payload        jsjson.Num  `json:"payload"`
	Status         string      `json:"status"`
	TS             jsjson.Time `json:"ts"`
	Rit            int         `json:"rit"`
	OperatorID     *string     `json:"operatorId"`
	ShiftDate      string      `json:"shiftDate"`
	ShiftCode      string      `json:"shiftCode"`
	OperatorRit    *int32      `json:"operatorRit"`
	OperatorDayRit *int32      `json:"operatorDayRit"`
	UnitDayRit     *int32      `json:"unitDayRit"`
}

// jsDate is `new Date(x)` of a fractional ms value: truncated toward zero.
func jsDate(ms float64) time.Time { return time.UnixMilli(int64(ms)) }

func jsDatePtr(ms *float64) *time.Time {
	if ms == nil {
		return nil
	}
	return ptr(jsDate(*ms))
}

// int32Ptr: the cycle seconds are whole (the detector rounds them); the old driver sent the JS number text.
func int32Ptr(f *float64) *int32 {
	if f == nil {
		return nil
	}
	return ptr(int32(*f))
}

// cycleFleet is the fleet that owns a finished cycle: a truck moved to another fleet mid-cycle stays with the fleet
// of the loader it was loaded at.
func (p *Processor) cycleFleet(info sitectx.UnitInfo, c *detect.CycleRecord) (sitectx.FleetInfo, bool) {
	owns := func(f sitectx.FleetInfo) bool {
		if truthy(c.LoaderUnitID) {
			return eqStr(f.LoaderUnitID, c.LoaderUnitID)
		}
		return eqStr(f.LoadGeofenceID, c.LoadGeofenceID)
	}
	var current sitectx.FleetInfo
	hasCurrent := false
	if info.FleetID != nil {
		current, hasCurrent = p.sc.Fleets.Get(*info.FleetID)
	}
	if hasCurrent && owns(current) {
		return current, true
	}
	var found sitectx.FleetInfo
	ok := false
	p.sc.Fleets.Each(func(_ string, f sitectx.FleetInfo) {
		if !ok && f.IsActive && owns(f) {
			found, ok = f, true
		}
	})
	if ok {
		return found, true
	}
	return current, hasCurrent
}

// cycleFleetMaterial: `fleet?.id ?? info.fleetId` and `c.materialCode ?? fleet?.materialCode ?? default`.
func (p *Processor) cycleFleetMaterial(info sitectx.UnitInfo, c *detect.CycleRecord) (*string, string) {
	fleet, hasFleet := p.cycleFleet(info, c)
	fleetID := info.FleetID
	if hasFleet {
		fleetID = &fleet.ID
	}
	switch {
	case c.MaterialCode != nil:
		return fleetID, *c.MaterialCode
	case hasFleet:
		return fleetID, fleet.MaterialCode
	}
	return fleetID, p.sc.DefaultMaterialCode()
}

// cyclePayload: the measured payload when there is one (> 0), else the nominal one (always looked up, it warns).
func (p *Processor) cyclePayload(info sitectx.UnitInfo, c *detect.CycleRecord, material string) (float64, string) {
	nominal := p.sc.PayloadFor(info.ModelID, material, p.log)
	if c.MeasuredPayload == nil || *c.MeasuredPayload <= 0 {
		return nominal, payloadNominal
	}
	if info.Specs.PayloadSource == "" {
		return *c.MeasuredPayload, payloadNominal
	}
	return *c.MeasuredPayload, info.Specs.PayloadSource
}

// handleCycle books a finished cycle (W:processor.ts:644).
func (p *Processor) handleCycle(u *LiveUnit, c *detect.CycleRecord, ts int64, sensorLoaded *bool) {
	info, ok := p.sc.Units.Get(u.ID)
	if !ok {
		return
	}
	fleetID, material := p.cycleFleetMaterial(info, c)
	payload, source := p.cyclePayload(info, c, material)
	s := p.shiftAt(c.DumpEndAt)
	key := shiftKey(s)
	p.cycleDispatch(u.ID, info, c, fleetID, sensorLoaded)
	if c.Status == cycleValid {
		if u.RitShiftKey != key {
			u.RitShiftKey, u.Rit = key, 0
		}
		u.Rit++
	}
	arg := cycleRow{
		UnitID: u.ID, OperatorID: p.operatorFor(u.ID, c.DumpEndAt), LoaderUnitID: c.LoaderUnitID, FleetID: fleetID,
		MaterialCode: material, LoadGeofenceID: c.LoadGeofenceID, DumpGeofenceID: c.DumpGeofenceID,
		ShiftDate: pgnum.Date(s.ShiftDate), ShiftCode: string(s.Code), QueueLoadAt: jsDatePtr(c.QueueLoadAt),
		LoadStartAt: jsDatePtr(c.LoadStartAt), LoadEndAt: time.UnixMilli(c.LoadEndAt),
		DumpArriveAt: jsDatePtr(c.DumpArriveAt), DumpEndAt: time.UnixMilli(c.DumpEndAt),
		QueueLoadS: int32Ptr(c.QueueLoadS), LoadS: int32Ptr(c.LoadS), HaulS: int32Ptr(c.HaulS),
		QueueDumpS: int32Ptr(c.QueueDumpS), DumpS: int32Ptr(c.DumpS),
		Payload: jsmath.Round(float64(payload*payloadScale)) / payloadScale, PayloadSource: source,
		DistanceLoadedM: ptr(int32(c.DistanceLoadedM)), Status: c.Status, SuspectReason: c.SuspectReason,
	}
	if c.DumpStartAt != nil {
		arg.DumpStartAt = ptr(time.UnixMilli(*c.DumpStartAt))
	}
	valid := c.Status == cycleValid
	p.w.Enqueue("cycle", func(ctx context.Context, db dbwriter.DB) error {
		if valid {
			reason, err := lateTripReason(ctx, db, arg)
			if err != nil {
				return err
			}
			if reason != "" { // kept for a retry of this job, which then does not take the trip off again
				valid, arg.Status, arg.SuspectReason = false, cycleSuspect, &reason
				if u.RitShiftKey == key {
					u.Rit--
				}
			}
		}
		id, ok, err := insertCycle(ctx, db, arg)
		if err != nil || !ok {
			return err // !ok: a replayed batch, this cycle is already booked (#5)
		}
		if valid {
			u.LastCycleID = &id
		} else {
			u.LastCycleID = nil
		}
		if err := p.closeUrgent(ctx, db, valid, c.DumpGeofenceID, ts); err != nil {
			return err
		}
		operatorRit, operatorDayRit, unitDayRit, err := cycleRitase(ctx, db, valid, arg)
		if err != nil {
			return err
		}
		p.publishAfterCommit(ctx, realtime.Event{Type: "cycle", Data: CycleEvent{
			ID: &id, UnitID: u.ID, FleetID: fleetID, Material: material, Payload: jsjson.Num(payload), Status: arg.Status,
			TS: jsjson.TimeMs(ts), Rit: u.Rit, // rit as it is when the job runs, like the old closure
			OperatorID: arg.OperatorID, ShiftDate: s.ShiftDate, ShiftCode: string(s.Code), OperatorRit: operatorRit,
			OperatorDayRit: operatorDayRit, UnitDayRit: unitDayRit,
		}}, u.ID)
		return nil
	})
}

// cycleDispatch tells dispatch about a finished cycle: a valid one counts for the fleet, and a truck that really dumped
// ("load without dump" did not) is done with its own dump area. OnDumped before OnCycle, so a dump_now is closed before a
// next_load moves the truck.
func (p *Processor) cycleDispatch(unitID string, info sitectx.UnitInfo, c *detect.CycleRecord, fleetID *string,
	sensorLoaded *bool,
) {
	if p.dispatch == nil {
		return
	}
	if mining.IsHauler(info.Cls) && (c.SuspectReason == nil || *c.SuspectReason != detect.ReasonNoDump) {
		p.dispatch.OnDumped(unitID, c, sensorLoaded)
	}
	if c.Status == cycleValid {
		p.dispatch.OnCycle(unitID, fleetID, c.DumpEndAt)
	}
}

// lateTripReason is why a valid trip must not count: its shift is already closed, or the control room added it by hand
// ("" = it counts). The shift lock keeps a close or a correction from slipping in before this transaction commits.
func lateTripReason(ctx context.Context, db dbwriter.DB, c cycleRow) (string, error) {
	k := shiftclose.Key{Date: string(c.ShiftDate), Code: c.ShiftCode}
	if err := shiftclose.Lock(ctx, db, k); err != nil {
		return "", err
	}
	closed, err := shiftclose.IsClosed(ctx, db, k)
	if err != nil {
		return "", err
	}
	if closed {
		return "shift_closed", nil
	}
	near, err := shiftclose.TripNear(ctx, db, c.UnitID, c.DumpEndAt, true)
	if err != nil || !near {
		return "", err
	}
	return "duplicate", nil
}

// cycleRitase are the counts of the cycle event (operator this shift, operator and unit this production day), read from the
// database after the insert, so they survive a worker restart and a replay (tablet); nil for an invalid cycle, the
// operator ones also without an operator.
func cycleRitase(ctx context.Context, db dbwriter.DB, valid bool, c cycleRow) (opShift, opDay, unitDay *int32, err error) {
	if !valid {
		return nil, nil, nil, nil
	}
	n, err := opsession.TabletRitase(ctx, db, c.OperatorID, c.UnitID, string(c.ShiftDate), shift.Code(c.ShiftCode))
	if err != nil {
		return nil, nil, nil, err
	}
	if truthy(c.OperatorID) {
		opShift, opDay = &n.OperatorShift, &n.OperatorDay
	}
	return opShift, opDay, &n.UnitDay, nil
}

// closeUrgent: a request material with a target closes itself once a valid trip dumped there meets the target; the
// geofences are read again and every screen hears it after the commit.
func (p *Processor) closeUrgent(ctx context.Context, db dbwriter.DB, valid bool, dumpGf *string, ts int64) error {
	if !valid || !truthy(dumpGf) || !p.isUrgent(*dumpGf) {
		return nil
	}
	closed, err := urgent.CloseIfTargetMet(ctx, db, *dumpGf, time.UnixMilli(ts))
	if err != nil || closed == nil {
		return err
	}
	if err := p.sc.ReloadGeofences(ctx, db); err != nil {
		return err
	}
	p.publishAfterCommit(ctx, realtime.Event{Type: "site_changed", Data: urgentSiteChanged{Kind: "geofence", ID: closed.ID}}, "")
	return nil
}

// urgentSiteChanged is the data of the `site_changed` event after a request material closed itself.
type urgentSiteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// isUrgent: is this processor an active request material? Read from the geofences in memory, so an ordinary trip adds
// no query (W:processor.ts isUrgent).
func (p *Processor) isUrgent(geofenceID string) bool {
	for _, g := range p.sc.GeofenceRows {
		if g.ID == geofenceID {
			return g.IsActive && g.Props["urgent"] == true
		}
	}
	return false
}

// closeCycle closes the previous cycle when the truck reaches a load area again; the cycle id is the one known
// when the job runs (the cycle insert before it sets it).
func (p *Processor) closeCycle(u *LiveUnit, c detect.CycleClose) {
	p.w.Enqueue("cycle-close", func(ctx context.Context, db dbwriter.DB) error {
		if u.LastCycleID == nil || *u.LastCycleID == 0 {
			return nil
		}
		return closeCycle(ctx, db, *u.LastCycleID, jsDate(c.CycleEndAt), int32(c.ReturnS), int32(c.TotalS),
			int32(c.DistanceEmptyM))
	})
}

// handleOverspeed writes the overspeed event and its alert (W:processor.ts:707).
func (p *Processor) handleOverspeed(u *LiveUnit, ev detect.OverspeedEvent) {
	label := p.sc.Locator.Describe(ev.Peak.Lon, ev.Peak.Lat).Label
	opID := p.operatorFor(u.ID, ev.StartedAt)
	var path *string
	if len(ev.Path) >= minPathPoints {
		pts := make([]string, len(ev.Path))
		for i, pt := range ev.Path {
			pts[i] = jsNumber(pt[0]) + " " + jsNumber(pt[1])
		}
		path = ptr("LINESTRING(" + strings.Join(pts, ",") + ")")
	}
	arg := overspeedRow{
		UnitID: u.ID, OperatorID: opID, StartedAt: time.UnixMilli(ev.StartedAt), EndedAt: ptr(time.UnixMilli(ev.EndedAt)),
		DurationS: ptr(int32(ev.DurationS)), MaxSpeedKmh: jsNumber(ev.MaxSpeedKmh), AvgSpeedKmh: jsNumber(ev.AvgSpeedKmh),
		SpeedLimitKmh: int16(ev.SpeedLimitKmh), Severity: string(ev.Severity), ZoneRef: ev.ZoneRef, LocationLabel: &label,
		Lon: ev.Peak.Lon, Lat: ev.Peak.Lat, Path: path,
	}
	severity := sevWarning
	if ev.Severity == mining.SeverityCritical {
		severity = sevCritical
	}
	unitID := u.ID
	p.w.Enqueue("overspeed", func(ctx context.Context, db dbwriter.DB) error {
		id, ok, err := insertOverspeed(ctx, db, arg)
		if err != nil || !ok {
			return err // !ok: a replayed batch, event and alert exist (#5)
		}
		a, err := alert.Insert(ctx, db, alert.New{
			Type: "overspeed", Severity: severity, UnitID: &unitID, RefTable: ptr("overspeed_event"), RefID: &id,
			Title: "Overspeed " + unitID + ": " + format.Speed(i18n.LocaleID, ev.MaxSpeedKmh) + " di batas " +
				jsNumber(ev.SpeedLimitKmh),
			Message: ptr("Tingkat " + strings.ToLower(mining.OverspeedLabel[ev.Severity]) + ", " +
				strconv.FormatFloat(ev.DurationS, 'f', -1, 64) + " detik di atas batas."),
			LocationLabel: &label, Lon: ptr(ev.Peak.Lon), Lat: ptr(ev.Peak.Lat),
			TargetRoles: p.sc.Cfg.Rules.Overspeed.NotifyRoles, CreatedAt: time.UnixMilli(ev.EndedAt),
			Payload: marshalPayload(struct {
				Severity    string     `json:"severity"`
				MaxSpeedKmh jsjson.Num `json:"maxSpeedKmh"`
				LimitKmh    jsjson.Num `json:"limitKmh"`
				OperatorID  *string    `json:"operatorId"`
			}{string(ev.Severity), jsjson.Num(ev.MaxSpeedKmh), jsjson.Num(ev.SpeedLimitKmh), opID}),
		})
		if err != nil {
			return err
		}
		p.publishAfterCommit(ctx, realtime.Event{Type: "alert", Data: a}, unitID)
		return nil
	})
}
