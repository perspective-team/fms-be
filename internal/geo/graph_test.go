package geo

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

// Tolerances: edge lists, node ids, kinds and roads exact; lengths, cum, atM and lon/lat Rel 1e-12
// (relProj: everything is derived from the projection's cos, which may differ in the last bit).

// graphSpec mirrors Spec in tools/vectors/cases/graph.ts: a real network, one edge patched,
// one edge split at half its length, edges dropped, extra edges and nodes appended.
type graphSpec struct {
	Base  string
	Patch *struct {
		ID     string
		Active *bool
		TwoWay *bool `json:"two_way"`
	}
	Split string
	Drop  []string
	Edges []EdgeInput
	Nodes []NodeInput
}

type graphEnv struct {
	proj   Projection
	nets   map[string][2]any // base -> {[]EdgeInput, []NodeInput}
	graphs map[string]*RoadGraph
}

func (v *graphEnv) graph(t *testing.T, raw json.RawMessage) *RoadGraph {
	t.Helper()
	if g, ok := v.graphs[string(raw)]; ok {
		return g
	}
	var s graphSpec
	testvec.Decode(t, raw, &s)
	var es []EdgeInput
	var ns []NodeInput
	if s.Base != "" {
		es = slices.Clone(v.nets[s.Base][0].([]EdgeInput))
		ns = slices.Clone(v.nets[s.Base][1].([]NodeInput))
	}
	if p := s.Patch; p != nil {
		for i := range es {
			if es[i].ID == p.ID {
				if p.Active != nil {
					es[i].Active = p.Active
				}
				if p.TwoWay != nil {
					es[i].TwoWay = p.TwoWay
				}
			}
		}
	}
	if s.Split != "" {
		es, ns = v.split(es, ns, s.Split)
	}
	es = slices.DeleteFunc(es, func(e EdgeInput) bool { return slices.Contains(s.Drop, e.ID) })
	g := NewRoadGraph(append(es, s.Edges...), append(ns, s.Nodes...), v.proj)
	v.graphs[string(raw)] = g
	return g
}

// split is splitGraph of road-edit.test.ts for any edge.
func (v *graphEnv) split(es []EdgeInput, ns []NodeInput, id string) ([]EdgeInput, []NodeInput) {
	i := slices.IndexFunc(es, func(e EdgeInput) bool { return e.ID == id })
	e := es[i]
	a, b := SplitLineAt(e.Coordinates, NewRoadGraph([]EdgeInput{e}, nil, v.proj).edges[0].GeomLengthM/2, v.proj)
	ea, eb := e, e
	ea.ToNode, ea.Coordinates = "N-001", a
	eb.ID, eb.FromNode, eb.Coordinates = "E-001", "N-001", b
	es = append(slices.Delete(es, i, i+1), ea, eb)
	return es, append(ns, NodeInput{ID: "N-001", Kind: "junction", Name: "Simpang", Coordinates: a[len(a)-1]})
}

func TestGraphVectors(t *testing.T) {
	v := &graphEnv{proj: NewProjection(SiteOrigin), nets: map[string][2]any{}, graphs: map[string]*RoadGraph{}}
	for base, names := range map[string][2]string{"site": {"edges", "nodes"}, "wbn": {"wbnEdges", "wbnNodes"}} {
		var es []EdgeInput
		var ns []NodeInput
		testvec.Fixture(t, "graph", names[0], &es)
		testvec.Fixture(t, "graph", names[1], &ns)
		v.nets[base] = [2]any{es, ns}
	}
	testvec.Run(t, "graph", map[string]testvec.Handler{
		"shortestEdges":  v.shortestEdges,
		"buildPath":      v.buildPath,
		"routeVia":       v.routeVia,
		"nodeSequence":   v.nodeSequence,
		"routeManeuvers": v.routeManeuvers,
		"nearestNode":    v.nearestNode,
		"snapEndpoint":   v.snapEndpoint,
		"splitLineAt":    v.splitLineAt,
		"warpLineEnd":    v.warpLineEnd,
		"splitEdgeRefs":  vecSplitEdgeRefs,
		"repairEdgeRefs": v.repairEdgeRefs,
		"cutOffBy":       v.cutOffBy,
	})
}

func refsString(refs []EdgeRef) string {
	parts := make([]string, len(refs))
	for i, r := range refs {
		parts[i] = r.Edge + ":" + string(r.Dir)
	}
	return strings.Join(parts, " ")
}

func checkRefs(t *testing.T, want, got []EdgeRef) {
	t.Helper()
	if !slices.Equal(want, got) {
		t.Errorf("refs: got %v, want %v", got, want)
	}
}

