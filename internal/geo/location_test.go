package geo

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// Plan tolerances for turf spherical outputs (Go and V8 sin/cos/atan2 differ in the last bit):
// 0.1 m, 1e-4 km, 1e-6 deg. Projection-derived STA values use relProj. Labels, ids, codes, m, m100
// and rot are exact.
const (
	absM   = 0.1
	absKm  = 1e-4
	absDeg = 1e-6
)

const staModule = "sta-location"

type staSegJSON struct {
	ID, Road, FromNode, ToNode string
	Coordinates                []LonLat
	Active                     *bool
}

type siteJSON struct {
	Segments []struct {
		ID, Road, RoadName, FromNode, ToNode, Kind string
		LengthM, SpeedLimitKmh                     float64
		WidthM                                     *float64
		Coordinates                                []LonLat
	}
	Nodes []struct {
		ID, Kind, Name string
		Coordinates    LonLat
	}
	Geofences []struct {
		ID, Type, Name string
		SpeedLimitKmh  *float64
		Active         *bool
		Geometry       json.RawMessage
	}
}

func (s siteJSON) geo(t *testing.T) SiteGeo {
	t.Helper()
	var g SiteGeo
	for _, x := range s.Segments {
		g.Segments = append(g.Segments, RoadSegment(x))
	}
	for _, x := range s.Nodes {
		g.Nodes = append(g.Nodes, RoadNode(x))
	}
	for _, x := range s.Geofences {
		polys, err := ParsePolygonal(x.Geometry)
		if err != nil {
			t.Fatal(err)
		}
		g.Geofences = append(g.Geofences, AreaFeature{ID: x.ID, Type: GeofenceType(x.Type), Name: x.Name, SpeedLimitKmh: x.SpeedLimitKmh, Active: x.Active, Geometry: polys})
	}
	return g
}

// staEnv caches the fixtures (segment sets and locators) the cases name.
type staEnv struct {
	sets  map[string][]StaSegment
	sites map[string]SiteGeo
	locs  map[string]*Locator
}

func (e *staEnv) set(t *testing.T, name string) []StaSegment {
	t.Helper()
	if s, ok := e.sets[name]; ok {
		return s
	}
	var raw []staSegJSON
	testvec.Fixture(t, staModule, "sta:"+name, &raw)
	out := make([]StaSegment, len(raw))
	for i, x := range raw {
		out[i] = StaSegment(x)
	}
	e.sets[name] = out
	return out
}

func (e *staEnv) site(t *testing.T, name string) SiteGeo {
	t.Helper()
	if g, ok := e.sites[name]; ok {
		return g
	}
	var raw siteJSON
	testvec.Fixture(t, staModule, "site:"+name, &raw)
	g := raw.geo(t)
	e.sites[name] = g
	return g
}

func (e *staEnv) loc(t *testing.T, name string) *Locator {
	t.Helper()
	if l, ok := e.locs[name]; ok {
		return l
	}
	l, err := NewLocator(e.site(t, name))
	if err != nil {
		t.Fatal(err)
	}
	e.locs[name] = l
	return l
}

func TestStaLocationVectors(t *testing.T) {
	e := &staEnv{sets: map[string][]StaSegment{}, sites: map[string]SiteGeo{}, locs: map[string]*Locator{}}
	testvec.Run(t, staModule, map[string]testvec.Handler{
		"formatSta":          vecFormatSta,
		"chainRoad":          e.chainRoad,
		"staPoints":          e.staPoints,
		"chainOffsetAt":      e.chainOffsetAt,
		"newLocator":         e.newLocator,
		"describe":           e.describe,
		"pointAtKm":          e.pointAtKm,
		"nearestSegment":     e.nearestSegment,
		"turfDistance":       vecTurfDistance,
		"turfLength":         vecTurfLength,
		"nearestPointOnLine": vecNearestPointOnLine,
	})
}

func vecFormatSta(t *testing.T, in, out json.RawMessage) {
	var i struct{ M testvec.Num }
	var want string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	if got := format.Sta(float64(i.M)); got != want {
		t.Errorf("formatSta(%v): got %q, want %q", float64(i.M), got, want)
	}
}

