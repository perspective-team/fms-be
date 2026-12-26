// Package interp ports the old TelemetryInterpreter (packages/domain/src/interpreter.ts): raw
// telemetry to derived data (zones, activity, cycles, overspeed, idle, fuel). Pure, no IO. The worker
// feeds one goroutine's samples in order; times are epoch ms.
package interp

import (
	"math"
	"slices"

	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/mining"
)

const (
	// atLoaderM: a truck this close to the excavator is being loaded.
	atLoaderM = 32
	// atDumpM: a truck this close to the dump point is dumping.
	atDumpM = 32
	// maxGapS: a data gap longer than this does not count toward engine hours and fuel.
	maxGapS = 30
	// stepGapFactor: a gap up to maxGapS times this still counts toward distance.
	stepGapFactor = 4
	msPerS        = 1000
	msPerHour     = 3_600_000
	sPerHour      = 3600
	// movingKmh: faster than this is travelling, not idle or parked.
	movingKmh = 1
	// idleFuelKmh: slower than this with the engine on is idle for the fuel split.
	idleFuelKmh = 1
	// fuelTotalJumpL: a totalizer step at or above this is a reset or glitch, not consumption.
	fuelTotalJumpL = 10
)

// Unit activities (UnitActivity of @fms/shared).
const (
	ActivityTravel    = "travel"
	ActivityIdle      = "idle"
	ActivityParked    = "parked"
	ActivityWorking   = "working"
	ActivityLoading   = "loading"
	ActivityDumping   = "dumping"
	ActivityQueueLoad = "queue_load"
	ActivityQueueDump = "queue_dump"
)

// Delay reasons the interpreter sets on its own.
const (
	reasonQueueLoad = "D01"
	reasonQueueDump = "D02"
)

// Targets are the work areas of the truck's fleet; nil fields match nothing.
type Targets struct {
	LoadGeofenceID *string `json:"loadGeofenceId"`
	DumpGeofenceID *string `json:"dumpGeofenceId"`
}

// UnitMeta is what the worker knows about the unit. OpStatus "" is undefined (no status set);
// Targets nil means every area is a target.
type UnitMeta struct {
	ID       string            `json:"id"`
	Cls      string            `json:"cls"`
	FleetID  *string           `json:"fleetId"`
	OpStatus mining.UnitStatus `json:"opStatus,omitempty"`
	Targets  *Targets          `json:"targets,omitempty"`
}

// IdleRules are the idle detector rules plus the geofence types where idle is not counted.
type IdleRules struct {
	detect.IdleRules
	ExcludedGeofenceTypes []string `json:"excluded_geofence_types"`
}

// QueueRules: a slow truck within RadiusM of an excavator (front without destination box) queues.
type QueueRules struct {
	RadiusM     float64 `json:"radius_m"`
	MaxSpeedKmh float64 `json:"max_speed_kmh"`
}

// Rules is InterpreterRules.
type Rules struct {
	Overspeed mining.OverspeedRules `json:"overspeed"`
	Idle      IdleRules             `json:"idle"`
	Queue     QueueRules            `json:"queue"`
	Ritase    detect.CycleRules     `json:"ritase"`
}

const (
	defaultQueueRadiusM   = 160
	defaultQueueMaxKmh    = 3
	defaultIdleMinMinutes = 5
	defaultIdleMaxKmh     = 1
)

// DefaultRules is DEFAULT_INTERPRETER_RULES (D:interpreter.ts:94).
var DefaultRules = Rules{
	Overspeed: mining.DefaultOverspeedRules,
	Idle: IdleRules{
		IdleRules:             detect.IdleRules{MinMinutes: defaultIdleMinMinutes, MaxSpeedKmh: defaultIdleMaxKmh},
		ExcludedGeofenceTypes: []string{"loading", "dumping", "destination", "facility"},
	},
	Queue:  QueueRules{RadiusM: defaultQueueRadiusM, MaxSpeedKmh: defaultQueueMaxKmh},
	Ritase: detect.DefaultCycleRules,
}

