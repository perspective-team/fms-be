package interp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// relProj is the plan's tolerance for values derived from the projection (V8 and Go cos may differ
// in the last bit): stepM, fuel.distanceM, projected points and unrounded distance sums. Every other
// float is compared bit for bit (testvec.Exact policy).
const relProj = 1e-12

var projKeys = map[string]bool{
	"stepM": true, "distanceM": true, "x": true, "y": true, "distLoaded": true, "distEmpty": true,
	"minX": true, "minY": true, "maxX": true, "maxY": true,
}

func TestVectors(t *testing.T) {
	var def Rules
	testvec.Fixture(t, "interpreter", "DEFAULT_INTERPRETER_RULES", &def)
	if !reflect.DeepEqual(def, DefaultRules) {
		t.Errorf("DefaultRules = %+v, want %+v", DefaultRules, def)
	}
	var siteRoads []RoadInput
	testvec.Fixture(t, "interpreter", "siteRoads", &siteRoads)
	fixtures := map[string][]RoadInput{"siteRoads": siteRoads}
	testvec.Run(t, "interpreter", map[string]testvec.Handler{
		"prepareRoads": func(t *testing.T, in, out json.RawMessage) { vecPrepareRoads(t, fixtures, in, out) },
		"interp":       func(t *testing.T, in, out json.RawMessage) { vecInterp(t, fixtures, in, out) },
	})
}

func vecPrepareRoads(t *testing.T, fixtures map[string][]RoadInput, in, out json.RawMessage) {
	var v struct {
		Origin  geo.LonLat  `json:"origin"`
		Fixture string      `json:"fixture"`
		Roads   []RoadInput `json:"roads"`
	}
	testvec.Decode(t, in, &v)
	roads := v.Roads
	if v.Fixture != "" {
		roads = fixtures[v.Fixture]
	}
	got := PrepareRoads(geo.NewProjection(v.Origin), roads)
	enc := make([]any, len(got))
	for i, r := range got {
		pts := make([]any, len(r.Pts))
		for j, p := range r.Pts {
			pts[j] = xyJSON(p)
		}
		enc[i] = map[string]any{
			"id": r.ID, "road": r.Road, "speedLimitKmh": r.SpeedLimitKmh, "widthM": r.WidthM, "pts": pts,
			"bbox": map[string]any{"minX": jsf(r.BBox.MinX), "minY": jsf(r.BBox.MinY), "maxX": jsf(r.BBox.MaxX), "maxY": jsf(r.BBox.MaxY)},
		}
	}
	reportDiffs(t, "", diffJSON(t, out, enc))
}

type gfJSON struct {
	ID            string           `json:"id"`
	Name          string           `json:"name"`
	Type          geo.GeofenceType `json:"type"`
	SpeedLimitKmh *float64         `json:"speedLimitKmh"`
	MaterialCode  *string          `json:"materialCode"`
	LoaderUnitID  *string          `json:"loaderUnitId"`
	NodeID        *string          `json:"nodeId"`
	IsActive      bool             `json:"isActive"`
	ParentID      *string          `json:"parentId"`
	Props         map[string]any   `json:"props"`
	Geometry      json.RawMessage  `json:"geometry"`
}

func geofenceInputs(t testing.TB, gs []gfJSON) []geo.GeofenceInput {
	t.Helper()
	out := make([]geo.GeofenceInput, len(gs))
	for i, g := range gs {
		polys, err := geo.ParsePolygonal(g.Geometry)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = geo.GeofenceInput{
			ID: g.ID, Name: g.Name, Type: g.Type, SpeedLimitKmh: g.SpeedLimitKmh, MaterialCode: g.MaterialCode,
			LoaderUnitID: g.LoaderUnitID, NodeID: g.NodeID, ParentID: g.ParentID, IsActive: g.IsActive,
			Props: g.Props, Geometry: polys,
		}
	}
	return out
}

// pointMap is a PointLookup over a plain map (the worker's site context has its own).
type pointMap map[string]geo.XY

func (m pointMap) Get(id string) (geo.XY, bool) {
	p, ok := m[id]
	return p, ok
}

func dumpPointsOf(l []LoaderPos) pointMap {
	m := pointMap{}
	for _, e := range l {
		m[e.ID] = e.XY
	}
	return m
}

type interpIn struct {
	Origin       geo.LonLat         `json:"origin"`
	Geofences    []gfJSON           `json:"geofences"`
	Roads        []RoadInput        `json:"roads"`
	RoadsFixture string             `json:"roadsFixture"`
	RoadPatch    map[string]float64 `json:"roadPatch"`
	DumpPoints   []LoaderPos        `json:"dumpPoints"`
	Rules        *Rules             `json:"rules"`
	Ops          []interpOp         `json:"ops"`
}

