package road

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// buildGraph is buildRoadGraph of M:routes/road-graph.ts: every segment (an inactive one stays in the graph but out of
// Dijkstra) and every node, on the site projection the old `new RoadGraph(edges, nodes)` defaulted to.
func buildGraph(ctx context.Context, db dbgen.DBTX) (*geo.RoadGraph, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	segs, err := q.RoadGraphSegments(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: graph segments: %w", err)
	}
	nodes, err := q.RoadGraphNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: graph nodes: %w", err)
	}
	edges := make([]geo.EdgeInput, len(segs))
	for i, s := range segs {
		var line struct {
			Coordinates []geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(s.Geometry, &line); err != nil {
			return nil, fmt.Errorf("road: geometry of segment %s: %w", s.ID, err)
		}
		twoWay, active := s.TwoWay, s.IsActive
		edges[i] = geo.EdgeInput{
			ID: s.ID, Road: s.RoadCode, RoadName: s.RoadName, FromNode: s.FromNode, ToNode: s.ToNode, Kind: s.Kind,
			LengthM: s.LengthM, SpeedLimitKmh: float64(s.SpeedLimitKmh), GradePct: s.GradePct, TwoWay: &twoWay,
			Active: &active, Coordinates: line.Coordinates,
		}
	}
	ns := make([]geo.NodeInput, len(nodes))
	for i, n := range nodes {
		var pt struct {
			Coordinates geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(n.Geometry, &pt); err != nil {
			return nil, fmt.Errorf("road: geometry of node %s: %w", n.ID, err)
		}
		ns[i] = geo.NodeInput{ID: n.ID, Kind: n.Kind, Name: n.Name, Coordinates: pt.Coordinates}
	}
	return geo.NewRoadGraph(edges, ns, geo.NewProjection(geo.SiteOrigin)), nil
}

// networkKey is roadNetworkKey: row count and latest updated_at of segments and nodes, changes on every road edit.
func networkKey(ctx context.Context, db dbgen.DBTX) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	k, err := dbgen.New(db).RoadNetworkKey(ctx)
	if err != nil {
		return "", fmt.Errorf("road: network key: %w", err)
	}
	return k, nil
}