// Sample is one telemetry message as the interpreter reads it (TS in epoch ms).
type Sample struct {
	TS                                         int64
	Lon, Lat, SpeedKmh, HeadingDeg             float64
	Ignition                                   bool
	FuelInLph, FuelOutLph, FuelTotalL, Payload *float64
}

// FuelDelta is the fuel and engine time of one sample interval, for the hourly rollup.
type FuelDelta struct {
	HourStart int64
	InL       float64
	OutL      float64
	UsedL     float64
	EngineS   float64
	IdleS     float64
	IdleFuelL float64
	WorkingS  float64
	DistanceM float64
}

// ZoneExit is a zone the unit just left.
type ZoneExit struct {
	Geofence            *geo.Geofence
	EnteredAt, ExitedAt int64
	MaxSpeedKmh         float64
}

// AutoStatus is the status derived from telemetry (operating, or delay while queueing).
type AutoStatus struct {
	Status mining.UnitStatus
	Reason *string
}

// Interpretation is what one sample produced.
type Interpretation struct {
	TS         int64
	XY         geo.XY
	StepM      float64
	Entered    []*geo.Geofence
	Exited     []ZoneExit
	Zones      []*geo.Geofence
	Activity   string
	AutoStatus AutoStatus
	Loaded     bool
	LimitKmh   *float64
	LimitRef   *string
	RoadID     *string
	Cycle      *detect.CycleRecord
	CycleClose *detect.CycleClose
	// LeftLoaded: a loaded truck left the dump area before it finished dumping (C-2).
	LeftLoaded      *detect.LeftLoaded
	Overspeed       *detect.OverspeedEvent
	OverspeedActive bool
	Idle            *detect.IdleSignal
	Fuel            *FuelDelta
}

// PointLookup finds a dump point by dumping geofence id. The site context's map satisfies it and is
// shared by reference, like the TS Map.
type PointLookup interface {
	Get(id string) (geo.XY, bool)
}

// zoneVisit is one zone the unit is in (insertion ordered like the TS Map).
type zoneVisit struct {
	id        string
	enteredAt int64
	maxSpeed  float64
}

type unitRt struct {
	lastTs     int64
	lastXY     *geo.XY
	lastTotal  *float64
	zones      []zoneVisit
	cycle      *detect.Cycle
	overspeed  *detect.Overspeed
	idle       *detect.Idle
	inLoadArea bool
}

// Interpreter is TelemetryInterpreter. Not safe for concurrent use (the worker owns it on one goroutine).
type Interpreter struct {
	proj       geo.Projection
	geofences  *geo.GeofenceIndex
	roads      []RoadSegmentGeo
	dumpPoints PointLookup
	rules      Rules

	units     map[string]*unitRt
	unitOrder []string
	// loaderPos: the latest excavator positions (from their own telemetry), insertion ordered.
	loaderPos   map[string]geo.XY
	loaderOrder []string
	// loadingAt: trucks being loaded per excavator.
	loadingAt map[string]map[string]struct{}
	signs     map[string][]geo.SpeedSign
}

// New builds an interpreter.
func New(p geo.Projection, gf *geo.GeofenceIndex, roads []RoadSegmentGeo, dumpPoints PointLookup, r Rules) *Interpreter {
	return &Interpreter{
		proj: p, geofences: gf, roads: roads, dumpPoints: dumpPoints, rules: r,
		units: map[string]*unitRt{}, loaderPos: map[string]geo.XY{},
		loadingAt: map[string]map[string]struct{}{}, signs: map[string][]geo.SpeedSign{},
	}
}

// SetRoads replaces the roads (edited in the Site Editor).
func (it *Interpreter) SetRoads(roads []RoadSegmentGeo) { it.roads = roads }

// SetRules replaces the rules. Detectors of units already seen keep the rules they were built with.
func (it *Interpreter) SetRules(r Rules) { it.rules = r }

// AssignRulesInPlace is what the old worker's rules_changed did (W:context.ts applyOverrides, assignRulesInPlace):
// the detectors held the site's overspeed and idle rule objects, which were mutated in place, so the detectors of
// units already seen use the new values at once. The cycle trackers keep theirs (ritase was never reassigned).
func (it *Interpreter) AssignRulesInPlace(r Rules) {
	it.rules = r
	for _, u := range it.units {
		u.overspeed.SetRules(r.Overspeed)
		u.idle.SetRules(r.Idle.IdleRules)
	}
}

