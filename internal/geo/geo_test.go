package geo

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

// relProj is the plan's tolerance for values derived from the projection or atan2: V8 and Go
// cos/atan2 may differ in the last bit. Everything else is exact.
const relProj = 1e-12

type gfJSON struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Type          GeofenceType    `json:"type"`
	SpeedLimitKmh *float64        `json:"speedLimitKmh"`
	MaterialCode  *string         `json:"materialCode"`
	LoaderUnitID  *string         `json:"loaderUnitId"`
	NodeID        *string         `json:"nodeId"`
	IsActive      bool            `json:"isActive"`
	ParentID      *string         `json:"parentId"`
	Props         map[string]any  `json:"props"`
	Geometry      json.RawMessage `json:"geometry"`
}

func toInputs(t *testing.T, gs []gfJSON) []GeofenceInput {
	t.Helper()
	out := make([]GeofenceInput, len(gs))
	for i, g := range gs {
		polys, err := ParsePolygonal(g.Geometry)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = GeofenceInput{
			ID: g.ID, Name: g.Name, Type: g.Type, SpeedLimitKmh: g.SpeedLimitKmh, MaterialCode: g.MaterialCode,
			LoaderUnitID: g.LoaderUnitID, NodeID: g.NodeID, ParentID: g.ParentID, IsActive: g.IsActive,
			Props: g.Props, Geometry: polys,
		}
	}
	return out
}

// idxIn is the input of every GeofenceIndex case: inline inputs or the site fixture.
type idxIn struct {
	Origin   LonLat
	Inputs   []gfJSON
	Fixture  string
	ParentID string
	ID       string
	P        XY
}

type limitJSON struct {
	Kmh float64
	Ref string
}

type xyOut struct{ X, Y testvec.Num }

type bboxOut struct{ MinX, MinY, MaxX, MaxY testvec.Num }

func checkLimit(t *testing.T, want *limitJSON, kmh float64, ref string, ok bool) {
	t.Helper()
	if (want != nil) != ok || (ok && (want.Kmh != kmh || want.Ref != ref)) {
		t.Errorf("zoneLimit: got %v %q %v, want %+v", kmh, ref, ok, want)
	}
}

func checkXY(t *testing.T, field string, want xyOut, got XY) {
	t.Helper()
	testvec.Rel(t, field+".x", float64(want.X), got.X, relProj)
	testvec.Rel(t, field+".y", float64(want.Y), got.Y, relProj)
}

// vecEnv holds the site fixture shared by the handlers.
type vecEnv struct {
	site     []GeofenceInput
	siteGeom map[string]Polygons
}

func (e *vecEnv) inputsOf(t *testing.T, in idxIn) []GeofenceInput {
	t.Helper()
	if in.Fixture == "siteGeofences" {
		return e.site
	}
	return toInputs(t, in.Inputs)
}

func TestGeoVectors(t *testing.T) {
	var siteRaw []gfJSON
	testvec.Fixture(t, "geo", "siteGeofences", &siteRaw)
	e := &vecEnv{site: toInputs(t, siteRaw), siteGeom: map[string]Polygons{}}
	for _, g := range e.site {
		e.siteGeom[g.ID] = g.Geometry
	}
	testvec.Run(t, "geo", map[string]testvec.Handler{
		"toXY":                  vecToXY,
		"toLonLat":              vecToLonLat,
		"dist":                  vecDist,
		"headingDeg":            vecHeadingDeg,
		"distToSegment":         vecDistToSegment,
		"pointInRing":           vecPointInRing,
		"bboxOf":                vecBBoxOf,
		"inBBox":                vecInBBox,
		"booleanPointInPolygon": e.booleanPointInPolygon,
		"pitAt":                 vecPitAt,
		"destinationOf":         e.destinationOf,
		"get":                   e.get,
		"containing":            e.containing,
		"load":                  e.load,
		"zoneLimit":             vecZoneLimit,
		"signLimit":             vecSignLimit,
		"signsBySegment":        vecSignsBySegment,
		"limitFromText":         vecLimitFromText,
		"sniffMapFile":          vecSniffMapFile,
		"tmsRow":                vecTMSRow,
	})
}

func vecSniffMapFile(t *testing.T, in, out json.RawMessage) {
	var i struct{ Head []int }
	var want *string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	head := make([]byte, len(i.Head))
	for k, b := range i.Head {
		head[k] = byte(b)
	}
	got := SniffMapFile(head)
	if (want == nil && got != "") || (want != nil && *want != got) {
		t.Errorf("sniffMapFile(%v): got %q, want %v", i.Head, got, want)
	}
}

func vecTMSRow(t *testing.T, in, out json.RawMessage) {
	var i struct{ Z, Y int }
	var want int
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	if got := TMSRow(i.Z, i.Y); got != want {
		t.Errorf("tmsRow(%d, %d): got %d, want %d", i.Z, i.Y, got, want)
	}
}

func vecToXY(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Origin   LonLat
		Lon, Lat float64
	}
	var want xyOut
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	checkXY(t, "toXY", want, NewProjection(i.Origin).ToXY(i.Lon, i.Lat))
}

