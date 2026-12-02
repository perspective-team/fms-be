package geo

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Road graph of the old domain (packages/domain/src/graph.ts): Dijkstra over the road network,
// paths in metres and the turn-by-turn steps for the tablet. Simulator-only parts (route,
// edgeAt, nextCorner, corner limits, lane offset) are not ported.

const (
	// minCostSpeedKmh floors the speed in the Dijkstra cost lengthM / speed.
	minCostSpeedKmh = 5
	// probeM: the turn at a junction is read from points this far before and after it.
	probeM      = 25
	straightDeg = 25
	uturnDeg    = 150
	// forkDeg: an exit is "ahead" when it turns at most this much from the incoming heading.
	forkDeg = 60
	// minJunctionDegree: a node with fewer active edges is not a junction.
	minJunctionDegree = 3
	// turnShiftDeg normalises a heading difference to [-180, 180) with ((d + 540) % 360) - 180.
	turnShiftDeg    = 540
	atMScale        = 10
	lonLatScale     = 1e7
	minForkExits    = 2
	stepsPathID     = "steps"
	routeViaIDSplit = ">"
)

// EdgeInput is one road segment as stored (road-network.geojson / road_edge).
type EdgeInput struct {
	ID            string   `json:"id"`
	Road          string   `json:"road"`
	RoadName      string   `json:"road_name"`
	FromNode      string   `json:"from_node"`
	ToNode        string   `json:"to_node"`
	Kind          string   `json:"kind"`
	LengthM       float64  `json:"length_m"`
	SpeedLimitKmh float64  `json:"speed_limit_kmh"`
	GradePct      *float64 `json:"grade_pct"`
	// TwoWay nil means two-way.
	TwoWay *bool `json:"two_way,omitempty"`
	// Active false keeps the edge in the graph (old routes still build) but out of Dijkstra.
	Active      *bool    `json:"active,omitempty"`
	Coordinates []LonLat `json:"coordinates"`
}

func (e EdgeInput) inactive() bool { return e.Active != nil && !*e.Active }
func (e EdgeInput) oneWay() bool   { return e.TwoWay != nil && !*e.TwoWay }

// NodeInput is one road node (road-nodes.geojson / road_node).
type NodeInput struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Coordinates LonLat `json:"coordinates"`
}

// Dir is the travel direction over an edge.
type Dir string

// Directions of an EdgeRef.
const (
	DirForward Dir = "forward"
	DirReverse Dir = "reverse"
)

// EdgeRef is one edge of a route with its travel direction.
type EdgeRef struct {
	Edge string `json:"edge"`
	Dir  Dir    `json:"dir"`
}

// Edge is an EdgeInput with its projected points and geometric length (not the stored length_m).
type Edge struct {
	EdgeInput
	Pts         []XY
	GeomLengthM float64
}

// PathSeg describes the polyline segment between Pts[i] and Pts[i+1] of a Path.
type PathSeg struct {
	EdgeID, Road, Kind string
	SpeedLimitKmh      float64
	// GradePct is the grade in the travel direction (%), positive is uphill.
	GradePct float64
}

// Path is a polyline in metres built from directed edges.
type Path struct {
	ID   string
	Pts  []XY
	Cum  []float64 // cumulative distance of every point (m)
	Segs []PathSeg
	// LengthM is the last Cum value.
	LengthM          float64
	FromNode, ToNode string
	Edges            []EdgeRef
}

type graphNode struct {
	NodeInput
	pt XY
}

type link struct {
	to   string
	ref  EdgeRef
	cost float64
}

// RoadGraph is the road network. Edges and nodes keep input order; a repeated id replaces the
// value but keeps its first position, like JS Map.set.
type RoadGraph struct {
	Proj    Projection
	edges   []*Edge
	edgeIdx map[string]int
	nodes   []graphNode
	nodeIdx map[string]int
	adj     map[string][]link
}