// SetSpeedSigns replaces the speed signs.
func (it *Interpreter) SetSpeedSigns(signs []geo.SpeedSign) { it.signs = geo.SignsBySegment(signs) }

// LastTs is the time of the unit's last processed sample (ms), 0 when none.
func (it *Interpreter) LastTs(unitID string) int64 {
	if r := it.units[unitID]; r != nil {
		return r.lastTs
	}
	return 0
}

func (it *Interpreter) rt(id string) *unitRt {
	r := it.units[id]
	if r == nil {
		r = &unitRt{
			cycle:     detect.NewCycle(it.rules.Ritase),
			overspeed: detect.NewOverspeed(it.rules.Overspeed),
			idle:      detect.NewIdle(it.rules.Idle.IdleRules),
		}
		it.units[id] = r
		it.unitOrder = append(it.unitOrder, id)
	}
	return r
}

func (it *Interpreter) setLoaderPos(id string, xy geo.XY) {
	if _, ok := it.loaderPos[id]; !ok {
		it.loaderOrder = append(it.loaderOrder, id)
	}
	it.loaderPos[id] = xy
}

// truthy is a JS truthiness check of a nullable string.
func truthy(s *string) bool { return s != nil && *s != "" }

// Process interprets one sample of unitID. It returns nil for a late or duplicate sample (ts <= last).
func (it *Interpreter) Process(s Sample, unitID string, meta UnitMeta) *Interpretation {
	r := it.rt(unitID)
	ts := s.TS
	if ts <= r.lastTs {
		return nil
	}
	xy := it.proj.ToXY(s.Lon, s.Lat)
	gapS := 0.0
	if r.lastTs > 0 {
		gapS = float64(ts-r.lastTs) / msPerS
	}
	stepM := 0.0
	if r.lastXY != nil && gapS <= maxGapS*stepGapFactor {
		stepM = geo.Dist(*r.lastXY, xy)
	}
	// never nil, like Entered and Exited (JS [])
	zones := append([]*geo.Geofence{}, it.geofences.Containing(xy)...)
	out := &Interpretation{TS: ts, XY: xy, StepM: stepM, Zones: zones}
	out.Entered, out.Exited = it.trackZones(r, zones, ts, s.SpeedKmh)
	it.speedLimit(r, s, out)

	if mining.IsLoader(meta.Cls) {
		it.setLoaderPos(unitID, xy)
	}
	if mining.IsHauler(meta.Cls) {
		it.haul(r, s, unitID, meta, out)
	} else {
		out.Activity = it.otherActivity(s, unitID, meta.Cls)
	}

	// idle: outside work areas, engine on, stopped longer than the rule
	excluded := slices.ContainsFunc(zones, func(z *geo.Geofence) bool {
		return slices.Contains(it.rules.Idle.ExcludedGeofenceTypes, string(z.Type))
	})
	working := isWorking(out.Activity) || mining.IsLoader(meta.Cls)
	notOnDuty := meta.OpStatus != "" && meta.OpStatus != mining.StatusOperating
	out.Idle = r.idle.Update(detect.IdleSample{
		TS: ts, SpeedKmh: s.SpeedKmh, Ignition: s.Ignition, Excluded: excluded || working || notOnDuty,
	})

	// fuel per hour (totalizer difference when there is one)
	if r.lastTs > 0 && gapS > 0 && gapS <= maxGapS {
		out.Fuel = fuelDelta(s, r.lastTotal, ts, gapS, stepM, working)
	}
	if s.FuelTotalL != nil {
		total := *s.FuelTotalL
		r.lastTotal = &total
	}
	out.AutoStatus = autoStatus(out.Activity)

	r.lastTs = ts
	r.lastXY = &xy
	out.OverspeedActive = r.overspeed.Active()
	return out
}

func ptr[T any](v T) *T { return &v }