func (e *staEnv) chainRoad(t *testing.T, in, out json.RawMessage) {
	var i struct{ Set string }
	var want []struct {
		Road, StartNode string
		Items           []struct {
			ID              string
			Reversed        bool
			StartM, LengthM testvec.Num
		}
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := ChainRoad(e.set(t, i.Set), NewProjection(SiteOrigin))
	if len(got) != len(want) {
		t.Fatalf("chainRoad: got %d chains, want %d", len(got), len(want))
	}
	for k, w := range want {
		g := got[k]
		if g.Road != w.Road || g.StartNode != w.StartNode || len(g.Items) != len(w.Items) {
			t.Fatalf("chain[%d]: got %s from %s with %d items, want %+v", k, g.Road, g.StartNode, len(g.Items), w)
		}
		for n, wi := range w.Items {
			gi := g.Items[n]
			if gi.ID != wi.ID || gi.Reversed != wi.Reversed {
				t.Errorf("chain[%d][%d]: got %s reversed=%v, want %s reversed=%v", k, n, gi.ID, gi.Reversed, wi.ID, wi.Reversed)
			}
			testvec.Rel(t, "startM", float64(wi.StartM), gi.StartM, relProj)
			testvec.Rel(t, "lengthM", float64(wi.LengthM), gi.LengthM, relProj)
		}
	}
}

func (e *staEnv) staPoints(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Set  string
		Step testvec.Num
	}
	var want []struct {
		Road, Label, SegmentID string
		M, Lon, Lat, Rot       testvec.Num
		M100                   bool
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := StaPoints(e.set(t, i.Set), float64(i.Step), NewProjection(SiteOrigin))
	if len(got) != len(want) {
		t.Fatalf("staPoints: got %d points, want %d", len(got), len(want))
	}
	for k, w := range want {
		g := got[k]
		if g.Road != w.Road || g.Label != w.Label || g.SegmentID != w.SegmentID || g.M100 != w.M100 {
			t.Errorf("point[%d]: got %+v, want %+v", k, g, w)
		}
		testvec.Exact(t, "m", float64(w.M), g.M)
		testvec.Exact(t, "rot", float64(w.Rot), g.Rot)
		testvec.Rel(t, "lon", float64(w.Lon), g.Lon, relProj)
		testvec.Rel(t, "lat", float64(w.Lat), g.Lat, relProj)
	}
}

func (e *staEnv) chainOffsetAt(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Set, SegmentID string
		OffsetM        float64
	}
	var want *testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got, ok := ChainOffsetAt(e.set(t, i.Set), i.SegmentID, i.OffsetM, NewProjection(SiteOrigin))
	if ok != (want != nil) {
		t.Fatalf("chainOffsetAt: got %v %v, want %v", got, ok, want)
	}
	if ok {
		testvec.Rel(t, "chainOffsetAt", float64(*want), got, relProj)
	}
}