type interpOp struct {
	Process *struct {
		UnitID string   `json:"unitId"`
		Sample Sample   `json:"sample"` // keys match the Sample fields case-insensitively
		Meta   UnitMeta `json:"meta"`
	} `json:"process"`
	RoadLimit *struct {
		P       Point    `json:"p"`
		Heading *float64 `json:"heading"`
	} `json:"roadLimit"`
	SetSpeedSigns *[]geo.SpeedSign `json:"setSpeedSigns"`
	SetRules      *Rules           `json:"setRules"`
	Restore       bool             `json:"restore"`
}

// interpRun replays the ops of one case; signs and rules are set again after a restart.
type interpRun struct {
	v     interpIn
	roads []RoadInput
	gfs   []geo.GeofenceInput
	it    *Interpreter
	signs *[]geo.SpeedSign
	rules *Rules
}

func (x *interpRun) build() *Interpreter {
	proj := geo.NewProjection(x.v.Origin)
	roads := PrepareRoads(proj, x.roads)
	for i := range roads {
		if kmh, ok := x.v.RoadPatch[roads[i].ID]; ok {
			roads[i].SpeedLimitKmh = kmh
		}
	}
	r := DefaultRules
	if x.v.Rules != nil {
		r = *x.v.Rules
	}
	return New(proj, geo.NewGeofenceIndex(proj, x.gfs), roads, dumpPointsOf(x.v.DumpPoints), r)
}

func (x *interpRun) step(t *testing.T, op interpOp) any {
	t.Helper()
	switch {
	case op.Process != nil:
		return outJSON(x.it.Process(op.Process.Sample, op.Process.UnitID, op.Process.Meta))
	case op.RoadLimit != nil:
		return x.it.RoadLimit(op.RoadLimit.P.xy(), op.RoadLimit.Heading)
	case op.SetSpeedSigns != nil:
		x.signs = op.SetSpeedSigns
		x.it.SetSpeedSigns(*x.signs)
	case op.SetRules != nil:
		x.rules = op.SetRules
		x.it.SetRules(*x.rules)
	case op.Restore:
		return x.restart(t)
	default:
		t.Fatal("empty op")
	}
	return nil
}

// restart is a worker restart: snapshot, JSON round trip, a new interpreter restores it.
func (x *interpRun) restart(t *testing.T) json.RawMessage {
	t.Helper()
	b, err := jsjson.Marshal(x.it.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	x.it = x.build()
	if x.signs != nil {
		x.it.SetSpeedSigns(*x.signs)
	}
	if x.rules != nil {
		x.it.SetRules(*x.rules)
	}
	x.it.Restore(st)
	return b
}

func vecInterp(t *testing.T, fixtures map[string][]RoadInput, in, out json.RawMessage) {
	x := &interpRun{}
	testvec.Decode(t, in, &x.v)
	x.roads = x.v.Roads
	if x.v.RoadsFixture != "" {
		x.roads = fixtures[x.v.RoadsFixture]
	}
	x.gfs = geofenceInputs(t, x.v.Geofences)
	x.it = x.build()
	steps := make([]any, len(x.v.Ops))
	for i, op := range x.v.Ops {
		steps[i] = x.step(t, op)
	}
	it := x.it
	var want struct {
		Steps    []json.RawMessage `json:"steps"`
		Snapshot json.RawMessage   `json:"snapshot"`
	}
	testvec.Decode(t, out, &want)
	if len(want.Steps) != len(steps) {
		t.Fatalf("%d steps, want %d", len(steps), len(want.Steps))
	}
	var diffs []string
	for i, s := range steps {
		for _, d := range diffJSON(t, want.Steps[i], s) {
			diffs = append(diffs, fmt.Sprintf("step %d%s", i, d))
		}
	}
	snap := it.Snapshot()
	for _, d := range diffJSON(t, want.Snapshot, snap) {
		diffs = append(diffs, "snapshot"+d)
	}
	reportDiffs(t, "", diffs)
	checkSnapshotKeys(t, want.Snapshot, snap)
}

// checkSnapshotKeys compares the key order of the snapshot and of each unit with the TS.
func checkSnapshotKeys(t *testing.T, want json.RawMessage, got State) {
	t.Helper()
	b, err := jsjson.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if w, g := objectKeys(t, want), objectKeys(t, b); !slices.Equal(w, g) {
		t.Errorf("snapshot keys %v, want %v", g, w)
	}
	var w, g struct{ Units json.RawMessage }
	if json.Unmarshal(want, &w) != nil || json.Unmarshal(b, &g) != nil {
		t.Fatal("snapshot units")
	}
	if wk, gk := objectKeys(t, w.Units), objectKeys(t, g.Units); !slices.Equal(wk, gk) {
		t.Errorf("unit order %v, want %v", gk, wk)
	}
	var wu, gu map[string]json.RawMessage
	if json.Unmarshal(w.Units, &wu) != nil || json.Unmarshal(g.Units, &gu) != nil {
		t.Fatal("snapshot units")
	}
	for id, raw := range wu {
		if wk, gk := objectKeys(t, raw), objectKeys(t, gu[id]); !slices.Equal(wk, gk) {
			t.Errorf("unit %s keys %v, want %v", id, gk, wk)
		}
	}
}

func objectKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var ks []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		ks = append(ks, k.(string)) //nolint:forcetypeassert // object keys are strings
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return ks
}

