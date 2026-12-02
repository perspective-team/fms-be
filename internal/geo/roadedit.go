package geo

import (
	"math"
	"slices"
)

// Site Editor road drawing helpers of the old domain (packages/domain/src/road-edit.ts):
// snap an end point, cut a line, rewrite a route's edge list, and find nodes an edge change cuts off.

// Snap kinds.
const (
	SnapNode    = "node"
	SnapSegment = "segment"
	SnapFree    = "free"
	// cutOffHub is the hub cutOffBy checks against when it is in the node list.
	cutOffHub = "ROM"
)

// Snap is where a drawn end point sticks: a node (NodeID), a point on an active edge (EdgeID,
// AtM from the edge start) or the free point itself. LonLat is the snapped position.
type Snap struct {
	Kind   string
	NodeID string
	EdgeID string
	AtM    float64
	LonLat LonLat
}

type projection struct {
	d, atM float64
	at     XY
}

// projectOnto projects p onto the polyline: perpendicular distance, distance along it, and the point.
func projectOnto(pts []XY, p XY) projection {
	best := projection{d: math.Inf(1)}
	if len(pts) > 0 {
		best.at = pts[0]
	}
	acc := 0.0
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		dx, dy := b.X-a.X, b.Y-a.Y
		// float64() on every product stops FMA fusion, which V8 does not do.
		len2 := float64(dx*dx) + float64(dy*dy)
		t := 0.0
		if len2 != 0 {
			t = math.Max(0, math.Min(segmentEndT, (float64((p.X-a.X)*dx)+float64((p.Y-a.Y)*dy))/len2))
		}
		at := XY{a.X + float64(t*dx), a.Y + float64(t*dy)}
		if d := Dist(p, at); d < best.d {
			best = projection{d: d, atM: acc + float64(t*math.Sqrt(len2)), at: at}
		}
		acc += math.Sqrt(len2)
	}
	return best
}

// SnapEndpoint snaps a drawn end point: a node within maxM wins, then the closest active edge
// within maxM, else the free point (call sites use maxM 25).
func SnapEndpoint(g *RoadGraph, ll LonLat, maxM float64) Snap {
	p := g.Proj.ToXY(ll[0], ll[1])
	if id, d, ok := g.NearestNode(p); ok && d <= maxM {
		n, _, _ := g.Node(id)
		return Snap{Kind: SnapNode, NodeID: id, LonLat: n.Coordinates}
	}
	var best *projection
	bestID := ""
	for _, e := range g.edges {
		if e.inactive() {
			continue
		}
		r := projectOnto(e.Pts, p)
		if r.d <= maxM && (best == nil || r.d < best.d) {
			best, bestID = &r, e.ID
		}
	}
	if best != nil {
		return Snap{Kind: SnapSegment, EdgeID: bestID, AtM: best.atM, LonLat: g.Proj.ToLonLat(best.at.X, best.at.Y)}
	}
	return Snap{Kind: SnapFree, LonLat: ll}
}

// SplitLineAt cuts the line atM metres from its start. The cut point is the last point of a and
// the first of b. Past the end, b is the last point twice; no coordinates give a = [[0, 0]].
func SplitLineAt(coords []LonLat, atM float64, proj Projection) (a, b []LonLat) {
	pts := make([]XY, len(coords))
	for i, c := range coords {
		pts[i] = proj.ToXY(c[0], c[1])
	}
	first := LonLat{}
	if len(coords) > 0 {
		first = coords[0]
	}
	a = []LonLat{first}
	acc := 0.0
	for i := 1; i < len(pts); i++ {
		p, q := pts[i-1], pts[i]
		l := Dist(p, q)
		if acc+l >= atM && l > 0 {
			t := math.Max(0, math.Min(segmentEndT, (atM-acc)/l))
			cut := proj.ToLonLat(p.X+float64((q.X-p.X)*t), p.Y+float64((q.Y-p.Y)*t))
			a = append(a, cut)
			b = append([]LonLat{cut}, coords[i:]...)
			return a, b
		}
		acc += l
		a = append(a, coords[i])
	}
	last := a[len(a)-1]
	return a, []LonLat{last, last}
}

// SplitEdgeRefs inserts newID after oldID (forward) or before it (reverse): edge oldID was split
// into oldID (start) and newID (end).
func SplitEdgeRefs(refs []EdgeRef, oldID, newID string) []EdgeRef {
	out := make([]EdgeRef, 0, len(refs))
	for _, r := range refs {
		switch {
		case r.Edge != oldID:
			out = append(out, r)
		case r.Dir == DirForward:
			out = append(out, r, EdgeRef{newID, DirForward})
		default:
			out = append(out, EdgeRef{newID, DirReverse}, r)
		}
	}
	return out
}

// RepairEdgeRefs reconnects a broken edge list (for example a stored route after an edge was
// split) with shortest bridges; false when an edge is unknown or a gap cannot be bridged.
func RepairEdgeRefs(g *RoadGraph, refs []EdgeRef, fromNode, toNode string) ([]EdgeRef, bool) {
	out := []EdgeRef{}
	cur := fromNode
	for _, r := range refs {
		e, ok := g.Edge(r.Edge)
		if !ok {
			return nil, false
		}
		start := e.FromNode
		if r.Dir != DirForward {
			start = e.ToNode
		}
		if start != cur {
			bridge, ok := g.ShortestEdges(cur, start)
			if !ok {
				return nil, false
			}
			out = append(out, bridge...)
		}
		out = append(out, r)
		cur = e.endOf(r.Dir)
	}
	if cur != toNode {
		bridge, ok := g.ShortestEdges(cur, toNode)
		if !ok {
			return nil, false
		}
		out = append(out, bridge...)
	}
	return out, true
}

// EdgePatch is the change cutOffBy tries on one edge; nil fields stay as they are.
type EdgePatch struct {
	Active, TwoWay *bool
}

// CutOffBy lists the nodes of nodeIDs that are now linked both ways to the hub (ROM when listed,
// else the first id) but would not be after patching edge edgeID. The site network is a tree,
// so many edges are the only way somewhere.
func CutOffBy(g *RoadGraph, edgeID string, patch EdgePatch, nodeIDs []string) []string {
	hub := ""
	switch {
	case slices.Contains(nodeIDs, cutOffHub):
		hub = cutOffHub
	case len(nodeIDs) > 0:
		hub = nodeIDs[0]
	}
	inputs := make([]EdgeInput, len(g.edges))
	for i, e := range g.edges {
		inputs[i] = e.EdgeInput
		if e.ID == edgeID {
			if patch.Active != nil {
				inputs[i].Active = patch.Active
			}
			if patch.TwoWay != nil {
				inputs[i].TwoWay = patch.TwoWay
			}
		}
	}
	nodes := make([]NodeInput, len(g.nodes))
	for i, n := range g.nodes {
		nodes[i] = n.NodeInput
	}
	g2 := NewRoadGraph(inputs, nodes, g.Proj)
	linked := func(gr *RoadGraph, n string) bool {
		if n == hub {
			return true
		}
		_, there := gr.ShortestEdges(hub, n)
		_, back := gr.ShortestEdges(n, hub)
		return there && back
	}
	out := []string{}
	for _, n := range nodeIDs {
		if _, ok := g.nodeIdx[n]; ok && linked(g, n) && !linked(g2, n) {
			out = append(out, n)
		}
	}
	return out
}