// speedLimit: the road limit, replaced by a stricter zone limit, then the overspeed detector.
func (it *Interpreter) speedLimit(r *unitRt, s Sample, out *Interpretation) {
	if road := it.RoadLimit(out.XY, &s.HeadingDeg); road != nil {
		out.LimitKmh, out.LimitRef, out.RoadID = &road.Kmh, &road.Ref, &road.SegmentID
	}
	if kmh, ref, ok := it.geofences.ZoneLimit(out.Zones); ok && (out.LimitKmh == nil || kmh < *out.LimitKmh) {
		out.LimitKmh, out.LimitRef = &kmh, &ref
	}
	if out.LimitKmh == nil {
		out.Overspeed = r.overspeed.Close(s.TS)
		return
	}
	out.Overspeed = r.overspeed.Update(detect.SpeedSample{
		TS: s.TS, SpeedKmh: s.SpeedKmh, LimitKmh: *out.LimitKmh, LimitRef: out.LimitRef, Lon: s.Lon, Lat: s.Lat,
	})
}

// otherActivity is the activity of a unit that is not a hauler.
func (it *Interpreter) otherActivity(s Sample, unitID, cls string) string {
	switch {
	case mining.IsLoader(cls):
		switch {
		case len(it.loadingAt[unitID]) > 0:
			return ActivityLoading
		case s.Ignition:
			return ActivityIdle
		}
		return ActivityParked
	case cls == "dozer" || cls == "tower_light" || cls == "genset":
		// a dozer works in place; a running tower light or genset is working, not idle
		if s.Ignition {
			return ActivityWorking
		}
		return ActivityParked
	}
	return moveActivity(s)
}

func autoStatus(activity string) AutoStatus {
	switch activity {
	case ActivityQueueLoad:
		return AutoStatus{Status: mining.StatusDelay, Reason: ptr(reasonQueueLoad)}
	case ActivityQueueDump:
		return AutoStatus{Status: mining.StatusDelay, Reason: ptr(reasonQueueDump)}
	}
	return AutoStatus{Status: mining.StatusOperating}
}

func moveActivity(s Sample) string {
	switch {
	case s.SpeedKmh > movingKmh:
		return ActivityTravel
	case s.Ignition:
		return ActivityIdle
	default:
		return ActivityParked
	}
}

func isWorking(a string) bool {
	switch a {
	case ActivityLoading, ActivityDumping, ActivityQueueLoad, ActivityQueueDump, ActivityWorking:
		return true
	}
	return false
}

// trackZones updates the zones the unit is in and returns the ones entered and left, in TS Map order.
func (it *Interpreter) trackZones(r *unitRt, zones []*geo.Geofence, ts int64, speed float64) (entered []*geo.Geofence, exited []ZoneExit) {
	entered, exited = []*geo.Geofence{}, []ZoneExit{}
	for _, z := range zones {
		i := slices.IndexFunc(r.zones, func(v zoneVisit) bool { return v.id == z.ID })
		if i < 0 {
			r.zones = append(r.zones, zoneVisit{id: z.ID, enteredAt: ts, maxSpeed: speed})
			entered = append(entered, z)
		} else {
			r.zones[i].maxSpeed = max(r.zones[i].maxSpeed, speed)
		}
	}
	kept := r.zones[:0]
	for _, v := range r.zones {
		if slices.ContainsFunc(zones, func(z *geo.Geofence) bool { return z.ID == v.id }) {
			kept = append(kept, v)
			continue
		}
		if g := it.geofences.Get(v.id); g != nil {
			exited = append(exited, ZoneExit{Geofence: g, EnteredAt: v.enteredAt, ExitedAt: ts, MaxSpeedKmh: v.maxSpeed})
		}
	}
	r.zones = kept
	return entered, exited
}