func xyJSON(p geo.XY) map[string]any { return map[string]any{"x": p.X, "y": p.Y} }

func ids(gs []*geo.Geofence) []string {
	out := make([]string, len(gs))
	for i, g := range gs {
		out[i] = g.ID
	}
	return out
}

// outJSON is the interp-file `out` encoding of tools/replay/record.ts (no xy, geofences as ids).
// Fields in record.ts key order, so the encoding usually equals the recorded bytes (fast path).
type outEnc struct {
	TS              int64                  `json:"ts"`
	StepM           float64                `json:"stepM"`
	Entered         []string               `json:"entered"`
	Exited          []exitEnc              `json:"exited"`
	Zones           []string               `json:"zones"`
	Activity        string                 `json:"activity"`
	AutoStatus      autoEnc                `json:"autoStatus"`
	Loaded          bool                   `json:"loaded"`
	LimitKmh        *float64               `json:"limitKmh"`
	LimitRef        *string                `json:"limitRef"`
	RoadID          *string                `json:"roadId"`
	Cycle           *detect.CycleRecord    `json:"cycle"`
	CycleClose      *detect.CycleClose     `json:"cycleClose"`
	LeftLoaded      *detect.LeftLoaded     `json:"leftLoaded"`
	Overspeed       *detect.OverspeedEvent `json:"overspeed"`
	OverspeedActive bool                   `json:"overspeedActive"`
	Idle            *detect.IdleSignal     `json:"idle"`
	Fuel            *fuelEnc               `json:"fuel"`
}

type exitEnc struct {
	ID          string  `json:"id"`
	EnteredAt   int64   `json:"enteredAt"`
	ExitedAt    int64   `json:"exitedAt"`
	MaxSpeedKmh float64 `json:"maxSpeedKmh"`
}

type autoEnc struct {
	Status string  `json:"status"`
	Reason *string `json:"reason"`
}

type fuelEnc struct {
	HourStart int64   `json:"hourStart"`
	InL       float64 `json:"inL"`
	OutL      float64 `json:"outL"`
	UsedL     float64 `json:"usedL"`
	EngineS   float64 `json:"engineS"`
	IdleS     float64 `json:"idleS"`
	IdleFuelL float64 `json:"idleFuelL"`
	WorkingS  float64 `json:"workingS"`
	DistanceM float64 `json:"distanceM"`
}

func outJSON(r *Interpretation) any {
	if r == nil {
		return nil
	}
	exited := make([]exitEnc, len(r.Exited))
	for i, x := range r.Exited {
		exited[i] = exitEnc{x.Geofence.ID, x.EnteredAt, x.ExitedAt, x.MaxSpeedKmh}
	}
	o := &outEnc{
		TS: r.TS, StepM: r.StepM, Entered: ids(r.Entered), Exited: exited, Zones: ids(r.Zones), Activity: r.Activity,
		AutoStatus: autoEnc{string(r.AutoStatus.Status), r.AutoStatus.Reason}, Loaded: r.Loaded,
		LimitKmh: r.LimitKmh, LimitRef: r.LimitRef, RoadID: r.RoadID, Cycle: r.Cycle, CycleClose: r.CycleClose,
		LeftLoaded: r.LeftLoaded, Overspeed: r.Overspeed, OverspeedActive: r.OverspeedActive, Idle: r.Idle,
	}
	if f := r.Fuel; f != nil {
		o.Fuel = &fuelEnc{f.HourStart, f.InL, f.OutL, f.UsedL, f.EngineS, f.IdleS, f.IdleFuelL, f.WorkingS, f.DistanceM}
	}
	return o
}