func vecToLonLat(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Origin LonLat
		X, Y   float64
	}
	var want [2]testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := NewProjection(i.Origin).ToLonLat(i.X, i.Y)
	testvec.Rel(t, "lon", float64(want[0]), got[0], relProj)
	testvec.Rel(t, "lat", float64(want[1]), got[1], relProj)
}

func vecDist(t *testing.T, in, out json.RawMessage) {
	var i struct{ A, B XY }
	var want testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	testvec.Exact(t, "dist", float64(want), Dist(i.A, i.B))
}

func vecHeadingDeg(t *testing.T, in, out json.RawMessage) {
	var i struct{ A, B XY }
	var want testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	testvec.Rel(t, "headingDeg", float64(want), HeadingDeg(i.A, i.B), relProj)
}

func vecDistToSegment(t *testing.T, in, out json.RawMessage) {
	var i struct{ P, A, B XY }
	var want testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	testvec.Exact(t, "distToSegment", float64(want), DistToSegment(i.P, i.A, i.B))
}

func vecPointInRing(t *testing.T, in, out json.RawMessage) {
	var i struct {
		P    XY
		Ring []XY
	}
	var want bool
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	if got := PointInRing(i.P, i.Ring); got != want {
		t.Errorf("pointInRing: got %v, want %v", got, want)
	}
}

func vecBBoxOf(t *testing.T, in, out json.RawMessage) {
	var i struct{ Points []XY }
	var want bboxOut
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := BBoxOf(i.Points)
	testvec.Exact(t, "minX", float64(want.MinX), got.MinX)
	testvec.Exact(t, "minY", float64(want.MinY), got.MinY)
	testvec.Exact(t, "maxX", float64(want.MaxX), got.MaxX)
	testvec.Exact(t, "maxY", float64(want.MaxY), got.MaxY)
}

func vecInBBox(t *testing.T, in, out json.RawMessage) {
	var i struct {
		P   XY
		B   BBox
		Pad float64
	}
	var want bool
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	if got := InBBox(i.P, i.B, i.Pad); got != want {
		t.Errorf("inBBox: got %v, want %v", got, want)
	}
}

func (e *vecEnv) booleanPointInPolygon(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Pt       LonLat
		Geometry json.RawMessage
		ID       string
	}
	var want bool
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	polys, ok := e.siteGeom[i.ID]
	if i.ID == "" {
		var err error
		if polys, err = ParsePolygonal(i.Geometry); err != nil {
			t.Fatal(err)
		}
	} else if !ok {
		t.Fatalf("no site geofence %q", i.ID)
	}
	if got := BooleanPointInPolygon(i.Pt, polys); got != want {
		t.Errorf("booleanPointInPolygon: got %v, want %v", got, want)
	}
}

func vecPitAt(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Lon, Lat float64
		Pits     []struct {
			Name     string
			Geometry json.RawMessage
		}
	}
	var want *string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	pits := make([]PitArea, len(i.Pits))
	for k, p := range i.Pits {
		polys, err := ParsePolygonal(p.Geometry)
		if err != nil {
			t.Fatal(err)
		}
		pits[k] = PitArea{Name: p.Name, Geometry: polys}
	}
	name, ok := PitAt(i.Lon, i.Lat, pits)
	if (want != nil) != ok || (ok && *want != name) {
		t.Errorf("pitAt: got %q %v, want %v", name, ok, want)
	}
}

func (e *vecEnv) destinationOf(t *testing.T, in, out json.RawMessage) {
	var i idxIn
	var want *string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	g := NewGeofenceIndex(NewProjection(i.Origin), e.inputsOf(t, i)).DestinationOf(i.ParentID)
	if (want != nil) != (g != nil) || (g != nil && g.ID != *want) {
		t.Errorf("destinationOf: got %+v, want %v", g, want)
	}
}

func (e *vecEnv) get(t *testing.T, in, out json.RawMessage) {
	var i idxIn
	var want *struct{ ID, Name string }
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	g := NewGeofenceIndex(NewProjection(i.Origin), e.inputsOf(t, i)).Get(i.ID)
	if (want != nil) != (g != nil) || (g != nil && (g.ID != want.ID || g.Name != want.Name)) {
		t.Errorf("get: got %+v, want %+v", g, want)
	}
}