func fuelDelta(s Sample, lastTotal *float64, ts int64, gapS, stepM float64, working bool) *FuelDelta {
	fin := float64(val(s.FuelInLph)*gapS) / sPerHour
	fout := float64(val(s.FuelOutLph)*gapS) / sPerHour
	used := max(0, fin-fout)
	if s.FuelTotalL != nil && lastTotal != nil {
		if diff := *s.FuelTotalL - *lastTotal; diff >= 0 && diff < fuelTotalJumpL {
			used = diff
		}
	}
	isIdle := s.Ignition && s.SpeedKmh < idleFuelKmh && !working
	f := &FuelDelta{
		HourStart: int64(math.Floor(float64(ts)/msPerHour)) * msPerHour,
		InL:       fin, OutL: fout, UsedL: used, DistanceM: stepM,
	}
	if s.Ignition {
		f.EngineS = gapS
	}
	if isIdle {
		f.IdleS, f.IdleFuelL = gapS, used
	}
	if s.Ignition && !isIdle {
		f.WorkingS = gapS
	}
	return f
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// haulArea is where a hauler is: the load area (geofence or queue radius), the dump geofence and
// the work areas of the destination boxes it is in.
type haulArea struct {
	loadZone, dumpGf, dFront, dDump *geo.Geofence
	loadPaired                      bool
	loaderID                        *string
}

// haul: zones, cycle and activity of a hauler (dump truck, ADT).
func (it *Interpreter) haul(r *unitRt, s Sample, unitID string, meta UnitMeta, out *Interpretation) {
	a := it.haulArea(r, s, meta, out.XY, out.Zones)
	// a front without a tracked excavator (fleet keyed on a front, 9 Dec): stopping inside the front is at the loader
	atLoader := !truthy(a.loaderID) && a.loadZone != nil
	if truthy(a.loaderID) {
		if lp, ok := it.loaderPos[*a.loaderID]; ok {
			atLoader = geo.Dist(lp, out.XY) <= atLoaderM
		}
	}
	res := r.cycle.Update(it.cycleSample(a, s, meta, out, atLoader))
	out.Cycle, out.CycleClose, out.LeftLoaded = res.Record, res.Close, res.LeftLoaded
	if r.cycle.Activity == detect.ActivityTravel {
		out.Activity = moveActivity(s)
	} else {
		out.Activity = string(r.cycle.Activity)
	}
	out.Loaded = r.cycle.Loaded
	// trucks being loaded, for the excavator's activity
	for _, set := range it.loadingAt {
		delete(set, unitID)
	}
	// paired area: loading counts anywhere in W, but the excavator only loads with the truck next to it
	if out.Activity == ActivityLoading && truthy(a.loaderID) && (!a.loadPaired || atLoader) {
		set := it.loadingAt[*a.loaderID]
		if set == nil {
			set = map[string]struct{}{}
			it.loadingAt[*a.loaderID] = set
		}
		set[unitID] = struct{}{}
	}
}

// parents maps the destination boxes among zones to their work areas.
func (it *Interpreter) parents(zones []*geo.Geofence) []*geo.Geofence {
	var out []*geo.Geofence
	for _, z := range zones {
		if z.Type != geo.GeofenceDestination || !truthy(z.ParentID) {
			continue
		}
		if p := it.geofences.Get(*z.ParentID); p != nil {
			if d := it.geofences.DestinationOf(p.ID); d != nil && d.ID == z.ID {
				out = append(out, p)
			}
		}
	}
	return out
}

func (it *Interpreter) haulArea(r *unitRt, s Sample, meta UnitMeta, xy geo.XY, zones []*geo.Geofence) haulArea {
	// a destination box maps to its work area (if several, the fleet's target wins)
	parents := it.parents(zones)
	a := haulArea{
		loadZone: firstOfType(zones, geo.GeofenceLoading),
		dumpGf:   firstOfType(zones, geo.GeofenceDumping),
		dFront:   pickParent(parents, geo.GeofenceLoading, meta, sideLoad),
		dDump:    pickParent(parents, geo.GeofenceDumping, meta, sideDump),
	}
	// load area = the loading geofence, or stopped/queueing within the queue radius of an excavator
	// (the radius only for fronts without a destination box)
	if a.loadZone == nil && a.dFront == nil {
		near, nearD := it.nearestLoaderZone(xy)
		slow := s.SpeedKmh < it.rules.Queue.MaxSpeedKmh
		if near != nil && it.geofences.DestinationOf(near.ID) == nil && nearD <= it.rules.Queue.RadiusM &&
			!r.cycle.Loaded && (slow || r.inLoadArea) {
			a.loadZone = near
		}
	}
	r.inLoadArea = a.loadZone != nil
	switch {
	case a.loadZone != nil:
		a.loadPaired = it.geofences.DestinationOf(a.loadZone.ID) != nil
		a.loaderID = a.loadZone.LoaderUnitID
	case a.dFront != nil:
		a.loaderID = a.dFront.LoaderUnitID
	}
	return a
}

func (it *Interpreter) cycleSample(a haulArea, s Sample, meta UnitMeta, out *Interpretation, atLoader bool) detect.CycleSample {
	cs := detect.CycleSample{
		TS: s.TS, SpeedKmh: s.SpeedKmh, StepM: out.StepM, AtLoader: atLoader, Payload: s.Payload,
		OffDuty: meta.OpStatus != "" && meta.OpStatus != mining.StatusOperating && meta.OpStatus != mining.StatusDelay,
	}
	switch {
	case a.loadZone != nil && a.loadPaired:
		cs.LoadZone = pairedRef(a.loadZone, meta, sideLoad)
	case a.loadZone != nil:
		cs.LoadZone = &detect.ZoneRef{ID: a.loadZone.ID, MaterialCode: a.loadZone.MaterialCode, LoaderUnitID: detect.Loader(a.loaderID)}
	}
	if g := a.dumpGf; g != nil {
		if dp, ok := it.dumpPoints.Get(g.ID); ok {
			cs.AtDumpPoint = geo.Dist(dp, out.XY) <= atDumpM
		}
		if it.geofences.DestinationOf(g.ID) != nil {
			cs.DumpZone = pairedRef(g, meta, sideDump)
		} else {
			cs.DumpZone = &detect.ZoneRef{ID: g.ID, MaterialCode: g.MaterialCode}
		}
	}
	if a.dFront != nil {
		cs.LoadQueueZone = pairedRef(a.dFront, meta, sideLoad)
	}
	if a.dDump != nil {
		cs.DumpQueueZone = pairedRef(a.dDump, meta, sideDump)
	}
	return cs
}

type side int

const (
	sideLoad side = iota
	sideDump
)

// target: nil when the fleet has no targets (every area counts), else whether id is the fleet's area.
func target(id string, meta UnitMeta, sd side) *bool {
	if meta.Targets == nil {
		return nil
	}
	want := meta.Targets.LoadGeofenceID
	if sd == sideDump {
		want = meta.Targets.DumpGeofenceID
	}
	return ptr(want != nil && *want == id)
}

func pairedRef(g *geo.Geofence, meta UnitMeta, sd side) *detect.ZoneRef {
	return &detect.ZoneRef{
		ID: g.ID, MaterialCode: g.MaterialCode, LoaderUnitID: detect.Loader(g.LoaderUnitID), Paired: true, Target: target(g.ID, meta, sd),
	}
}

func pickParent(parents []*geo.Geofence, t geo.GeofenceType, meta UnitMeta, sd side) *geo.Geofence {
	var first *geo.Geofence
	for _, p := range parents {
		if p.Type != t {
			continue
		}
		if tg := target(p.ID, meta, sd); tg != nil && *tg {
			return p
		}
		if first == nil {
			first = p
		}
	}
	return first
}

func firstOfType(zones []*geo.Geofence, t geo.GeofenceType) *geo.Geofence {
	for _, z := range zones {
		if z.Type == t {
			return z
		}
	}
	return nil
}

// nearestLoaderZone is the active loading geofence whose excavator is nearest to p.
func (it *Interpreter) nearestLoaderZone(p geo.XY) (*geo.Geofence, float64) {
	var best *geo.Geofence
	bestD := 0.0
	for _, g := range it.geofences.All() {
		if g.Type != geo.GeofenceLoading || !g.IsActive || !truthy(g.LoaderUnitID) {
			continue
		}
		lp, ok := it.loaderPos[*g.LoaderUnitID]
		if !ok {
			continue
		}
		if d := geo.Dist(lp, p); best == nil || d < bestD {
			best, bestD = g, d
		}
	}
	return best, bestD
}