// diffJSON compares got (encoded with encoding/json) with the exporter's JSON field by field and
// returns one line per difference.
func diffJSON(t testing.TB, want json.RawMessage, got any) []string {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("want: %v", err)
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatalf("got: %v", err)
	}
	var out []string
	diffValue("", "", w, g, &out)
	return out
}

// jsf writes the floats JSON cannot carry like the exporter does (an empty bbox is ±Infinity).
func jsf(f float64) any {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return f
}

// num turns the exporter's number strings back into float64.
func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		switch x {
		case "NaN":
			return math.NaN(), true
		case "Infinity":
			return math.Inf(1), true
		case "-Infinity":
			return math.Inf(-1), true
		case "-0":
			return math.Copysign(0, -1), true
		}
	}
	return 0, false
}

func sameNum(key string, w, g float64) bool {
	if math.Float64bits(w) == math.Float64bits(g) || (math.IsNaN(w) && math.IsNaN(g)) {
		return true
	}
	finite := !math.IsNaN(w) && !math.IsInf(w, 0) && !math.IsNaN(g) && !math.IsInf(g, 0)
	return projKeys[key] && finite && math.Abs(g-w) <= relProj*math.Abs(w)
}

func diffValue(path, key string, w, g any, out *[]string) {
	if wn, ok := num(w); ok {
		if gn, ok := num(g); ok && sameNum(key, wn, gn) {
			return
		}
		*out = append(*out, fmt.Sprintf("%s: got %v, want %v", path, g, w))
		return
	}
	switch wv := w.(type) {
	case map[string]any:
		gv, ok := g.(map[string]any)
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: got %v, want object", path, g))
			return
		}
		diffObject(path, wv, gv, out)
	case []any:
		gv, ok := g.([]any)
		if !ok || len(gv) != len(wv) {
			*out = append(*out, fmt.Sprintf("%s: got %v, want %v", path, g, w))
			return
		}
		for i := range wv {
			diffValue(fmt.Sprintf("%s[%d]", path, i), key, wv[i], gv[i], out)
		}
	default:
		if w != g {
			*out = append(*out, fmt.Sprintf("%s: got %v, want %v", path, g, w))
		}
	}
}

func diffObject(path string, w, g map[string]any, out *[]string) {
	keys := map[string]bool{}
	for k := range w {
		keys[k] = true
	}
	for k := range g {
		keys[k] = true
	}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		wx, wok := w[k]
		gx, gok := g[k]
		// a cycle zone ref: TS writes loaderUnitId null where Go omits it (detect.ZoneRef omitempty)
		if k == "loaderUnitId" && wok != gok && wx == nil && gx == nil {
			continue
		}
		if wok != gok {
			*out = append(*out, fmt.Sprintf("%s.%s: present %v, want %v", path, k, gok, wok))
			continue
		}
		diffValue(path+"."+k, k, wx, gx, out)
	}
}

func reportDiffs(t testing.TB, prefix string, diffs []string) {
	t.Helper()
	for i, d := range diffs {
		if i == 20 {
			t.Errorf("%s... %d diffs in all", prefix, len(diffs))
			return
		}
		t.Errorf("%s%s", prefix, d)
	}
}

// AssignRulesInPlace reaches the idle detector of a unit already seen; SetRules (the TS setRules) does not.
func TestAssignRulesInPlace(t *testing.T) {
	run := func(apply func(*Interpreter, Rules)) *detect.IdleSignal {
		proj := geo.NewProjection(geo.SiteOrigin)
		it := New(proj, geo.NewGeofenceIndex(proj, nil), nil, pointMap{}, DefaultRules)
		meta := UnitMeta{ID: "DZ-1", Cls: "pickup"}
		s := Sample{TS: 1_000, Lon: geo.SiteOrigin[0], Lat: geo.SiteOrigin[1], Ignition: true}
		it.Process(s, "DZ-1", meta) // idle since 1 s, rule 5 min
		r := DefaultRules
		r.Idle.MinMinutes = 1
		apply(it, r)
		s.TS = 1_000 + 61_000
		return it.Process(s, "DZ-1", meta).Idle
	}
	if got := run((*Interpreter).AssignRulesInPlace); got == nil || got.Kind != detect.IdleStart {
		t.Errorf("AssignRulesInPlace: idle = %+v, want idle_start after 1 min", got)
	}
	if got := run((*Interpreter).SetRules); got != nil {
		t.Errorf("SetRules: idle = %+v, want nil (detector keeps 5 min)", got)
	}
}