func (e *vecEnv) containing(t *testing.T, in, out json.RawMessage) {
	var i idxIn
	var want struct {
		Hits []struct {
			ID       string
			ParentID *string
		}
		Limit *limitJSON
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	idx := NewGeofenceIndex(NewProjection(i.Origin), e.inputsOf(t, i))
	zones := idx.Containing(i.P)
	if len(zones) != len(want.Hits) {
		t.Fatalf("containing: got %d zones, want %+v", len(zones), want.Hits)
	}
	for k, z := range zones {
		w := want.Hits[k]
		if z.ID != w.ID || (z.ParentID == nil) != (w.ParentID == nil) || (w.ParentID != nil && *z.ParentID != *w.ParentID) {
			t.Errorf("containing[%d]: got %s, want %+v", k, z.ID, w)
		}
	}
	kmh, ref, ok := idx.ZoneLimit(zones)
	checkLimit(t, want.Limit, kmh, ref, ok)
}

func (e *vecEnv) load(t *testing.T, in, out json.RawMessage) {
	var i idxIn
	var want []struct {
		ID    string
		Polys [][][]xyOut
		BBox  bboxOut
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	all := NewGeofenceIndex(NewProjection(i.Origin), e.inputsOf(t, i)).All()
	if len(all) != len(want) {
		t.Fatalf("load: got %d geofences, want %d", len(all), len(want))
	}
	for k, g := range all {
		w := want[k]
		if g.ID != w.ID || len(g.Polys) != len(w.Polys) {
			t.Fatalf("load[%d]: got %s with %d polys, want %s with %d", k, g.ID, len(g.Polys), w.ID, len(w.Polys))
		}
		for pi := range w.Polys {
			for ri := range w.Polys[pi] {
				for vi, c := range w.Polys[pi][ri] {
					checkXY(t, g.ID, c, g.Polys[pi][ri][vi])
				}
			}
		}
		testvec.Rel(t, "minX", float64(w.BBox.MinX), g.BBox.MinX, relProj)
		testvec.Rel(t, "minY", float64(w.BBox.MinY), g.BBox.MinY, relProj)
		testvec.Rel(t, "maxX", float64(w.BBox.MaxX), g.BBox.MaxX, relProj)
		testvec.Rel(t, "maxY", float64(w.BBox.MaxY), g.BBox.MaxY, relProj)
	}
}

func vecZoneLimit(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Zones []struct {
			ID            string
			Type          GeofenceType
			SpeedLimitKmh *float64
		}
	}
	var want *limitJSON
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	zones := make([]*Geofence, len(i.Zones))
	for k, z := range i.Zones {
		zones[k] = &Geofence{ID: z.ID, Type: z.Type, SpeedLimitKmh: z.SpeedLimitKmh}
	}
	kmh, ref, ok := NewGeofenceIndex(NewProjection(SiteOrigin), nil).ZoneLimit(zones)
	checkLimit(t, want, kmh, ref, ok)
}

func vecSignLimit(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Signs     []SpeedSign
		SegmentID string
		OffsetM   float64
		Dir       SignDirection
	}
	var want *SpeedSign
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := SignLimit(i.Signs, i.SegmentID, i.OffsetM, i.Dir)
	if (want != nil) != (got != nil) || (got != nil && *got != *want) {
		t.Errorf("signLimit: got %+v, want %+v", got, want)
	}
}

func vecSignsBySegment(t *testing.T, in, out json.RawMessage) {
	var i struct{ Signs []SpeedSign }
	var want [][2]json.RawMessage
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := SignsBySegment(i.Signs)
	if len(got) != len(want) {
		t.Fatalf("signsBySegment: got %d groups, want %d", len(got), len(want))
	}
	for _, pair := range want {
		var seg string
		var list []SpeedSign
		testvec.Decode(t, pair[0], &seg)
		testvec.Decode(t, pair[1], &list)
		g := got[seg]
		if len(g) != len(list) {
			t.Fatalf("signsBySegment[%s]: got %+v, want %+v", seg, g, list)
		}
		for k := range list {
			if g[k] != list[k] {
				t.Errorf("signsBySegment[%s][%d]: got %+v, want %+v", seg, k, g[k], list[k])
			}
		}
	}
}

func vecLimitFromText(t *testing.T, in, out json.RawMessage) {
	var i struct{ Text *string }
	var want *int
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	text := ""
	if i.Text != nil {
		text = *i.Text
	}
	n, ok := LimitFromText(text)
	if (want != nil) != ok || (ok && *want != n) {
		t.Errorf("limitFromText: got %d %v, want %v", n, ok, want)
	}
}

// Not a vector case (JSON cannot carry NaN or Infinity): non-finite points are outside, as turf
// returns false, instead of panicking in the exact orient2d.
func TestBooleanPointInPolygonNonFinite(t *testing.T) {
	sq := Polygons{{{{0, 0}, {1, 0}, {1, 1}, {0, 1}, {0, 0}}}}
	for _, p := range []LonLat{{math.NaN(), 0.5}, {math.Inf(1), 0}, {0.5, math.Inf(-1)}} {
		if BooleanPointInPolygon(p, sq) {
			t.Errorf("BooleanPointInPolygon(%v): want false", p)
		}
	}
	if name, ok := PitAt(math.NaN(), 0.5, []PitArea{{Name: "Pit", Geometry: sq}}); ok {
		t.Errorf("PitAt(NaN): got %q, want none", name)
	}
}

// Not a vector case: the old code took any geometry type (turf then saw no rings); the port
// rejects non-polygonal input at the boundary instead.
func TestParsePolygonalRejectsOtherTypes(t *testing.T) {
	for _, raw := range []string{`{"type":"Point","coordinates":[1,2]}`, `{"type":"LineString","coordinates":[[1,2],[3,4]]}`, `not json`} {
		if _, err := ParsePolygonal(json.RawMessage(raw)); err == nil {
			t.Errorf("ParsePolygonal(%s): want error", raw)
		}
	}
}
