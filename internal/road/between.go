package road

import (
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Scales of the roundings of routeBetween: lengthM to 0.1 m, coordinates to 7 decimals.
const (
	lengthScale = 10
	lonLatScale = 1e7
	idJoin      = ">"
)

// Between is the type RouteBetween of M:routes/road-graph.ts:55 (the Go function took that name).
type Between struct {
	Edges   []geo.EdgeRef
	NodeIDs []string
	// LengthM is the sum of the stored length_m of the edges (not the geometry), rounded to 0.1 m.
	LengthM float64
	// Coordinates are the path points as [lon, lat] rounded to 7 decimals.
	Coordinates [][2]float64
}

// RouteBetween is routeBetween of M:routes/road-graph.ts:63: the shortest route between two nodes. false (the old
// null) when the nodes are the same, one is not in the graph, or they are not connected.
func RouteBetween(g *geo.RoadGraph, from, to string) (Between, bool) {
	if from == to {
		return Between{}, false
	}
	for _, id := range [...]string{from, to} {
		if _, _, ok := g.Node(id); !ok {
			return Between{}, false
		}
	}
	edges, ok := g.ShortestEdges(from, to)
	if !ok || len(edges) == 0 {
		return Between{}, false
	}
	// the edges come from the graph itself, so BuildPath cannot fail (the old code would have thrown)
	p, err := g.BuildPath(from+idJoin+to, edges, from, to)
	if err != nil {
		return Between{}, false
	}
	sum := 0.0
	for _, e := range edges {
		if edge, ok := g.Edge(e.Edge); ok { // a missing edge counts 0 like `?.length_m ?? 0`
			sum += edge.LengthM
		}
	}
	coords := make([][2]float64, len(p.Pts))
	for i, xy := range p.Pts {
		ll := g.Proj.ToLonLat(xy.X, xy.Y)
		coords[i] = [2]float64{
			jsmath.Round(float64(ll[0]*lonLatScale)) / lonLatScale,
			jsmath.Round(float64(ll[1]*lonLatScale)) / lonLatScale,
		}
	}
	return Between{
		Edges:       edges,
		NodeIDs:     g.NodeSequence(edges, from),
		LengthM:     jsmath.Round(float64(sum*lengthScale)) / lengthScale,
		Coordinates: coords,
	}, true
}