// NewRoadGraph builds the graph; every input edge (also a repeated id) adds its links.
func NewRoadGraph(edges []EdgeInput, nodes []NodeInput, proj Projection) *RoadGraph {
	g := &RoadGraph{Proj: proj, edgeIdx: map[string]int{}, nodeIdx: map[string]int{}, adj: map[string][]link{}}
	for _, n := range nodes {
		gn := graphNode{NodeInput: n, pt: proj.ToXY(n.Coordinates[0], n.Coordinates[1])}
		if i, ok := g.nodeIdx[n.ID]; ok {
			g.nodes[i] = gn
		} else {
			g.nodeIdx[n.ID] = len(g.nodes)
			g.nodes = append(g.nodes, gn)
		}
	}
	for _, in := range edges {
		pts := make([]XY, len(in.Coordinates))
		for i, c := range in.Coordinates {
			pts[i] = proj.ToXY(c[0], c[1])
		}
		lengthM := 0.0
		for i := 1; i < len(pts); i++ {
			lengthM += Dist(pts[i-1], pts[i])
		}
		e := &Edge{EdgeInput: in, Pts: pts, GeomLengthM: lengthM}
		if i, ok := g.edgeIdx[in.ID]; ok {
			g.edges[i] = e
		} else {
			g.edgeIdx[in.ID] = len(g.edges)
			g.edges = append(g.edges, e)
		}
		if in.inactive() {
			continue
		}
		cost := lengthM / math.Max(minCostSpeedKmh, in.SpeedLimitKmh)
		g.adj[in.FromNode] = append(g.adj[in.FromNode], link{to: in.ToNode, ref: EdgeRef{in.ID, DirForward}, cost: cost})
		if !in.oneWay() {
			g.adj[in.ToNode] = append(g.adj[in.ToNode], link{to: in.FromNode, ref: EdgeRef{in.ID, DirReverse}, cost: cost})
		}
	}
	return g
}

// Edge returns the edge with id.
func (g *RoadGraph) Edge(id string) (*Edge, bool) {
	i, ok := g.edgeIdx[id]
	if !ok {
		return nil, false
	}
	return g.edges[i], true
}

// Node returns the node with id and its projected point.
func (g *RoadGraph) Node(id string) (NodeInput, XY, bool) {
	i, ok := g.nodeIdx[id]
	if !ok {
		return NodeInput{}, XY{}, false
	}
	return g.nodes[i].NodeInput, g.nodes[i].pt, true
}

// Edges returns all edges in graph order. The slice is the graph's own; do not modify it.
func (g *RoadGraph) Edges() []*Edge { return g.edges }

// ShortestEdges is Dijkstra (weight = rough travel time); false when to cannot be reached.
// Ties go exactly like the old code: the open set iterates in insertion order (a re-added node
// keeps its place, like JS Set) and only a strictly smaller cost replaces the current pick.
func (g *RoadGraph) ShortestEdges(from, to string) ([]EdgeRef, bool) {
	if from == to {
		return []EdgeRef{}, true
	}
	best := map[string]float64{from: 0}
	prev := map[string]dijkstraStep{}
	open := []string{from}
	inOpen := map[string]bool{from: true}
	for len(open) > 0 {
		cur, curCost, at := "", math.Inf(1), -1
		for i, n := range open {
			if c := costOf(best, n); c < curCost {
				cur, curCost, at = n, c, i
			}
		}
		if at < 0 {
			break
		}
		open = append(open[:at], open[at+1:]...)
		delete(inOpen, cur)
		if cur == to {
			break
		}
		for _, nb := range g.adj[cur] {
			if c := curCost + nb.cost; c < costOf(best, nb.to) {
				best[nb.to] = c
				prev[nb.to] = dijkstraStep{node: cur, ref: nb.ref}
				if !inOpen[nb.to] { // an open node keeps its place, like JS Set.add
					inOpen[nb.to] = true
					open = append(open, nb.to)
				}
			}
		}
	}
	if _, ok := prev[to]; !ok {
		return nil, false
	}
	var out []EdgeRef
	// costs are >= 0 and only strictly smaller costs replace prev, so the chain ends at from.
	for n := to; n != from; {
		p, ok := prev[n]
		if !ok {
			return nil, false
		}
		out = append(out, p.ref)
		n = p.node
	}
	slices.Reverse(out)
	return out, true
}

type dijkstraStep struct {
	node string
	ref  EdgeRef
}

// costOf is best.get(n) ?? Infinity.
func costOf(best map[string]float64, n string) float64 {
	if c, ok := best[n]; ok {
		return c
	}
	return math.Inf(1)
}

// BuildPath builds a path from directed edges; an unknown edge is an error (the old code threw).
func (g *RoadGraph) BuildPath(id string, refs []EdgeRef, fromNode, toNode string) (Path, error) {
	var pts []XY
	var segs []PathSeg
	for _, ref := range refs {
		e, ok := g.Edge(ref.Edge)
		if !ok {
			return Path{}, fmt.Errorf("Edge %s tidak ada di graf", ref.Edge)
		}
		ePts := e.Pts
		grade := 0.0
		if e.GradePct != nil {
			grade = *e.GradePct
		}
		if ref.Dir != DirForward {
			ePts = reversed(e.Pts)
			grade = -grade // JS grade * -1: a stored 0 becomes -0 too
		}
		seg := PathSeg{EdgeID: e.ID, Road: e.Road, Kind: e.Kind, SpeedLimitKmh: e.SpeedLimitKmh, GradePct: grade}
		start := 1
		if len(pts) == 0 {
			start = 0
		}
		for i := start; i < len(ePts); i++ {
			pts = append(pts, ePts[i])
			if len(pts) > 1 {
				segs = append(segs, seg)
			}
		}
	}
	if len(pts) == 0 {
		if _, pt, ok := g.Node(fromNode); ok {
			pts = append(pts, pt)
		}
	}
	cum := make([]float64, 1, max(1, len(pts)))
	for i := 1; i < len(pts); i++ {
		cum = append(cum, cum[i-1]+Dist(pts[i-1], pts[i]))
	}
	return Path{
		ID: id, Pts: pts, Cum: cum, Segs: segs, LengthM: cum[len(cum)-1],
		FromNode: fromNode, ToNode: toNode, Edges: refs,
	}, nil
}

