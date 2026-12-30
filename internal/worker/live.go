package worker

import (
	"context"
	"math"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
)

const (
	// StillDeg: a unit standing still that moved less than this (degrees, about 3 m) did not move; GPS noise is not
	// sent (W:live-delta.ts).
	StillDeg = 3e-5
	// locMoveDeg: the location label is described again when the unit moved this far (about 20 m).
	locMoveDeg = 0.0002
	// coordScale: 6 decimals (about 0.1 m) are enough for the map and keep the SSE payload small (#26).
	coordScale = 1e6
	tenthScale = 10
)

// UnitLite is the short live position of a unit (S:ui-events.ts:5), fields in the literal order of
// W:processor.ts:1192.
type UnitLite struct {
	ID  string            `json:"id"`
	Lat jsjson.Num        `json:"lat"`
	Lon jsjson.Num        `json:"lon"`
	Spd jsjson.Num        `json:"spd"`
	Hdg jsjson.Num        `json:"hdg"`
	St  mining.UnitStatus `json:"st"`
	Rs  *string           `json:"rs"`
	Act *string           `json:"act"`
	Ld  bool              `json:"ld"`
	Fl  *string           `json:"fl"`
	Loc string            `json:"loc"`
	Lim *jsjson.Num       `json:"lim"`
	Ovs bool              `json:"ovs"`
	Rit int               `json:"rit"`
	// Fuel (% of the model's tank) and FuelL (L, rounded with Fuel) are missing without a sensor reading.
	Fuel  *jsjson.Num `json:"fuel,omitempty"`
	FuelL *jsjson.Num `json:"fuelL,omitempty"`
	// Hm has 1 decimal; both are null without a reading.
	Hm      *jsjson.Num `json:"hm"`
	Payload *jsjson.Num `json:"payload"`
}

// UnitLive is the live detail of a unit (S:ui-events.ts:39): the UnitLite keys, then the literal of
// W:processor.ts liveUnits (`limit` too; ovs, payload and hm keep their UnitLite position, like the spread).
type UnitLive struct {
	UnitLite
	Cls        string      `json:"cls"`
	ModelID    string      `json:"modelId"`
	Reason     *string     `json:"reason"`
	OperatorID *string     `json:"operatorId"`
	LoggedIn   bool        `json:"loggedIn"`
	Limit      *jsjson.Num `json:"limit"`
	FuelLph    *jsjson.Num `json:"fuelLph"`
	Ign        bool        `json:"ign"`
	Zones      []string    `json:"zones"`
	Since      jsjson.Time `json:"since"`
	TS         jsjson.Time `json:"ts"`
}

func round(n jsjson.Num, scale float64) jsjson.Num {
	return jsjson.Num(jsmath.Round(float64(float64(n)*scale)) / scale)
}

// LiteUnits are the units with data; rit of another shift than shiftKey (`shiftDate:code`) is sent as 0.
func (p *Processor) LiteUnits(shiftKey string) []UnitLite {
	out := []UnitLite{}
	p.eachUnit(func(u *LiveUnit) {
		if u.LastTs == 0 {
			return
		}
		l := UnitLite{
			ID: u.ID, Lat: round(u.Lat, coordScale), Lon: round(u.Lon, coordScale), Spd: round(u.Spd, 1),
			Hdg: round(u.Hdg, 1), St: u.Status, Rs: u.Reason, Act: u.Activity, Ld: u.Loaded, Loc: p.locationLabel(u),
			Lim: u.Limit, Ovs: u.Ovs, Payload: u.Payload,
		}
		if u.Hm != nil {
			l.Hm = ptr(round(*u.Hm, tenthScale))
		}
		info, ok := p.sc.Units.Get(u.ID)
		if ok {
			l.Fl = info.FleetID
		}
		// without a sensor reading the fields are absent (UI shows '-'): the worker does not invent numbers
		if u.FuelLevel != nil {
			if pct, liters, has := mining.FuelLevelView(float64(u.FuelLevel.L), info.Specs.TankL); has {
				l.Fuel, l.FuelL = num(pct), num(liters)
			}
		}
		if u.RitShiftKey == shiftKey {
			l.Rit = u.Rit
		}
		out = append(out, l)
	})
	return out
}