func (v *graphEnv) shortestEdges(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph json.RawMessage
		From  string
		Tos   []string
	}
	var want []*string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	g := v.graph(t, i.Graph)
	for k, to := range i.Tos {
		refs, ok := g.ShortestEdges(i.From, to)
		if ok != (want[k] != nil) || (ok && refsString(refs) != *want[k]) {
			w := "null"
			if want[k] != nil {
				w = *want[k]
			}
			t.Errorf("%s > %s: got %q %v, want %q", i.From, to, refsString(refs), ok, w)
		}
	}
}

type xyJSON struct{ X, Y testvec.Num }

type pathJSON struct {
	ID       string
	LengthM  testvec.Num
	Cum      []testvec.Num
	NPts     int
	First    *xyJSON
	Last     *xyJSON
	Segs     []segJSON
	FromNode string
	ToNode   string
	Edges    []EdgeRef
}

type segJSON struct {
	EdgeID, Road, Kind      string
	SpeedLimitKmh, GradePct testvec.Num
	N                       int
}

// segRuns is the run-length form of the exporter: one entry per run of equal edge and grade.
func segRuns(segs []PathSeg) []segJSON {
	var out []segJSON
	for _, s := range segs {
		if n := len(out); n > 0 && out[n-1].EdgeID == s.EdgeID && float64(out[n-1].GradePct) == s.GradePct {
			out[n-1].N++
			continue
		}
		out = append(out, segJSON{s.EdgeID, s.Road, s.Kind, testvec.Num(s.SpeedLimitKmh), testvec.Num(s.GradePct), 1})
	}
	return out
}

func checkEnd(t *testing.T, field string, want *xyJSON, pts []XY, i int) {
	t.Helper()
	if want == nil || len(pts) == 0 {
		if (want == nil) != (len(pts) == 0) {
			t.Errorf("%s: got %d points, want %v", field, len(pts), want)
		}
		return
	}
	checkXY(t, field, xyOut(*want), pts[i])
}

func checkPath(t *testing.T, want *pathJSON, got Path, ok bool) {
	t.Helper()
	if (want != nil) != ok {
		t.Fatalf("path: got ok %v, want %v", ok, want != nil)
	}
	if want == nil {
		return
	}
	if got.ID != want.ID || got.FromNode != want.FromNode || got.ToNode != want.ToNode || len(got.Pts) != want.NPts {
		t.Errorf("path: got %q %s>%s %d pts, want %q %s>%s %d", got.ID, got.FromNode, got.ToNode, len(got.Pts),
			want.ID, want.FromNode, want.ToNode, want.NPts)
	}
	testvec.Rel(t, "lengthM", float64(want.LengthM), got.LengthM, relProj)
	if want.Cum != nil {
		if len(want.Cum) != len(got.Cum) {
			t.Fatalf("cum: got %d values, want %d", len(got.Cum), len(want.Cum))
		}
		for k, c := range want.Cum {
			testvec.Rel(t, "cum", float64(c), got.Cum[k], relProj)
		}
	}
	checkEnd(t, "first", want.First, got.Pts, 0)
	checkEnd(t, "last", want.Last, got.Pts, len(got.Pts)-1)
	checkSegs(t, want.Segs, segRuns(got.Segs))
	checkRefs(t, want.Edges, got.Edges)
}

func checkSegs(t *testing.T, want, gotSegs []segJSON) {
	t.Helper()
	if len(gotSegs) != len(want) {
		t.Fatalf("segs: got %+v, want %+v", gotSegs, want)
	}
	for k, w := range want {
		g := gotSegs[k]
		if g.EdgeID != w.EdgeID || g.Road != w.Road || g.Kind != w.Kind || g.N != w.N {
			t.Errorf("seg %d: got %+v, want %+v", k, g, w)
		}
		testvec.Exact(t, "speedLimitKmh", float64(w.SpeedLimitKmh), float64(g.SpeedLimitKmh))
		testvec.Exact(t, "gradePct", float64(w.GradePct), float64(g.GradePct))
	}
}

func (v *graphEnv) buildPath(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph            json.RawMessage
		ID               string
		Refs             []EdgeRef
		FromNode, ToNode string
	}
	testvec.Decode(t, in, &i)
	p, err := v.graph(t, i.Graph).BuildPath(i.ID, i.Refs, i.FromNode, i.ToNode)
	if msg, throws := testvec.Throws(out); throws {
		if err == nil || err.Error() != msg {
			t.Errorf("err: got %v, want %q", err, msg)
		}
		return
	}
	var want *pathJSON
	testvec.Decode(t, out, &want)
	checkPath(t, want, p, err == nil)
}