func reversed(pts []XY) []XY {
	out := make([]XY, len(pts))
	for i, p := range pts {
		out[len(pts)-1-i] = p
	}
	return out
}

// RouteVia is the route through nodes in order (start, waypoints, end); false when fewer than
// two stops, an empty start or end, or a leg that is not connected.
func (g *RoadGraph) RouteVia(stops []string) (Path, bool) {
	if len(stops) < 2 || stops[0] == "" || stops[len(stops)-1] == "" {
		return Path{}, false
	}
	refs := []EdgeRef{}
	for i := 1; i < len(stops); i++ {
		leg, ok := g.ShortestEdges(stops[i-1], stops[i])
		if !ok {
			return Path{}, false
		}
		refs = append(refs, leg...)
	}
	p, err := g.BuildPath(strings.Join(stops, routeViaIDSplit), refs, stops[0], stops[len(stops)-1])
	return p, err == nil
}

// NodeSequence lists the nodes the directed edges pass, starting at from; unknown edges are skipped.
func (g *RoadGraph) NodeSequence(refs []EdgeRef, from string) []string {
	out := []string{from}
	for _, r := range refs {
		if e, ok := g.Edge(r.Edge); ok {
			out = append(out, e.endOf(r.Dir))
		}
	}
	return out
}

// endOf is the node a trip over e in direction d arrives at.
func (e *Edge) endOf(d Dir) string {
	if d == DirForward {
		return e.ToNode
	}
	return e.FromNode
}

// NearestNode is the node closest to p (first one on a tie); false when the graph has no nodes.
func (g *RoadGraph) NearestNode(p XY) (id string, distanceM float64, ok bool) {
	for _, n := range g.nodes {
		d := Dist(p, n.pt)
		if !ok || d < distanceM {
			id, distanceM, ok = n.ID, d, true
		}
	}
	return id, distanceM, ok
}