// locationLabel is cached and described again when the unit moved more than about 20 m.
func (p *Processor) locationLabel(u *LiveUnit) string {
	lon, lat := float64(u.Lon), float64(u.Lat)
	if c, ok := p.locCache[u.ID]; ok && math.Abs(c.lon-lon) < locMoveDeg && math.Abs(c.lat-lat) < locMoveDeg {
		return c.label
	}
	label := p.sc.Locator.Describe(lon, lat).Label
	p.locCache[u.ID] = locEntry{lon: lon, lat: lat, label: label}
	return label
}

// LiveUnits are the live details; lite is LiteUnits of the same tick (nil computes it).
func (p *Processor) LiveUnits(shiftKey string, lite []UnitLite) []UnitLive {
	if lite == nil {
		lite = p.LiteUnits(shiftKey)
	}
	out := make([]UnitLive, 0, len(lite))
	for _, l := range lite {
		u := p.units[l.ID]
		v := UnitLive{
			UnitLite: l, Reason: u.Reason, OperatorID: p.operatorFor(u.ID, u.LastTs),
			LoggedIn: opsession.LoggedInOperator(u.attribution()) != nil, Limit: u.Limit,
			Ign: u.Ign, Zones: u.Zones, Since: jsjson.TimeMs(u.Since), TS: jsjson.TimeMs(u.LastTs),
		}
		v.Ovs = u.Ovs
		if info, ok := p.sc.Units.Get(l.ID); ok {
			v.Cls, v.ModelID = info.Cls, info.ModelID
		}
		if u.FuelLph != nil {
			v.FuelLph = ptr(round(*u.FuelLph, tenthScale))
		}
		out = append(out, v)
	}
	return out
}

// ChangedUnits are the units to send in this second's `units` event: the ones whose data changed since last sent
// (`sent`, updated here). A unit standing still (speed 0 before and after) that moved less than StillDeg keeps the
// old position and heading, so parked units send nothing (W:live-delta.ts).
func ChangedUnits(list []UnitLite, sent map[string]UnitLite) []UnitLite {
	out := []UnitLite{}
	for _, cur := range list {
		prev, had := sent[cur.ID]
		u := cur
		if had && prev.Spd == 0 && cur.Spd == 0 && math.Abs(float64(cur.Lat-prev.Lat)) < StillDeg &&
			math.Abs(float64(cur.Lon-prev.Lon)) < StillDeg {
			u.Lat, u.Lon, u.Hdg = prev.Lat, prev.Lon, prev.Hdg
		}
		if had && sameLite(prev, u) {
			continue
		}
		sent[u.ID] = u
		out = append(out, u)
	}
	return out
}

func eqNum(a, b *jsjson.Num) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// sameLite is the old `same`: every key equal with ===.
func sameLite(a, b UnitLite) bool {
	return a.ID == b.ID && a.Lat == b.Lat && a.Lon == b.Lon && a.Spd == b.Spd && a.Hdg == b.Hdg && a.St == b.St &&
		eqStr(a.Rs, b.Rs) && eqStr(a.Act, b.Act) && a.Ld == b.Ld && eqStr(a.Fl, b.Fl) && a.Loc == b.Loc &&
		eqNum(a.Lim, b.Lim) && a.Ovs == b.Ovs && a.Rit == b.Rit && sameReadings(a, b)
}

// sameReadings: a missing fuel key differs from a present one, like `k in b`.
func sameReadings(a, b UnitLite) bool {
	return eqNum(a.Fuel, b.Fuel) && eqNum(a.FuelL, b.FuelL) && eqNum(a.Hm, b.Hm) && eqNum(a.Payload, b.Payload)
}

// LoadRitase reads the counted cycles of the running shift per unit (at start, and after a correction); a unit without any
// goes to 0.
func (p *Processor) LoadRitase(ctx context.Context, shiftDate, shiftCode string) error {
	rows, err := shiftRitase(ctx, p.pool, shiftDate, shiftCode)
	if err != nil {
		return err
	}
	key := shiftDate + ":" + shiftCode
	count := make(map[string]int, len(rows))
	for _, r := range rows {
		count[r.UnitID] = int(r.N)
	}
	p.eachUnit(func(u *LiveUnit) { u.Rit, u.RitShiftKey = count[u.ID], key })
	return nil
}