func (v *graphEnv) routeVia(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph json.RawMessage
		Stops []string
	}
	var want *pathJSON
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	p, ok := v.graph(t, i.Graph).RouteVia(i.Stops)
	checkPath(t, want, p, ok)
}

func (v *graphEnv) nodeSequence(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph json.RawMessage
		Refs  []EdgeRef
		From  string
	}
	var want []string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	if got := v.graph(t, i.Graph).NodeSequence(i.Refs, i.From); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func (v *graphEnv) routeManeuvers(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph    json.RawMessage
		Refs     []EdgeRef
		FromNode string
	}
	var want []RouteStep
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := RouteManeuvers(v.graph(t, i.Graph), i.Refs, i.FromNode)
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for k, w := range want {
		g := got[k]
		if g.Kind != w.Kind || g.Road != w.Road || g.From != w.From {
			t.Errorf("step %d: got %+v, want %+v", k, g, w)
		}
		testvec.Rel(t, "atM", w.AtM, g.AtM, relProj)
		testvec.Rel(t, "lon", w.Lon, g.Lon, relProj)
		testvec.Rel(t, "lat", w.Lat, g.Lat, relProj)
	}
}

func (v *graphEnv) nearestNode(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph json.RawMessage
		P     XY
	}
	var want *struct {
		ID        string
		DistanceM testvec.Num
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	id, d, ok := v.graph(t, i.Graph).NearestNode(i.P)
	if ok != (want != nil) || (ok && id != want.ID) {
		t.Fatalf("got %q %v, want %+v", id, ok, want)
	}
	if ok {
		testvec.Rel(t, "distanceM", float64(want.DistanceM), d, relProj)
	}
}

func (v *graphEnv) snapEndpoint(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph  json.RawMessage
		LonLat LonLat
		MaxM   float64
	}
	var want struct {
		Kind   string
		NodeID string
		EdgeID string
		AtM    testvec.Num
		LonLat [2]testvec.Num
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := SnapEndpoint(v.graph(t, i.Graph), i.LonLat, i.MaxM)
	if got.Kind != want.Kind || got.NodeID != want.NodeID || got.EdgeID != want.EdgeID {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	testvec.Rel(t, "atM", float64(want.AtM), got.AtM, relProj)
	testvec.Rel(t, "lon", float64(want.LonLat[0]), got.LonLat[0], relProj)
	testvec.Rel(t, "lat", float64(want.LonLat[1]), got.LonLat[1], relProj)
}

// warpLineEnd: every point within relProj (projection, cos).
func (v *graphEnv) warpLineEnd(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Coords  []LonLat
		To      LonLat
		End     string
		Falloff *float64
	}
	var want [][2]testvec.Num
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	falloff := 0.0
	if i.Falloff != nil {
		falloff = *i.Falloff
	}
	got := WarpLineEnd(i.Coords, i.To, i.End, v.proj, falloff)
	if len(got) != len(want) {
		t.Fatalf("length: got %d, want %d", len(got), len(want))
	}
	for k := range want {
		checkLonLat(t, "p"+strconv.Itoa(k), want[k], got[k])
	}
}

func checkLonLat(t *testing.T, field string, want [2]testvec.Num, got LonLat) {
	t.Helper()
	testvec.Rel(t, field+".lon", float64(want[0]), got[0], relProj)
	testvec.Rel(t, field+".lat", float64(want[1]), got[1], relProj)
}

func (v *graphEnv) splitLineAt(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Coords []LonLat
		Edge   string
		AtM    float64
	}
	var want struct {
		ALen, BLen           int
		ALast, BFirst, BLast [2]testvec.Num
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	coords := i.Coords
	if i.Edge != "" {
		e, _ := v.graph(t, json.RawMessage(`{"base":"site"}`)).Edge(i.Edge)
		coords = e.Coordinates
	}
	a, b := SplitLineAt(coords, i.AtM, v.proj)
	if len(a) != want.ALen || len(b) != want.BLen {
		t.Fatalf("lengths: got %d %d, want %d %d", len(a), len(b), want.ALen, want.BLen)
	}
	checkLonLat(t, "aLast", want.ALast, a[len(a)-1])
	checkLonLat(t, "bFirst", want.BFirst, b[0])
	checkLonLat(t, "bLast", want.BLast, b[len(b)-1])
	if len(coords) == 0 {
		return
	}
	// every other point is copied from the input: a from the start, b up to the end
	for k := range len(a) - 1 {
		if a[k] != coords[k] {
			t.Errorf("a[%d]: got %v, want %v", k, a[k], coords[k])
		}
	}
	for k := 1; k < len(b); k++ {
		if w := coords[len(coords)-len(b)+k]; b[k] != w {
			t.Errorf("b[%d]: got %v, want %v", k, b[k], w)
		}
	}
}