func (e *staEnv) newLocator(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Site    *siteJSON
		Fixture string
	}
	testvec.Decode(t, in, &i)
	var g SiteGeo
	if i.Site != nil {
		g = i.Site.geo(t)
	} else {
		g = e.site(t, i.Fixture)
	}
	l, err := NewLocator(g)
	if msg, ok := testvec.Throws(out); ok {
		if err == nil || err.Error() != msg {
			t.Fatalf("newLocator: got error %v, want %q", err, msg)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	var want testvec.Num
	testvec.Decode(t, out, &want)
	testvec.Abs(t, "mainRoadLengthM", float64(want), l.MainRoadLengthM(), absM)
}

type posIn struct {
	Fixture  string
	Lon, Lat testvec.Num
}

func strEq(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func (e *staEnv) describe(t *testing.T, in, out json.RawMessage) {
	var i posIn
	testvec.Decode(t, in, &i)
	got := e.loc(t, i.Fixture).Describe(float64(i.Lon), float64(i.Lat))
	if msg, ok := testvec.Throws(out); ok {
		// turf point() threw on NaN; the port answers with the unknown label and nothing else.
		if got != (LocationInfo{Label: unknownLabel}) {
			t.Errorf("describe (old threw %q): got %+v", msg, got)
		}
		return
	}
	var want struct {
		Label                           string
		Km, DistanceToRoadM             *testvec.Num
		RoadCode, SegmentID, GeofenceID *string
	}
	testvec.Decode(t, out, &want)
	if got.Label != want.Label || !strEq(got.RoadCode, want.RoadCode) || !strEq(got.SegmentID, want.SegmentID) || !strEq(got.GeofenceID, want.GeofenceID) {
		t.Errorf("describe: got %q %v %v %v, want %+v", got.Label, got.RoadCode, got.SegmentID, got.GeofenceID, want)
	}
	checkOptNum(t, "km", want.Km, got.Km, absKm)
	checkOptNum(t, "distanceToRoadM", want.DistanceToRoadM, got.DistanceToRoadM, absM)
}

func checkOptNum(t *testing.T, field string, want *testvec.Num, got *float64, abs float64) {
	t.Helper()
	if (want == nil) != (got == nil) {
		t.Errorf("%s: got %v, want %v", field, got, want)
		return
	}
	if want != nil {
		testvec.Abs(t, field, float64(*want), *got, abs)
	}
}

func (e *staEnv) pointAtKm(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Fixture string
		Km      testvec.Num
	}
	var want [2]testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := e.loc(t, i.Fixture).PointAtKm(float64(i.Km))
	testvec.Abs(t, "lon", float64(want[0]), got[0], absDeg)
	testvec.Abs(t, "lat", float64(want[1]), got[1], absDeg)
}

func (e *staEnv) nearestSegment(t *testing.T, in, out json.RawMessage) {
	var i posIn
	var want struct {
		ID        string
		DistanceM testvec.Num
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	s, d := e.loc(t, i.Fixture).NearestSegment(float64(i.Lon), float64(i.Lat))
	if s.ID != want.ID {
		t.Errorf("nearestSegment: got %s, want %s", s.ID, want.ID)
	}
	testvec.Abs(t, "distanceM", float64(want.DistanceM), d, absM)
}

// unitOf maps a turf units option to the factor and the plan tolerance in that unit.
func unitOf(t *testing.T, units string) (factor, abs float64) {
	t.Helper()
	switch units {
	case "meters":
		return turfMeters(), absM
	case "kilometers":
		return turfKilometers(), absKm
	}
	t.Fatalf("unknown units %q", units)
	return 0, 0
}

func vecTurfDistance(t *testing.T, in, out json.RawMessage) {
	var i struct {
		A, B  LonLat
		Units string
	}
	var want testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	f, abs := unitOf(t, i.Units)
	testvec.Abs(t, "distance", float64(want), turfDistance(i.A, i.B, f), abs)
}

func vecTurfLength(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Line  []LonLat
		Units string
	}
	var want testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	f, abs := unitOf(t, i.Units)
	testvec.Abs(t, "length", float64(want), turfLength(i.Line, f), abs)
}

func vecNearestPointOnLine(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Line  []LonLat
		P     LonLat
		Units string
	}
	var want struct {
		Pt             [2]testvec.Num
		Location, Dist testvec.Num
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	f, abs := unitOf(t, i.Units)
	pt, loc, dist := nearestPointOnLine(i.Line, i.P, f)
	testvec.Abs(t, "lon", float64(want.Pt[0]), pt[0], absDeg)
	testvec.Abs(t, "lat", float64(want.Pt[1]), pt[1], absDeg)
	testvec.Abs(t, "location", float64(want.Location), loc, abs)
	testvec.Abs(t, "dist", float64(want.Dist), dist, abs)
}

// Not a vector case: a negative step never ended in the old loop; the port returns no points.
func TestStaPointsNegativeStep(t *testing.T) {
	segs := []StaSegment{{ID: "A", Road: "R", FromNode: "a", ToNode: "b", Coordinates: []LonLat{{116.85, -0.62}, {116.86, -0.62}}}}
	if got := StaPoints(segs, -50, NewProjection(SiteOrigin)); len(got) != 0 {
		t.Errorf("StaPoints(step -50): got %d points, want 0", len(got))
	}
}

// Not a vector case: with duplicate ids the old chainRoad threw (left[0] undefined) after every id
// was visited; the port stops instead of looping forever.
func TestChainRoadDuplicateIDsEnds(t *testing.T) {
	s := StaSegment{ID: "A", Road: "R", FromNode: "a", ToNode: "b", Coordinates: []LonLat{{116.85, -0.62}, {116.86, -0.62}}}
	if got := ChainRoad([]StaSegment{s, s}, NewProjection(SiteOrigin)); len(got) != 1 || len(got[0].Items) != 1 {
		t.Errorf("ChainRoad(duplicate ids): got %+v", got)
	}
}