// pointAt is the point at distance d along the path (clamped to 0..length), without lane offset.
func pointAt(p Path, d float64) XY {
	if len(p.Pts) == 0 {
		// the old code threw here; only reachable with edges without coordinates
		return XY{math.NaN(), math.NaN()}
	}
	if len(p.Pts) == 1 || len(p.Segs) == 0 {
		return p.Pts[0]
	}
	dd := math.Max(0, math.Min(p.LengthM, d))
	lo, hi := 0, len(p.Segs)-1
	for lo < hi {
		mid := (lo + hi + 1) >> 1
		if p.Cum[mid] <= dd {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	a, b := p.Pts[lo], p.Pts[lo+1]
	segLen := p.Cum[lo+1] - p.Cum[lo]
	t := 0.0
	if segLen > 0 {
		t = (dd - p.Cum[lo]) / segLen
	}
	return XY{a.X + float64((b.X-a.X)*t), a.Y + float64((b.Y-a.Y)*t)}
}

// ManeuverKind is one tablet guidance step; keep_left/keep_right take the leftmost/rightmost
// branch of a Y fork.
type ManeuverKind string

// Maneuver kinds.
const (
	ManeuverLeft      ManeuverKind = "left"
	ManeuverRight     ManeuverKind = "right"
	ManeuverStraight  ManeuverKind = "straight"
	ManeuverKeepLeft  ManeuverKind = "keep_left"
	ManeuverKeepRight ManeuverKind = "keep_right"
	ManeuverUturn     ManeuverKind = "uturn"
	ManeuverArrive    ManeuverKind = "arrive"
)

// RouteStep is one tablet guidance step: AtM from the route start, Road after the junction,
// From the road before it.
type RouteStep struct {
	AtM  float64      `json:"atM"`
	Kind ManeuverKind `json:"kind"`
	Road string       `json:"road"`
	From string       `json:"from"`
	Lon  float64      `json:"lon"`
	Lat  float64      `json:"lat"`
}

// probeAlong is the point m metres along the polyline (its end when shorter).
func probeAlong(pts []XY, m float64) XY {
	if len(pts) == 0 {
		// the old code threw; NaN makes the caller drop this exit
		return XY{math.NaN(), math.NaN()}
	}
	left := m
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		d := Dist(a, b)
		if d >= left && d > 0 {
			return XY{a.X + float64((b.X-a.X)*left)/d, a.Y + float64((b.Y-a.Y)*left)/d}
		}
		left -= d
	}
	return pts[len(pts)-1]
}

// turnDeg is the signed turn from heading in to heading out, in [-180, 180).
func turnDeg(out, in float64) float64 {
	return math.Mod(out-in+turnShiftDeg, fullTurnDeg) - halfTurnDeg
}

// exitFrom is the edge's polyline leaving node, if a trip can leave node over it.
func (e *Edge) exitFrom(node string) ([]XY, bool) {
	switch {
	case e.FromNode == node:
		return e.Pts, true
	case e.ToNode == node && !e.oneWay():
		return reversed(e.Pts), true
	}
	return nil, false
}

// forkSide: at node there are >= 2 exits ahead (<= forkDeg from the incoming heading) and
// outEdge is the leftmost or rightmost of them. "" when not a fork or the middle branch.
func forkSide(g *RoadGraph, node string, at XY, inHeading float64, inEdge, outEdge string) ManeuverKind {
	type exit struct {
		id   string
		turn float64
	}
	var exits []exit
	hasOut := false
	for _, e := range g.edges {
		pts, ok := e.exitFrom(node)
		if !ok || e.inactive() || e.ID == inEdge {
			continue
		}
		turn := turnDeg(HeadingDeg(at, probeAlong(pts, probeM)), inHeading)
		if math.Abs(turn) <= forkDeg {
			exits = append(exits, exit{e.ID, turn})
			hasOut = hasOut || e.ID == outEdge
		}
	}
	if len(exits) < minForkExits || !hasOut {
		return ""
	}
	// only the first and last after a stable sort by turn matter: the first minimum and the
	// last maximum. Turns are finite here (NaN fails the <= forkDeg test above).
	minI, maxI := 0, 0
	for i, x := range exits {
		if x.turn < exits[minI].turn {
			minI = i
		}
		if x.turn >= exits[maxI].turn {
			maxI = i
		}
	}
	switch outEdge {
	case exits[minI].id:
		return ManeuverKeepLeft
	case exits[maxI].id:
		return ManeuverKeepRight
	}
	return ""
}

// RouteManeuvers lists the turns along a route for the tablet. A junction is a node with >= 3
// active edges; going straight on the same road is no step, except at a fork. Always ends with
// arrive. Unknown edges or an empty route give an empty list.
func RouteManeuvers(g *RoadGraph, edges []EdgeRef, fromNode string) []RouteStep {
	out := []RouteStep{}
	if len(edges) == 0 {
		return out
	}
	es := make([]*Edge, len(edges))
	for i, r := range edges {
		e, ok := g.Edge(r.Edge)
		if !ok {
			return out
		}
		es[i] = e
	}
	path, err := g.BuildPath(stepsPathID, edges, fromNode, fromNode)
	if err != nil {
		return out
	}
	degree := map[string]int{}
	for _, e := range g.edges {
		if !e.inactive() {
			degree[e.FromNode]++
			degree[e.ToNode]++
		}
	}
	push := func(atM float64, kind ManeuverKind, road, from string) {
		p := pointAt(path, atM)
		ll := g.Proj.ToLonLat(p.X, p.Y)
		a, lon, lat := float64(atM*atMScale), float64(ll[0]*lonLatScale), float64(ll[1]*lonLatScale)
		out = append(out, RouteStep{
			AtM: jsmath.Round(a) / atMScale, Kind: kind, Road: road, From: from,
			Lon: jsmath.Round(lon) / lonLatScale, Lat: jsmath.Round(lat) / lonLatScale,
		})
	}
	at := 0.0
	for i := 0; i < len(edges)-1; i++ {
		e, next := es[i], es[i+1]
		at += e.GeomLengthM
		node := e.endOf(edges[i].Dir)
		if degree[node] < minJunctionDegree {
			continue
		}
		here := pointAt(path, at)
		before := pointAt(path, at-probeM)
		after := pointAt(path, at+probeM)
		inHeading := HeadingDeg(before, here)
		turn := turnDeg(HeadingDeg(here, after), inHeading)
		abs := math.Abs(turn)
		switch fork := forkSide(g, node, here, inHeading, e.ID, next.ID); {
		case fork != "":
			push(at, fork, next.Road, e.Road)
		case abs < straightDeg:
			if next.Road != e.Road {
				push(at, ManeuverStraight, next.Road, e.Road)
			}
		case abs > uturnDeg:
			push(at, ManeuverUturn, next.Road, e.Road)
		case turn > 0:
			push(at, ManeuverRight, next.Road, e.Road)
		default:
			push(at, ManeuverLeft, next.Road, e.Road)
		}
	}
	last := es[len(es)-1].Road
	push(path.LengthM, ManeuverArrive, last, last)
	return out
}