func vecSplitEdgeRefs(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Refs         []EdgeRef
		OldID, NewID string
	}
	var want []EdgeRef
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	checkRefs(t, want, SplitEdgeRefs(i.Refs, i.OldID, i.NewID))
}

func (v *graphEnv) repairEdgeRefs(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph            json.RawMessage
		Refs             []EdgeRef
		FromNode, ToNode string
	}
	var want []EdgeRef
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got, ok := RepairEdgeRefs(v.graph(t, i.Graph), i.Refs, i.FromNode, i.ToNode)
	if ok != (string(out) != "null") {
		t.Fatalf("ok: got %v, want %s", ok, out)
	}
	checkRefs(t, want, got)
}

func (v *graphEnv) cutOffBy(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Graph  json.RawMessage
		EdgeID string
		Patch  struct {
			Active *bool
			TwoWay *bool `json:"two_way"`
		}
		NodeIDs []string
	}
	var want []string
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	got := CutOffBy(v.graph(t, i.Graph), i.EdgeID, EdgePatch{Active: i.Patch.Active, TwoWay: i.Patch.TwoWay}, i.NodeIDs)
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestGraphNonFinite: NaN or infinite input and edges without coordinates must not panic (worker
// safety). The old code threw on a path without points; Go returns NaN positions instead.
func TestGraphNonFinite(t *testing.T) {
	nan := math.NaN()
	proj := NewProjection(SiteOrigin)
	g := NewRoadGraph([]EdgeInput{
		{ID: "N", FromNode: "A", ToNode: "B", SpeedLimitKmh: nan, Coordinates: []LonLat{{nan, 0}, {116.85, -0.62}}},
		{ID: "E", FromNode: "B", ToNode: "C", SpeedLimitKmh: 30},
		{ID: "I", FromNode: "C", ToNode: "D", SpeedLimitKmh: 30, Coordinates: []LonLat{{116.85, -0.62}, {math.Inf(1), -0.62}}},
		{ID: "X", FromNode: "B", ToNode: "D", SpeedLimitKmh: 30, Coordinates: []LonLat{{116.85, -0.62}, {116.851, -0.62}}},
	}, []NodeInput{{ID: "A", Coordinates: LonLat{nan, nan}}, {ID: "B", Coordinates: LonLat{116.85, -0.62}}}, proj)

	if refs, ok := g.ShortestEdges("A", "B"); ok {
		t.Errorf("NaN cost edge used: %v", refs)
	}
	if refs, ok := g.ShortestEdges("B", "D"); !ok || refsString(refs) != "X:forward" {
		t.Errorf("B > D: got %v %v", refs, ok)
	}
	for _, refs := range [][]EdgeRef{
		{{"E", DirForward}},
		{{"N", DirForward}, {"E", DirForward}, {"I", DirForward}},
		{{"X", DirForward}, {"I", DirReverse}, {"E", DirReverse}},
	} {
		for _, from := range []string{"A", "nowhere"} {
			steps := RouteManeuvers(g, refs, from)
			if len(steps) == 0 || steps[len(steps)-1].Kind != ManeuverArrive {
				t.Errorf("%v from %s: got %+v", refs, from, steps)
			}
		}
	}
	if id, _, ok := g.NearestNode(XY{nan, nan}); !ok || id != "A" {
		t.Errorf("NearestNode NaN: got %q %v", id, ok)
	}
	if s := SnapEndpoint(g, LonLat{nan, math.Inf(-1)}, 25); s.Kind != SnapFree {
		t.Errorf("SnapEndpoint NaN: got %+v", s)
	}
	if s := SnapEndpoint(g, LonLat{116.85, -0.62}, nan); s.Kind != SnapFree {
		t.Errorf("SnapEndpoint NaN max: got %+v", s)
	}
	if a, b := SplitLineAt([]LonLat{{116.85, -0.62}, {116.851, -0.62}}, nan, proj); len(a) != 2 || len(b) != 2 {
		t.Errorf("SplitLineAt NaN: got %v %v", a, b)
	}
	_ = CutOffBy(g, "X", EdgePatch{}, []string{"A", "B", "C", "D"})
	_, _ = RepairEdgeRefs(g, []EdgeRef{{"E", DirForward}}, "A", "D")
}
