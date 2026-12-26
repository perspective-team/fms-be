package road

// roadsGeo of M:roads/roads.service.ts: the whole network as the map and the editor read it (segments, nodes, STA,
// signs). The tablet reads the same function and keeps segments and signs (Service.Tablet).

import (
	"context"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Sources of an STA feature.
const (
	staSourceAuto   = "auto"
	staSourceManual = "manual"
)

// StaItem is one STA feature: an automatic one (every 50 m, no ID, with a label angle Rot) or a manual one (ID, no Rot).
// Lon and Lat are not rounded yet. Label is nil only for a manual STA whose label is null in the table.
type StaItem struct {
	ID, Road, SegmentID, Source string
	Label                       *string
	M                           float64
	M100                        bool
	Rot                         *float64
	Lon, Lat                    float64
}

// EditorGeo is what roadsGeo returns.
type EditorGeo struct {
	Segments []Segment
	Nodes    []Node    // Lon and Lat as stored, not rounded
	Sta      []StaItem // automatic first, then manual
	Signs    []Sign
}

// Geo is roadsGeo: segments, nodes, STA (automatic every 50 m per road code, plus the active manual ones) and signs.
func (s *EditorService) Geo(ctx context.Context) (*EditorGeo, error) {
	segs, err := segments(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	nodeRows, err := nodes(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	manual, err := listSta(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	signRows, err := signs(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	speedSigned := map[string]bool{}
	for _, sg := range signRows {
		if sg.SignType == signSpeedLimit {
			speedSigned[sg.SegmentID] = true
		}
	}
	setDegree(nodeRows, segs)
	chain := make([]geo.StaSegment, len(segs))
	segActive := make(map[string]bool, len(segs))
	for i := range segs {
		segs[i].HasSpeedSign = speedSigned[segs[i].ID]
		active := segs[i].IsActive
		segActive[segs[i].ID] = active
		chain[i] = geo.StaSegment{
			ID: segs[i].ID, Road: segs[i].RoadCode, FromNode: segs[i].FromNode, ToNode: segs[i].ToNode,
			Coordinates: segs[i].Coordinates, Active: &active,
		}
	}
	var sta []StaItem
	for _, p := range geo.StaPoints(chain, staStepM, s.proj) {
		rot, label := p.Rot, p.Label
		sta = append(sta, StaItem{
			Label: &label, M: p.M, M100: p.M100, Road: p.Road, SegmentID: p.SegmentID, Rot: &rot, Source: staSourceAuto,
			Lon: p.Lon, Lat: p.Lat,
		})
	}
	for _, p := range manual {
		if active, known := segActive[p.SegmentID]; !p.IsActive || (known && !active) {
			continue
		}
		m, ok := geo.ChainOffsetAt(chain, p.SegmentID, p.OffsetM, s.proj)
		if !ok {
			m = p.OffsetM
		}
		sta = append(sta, StaItem{
			ID: p.ID, Label: p.Label, M: jsmath.Round(m), Road: p.Road, SegmentID: p.SegmentID, Source: staSourceManual,
			Lon: p.Lon, Lat: p.Lat,
		})
	}
	return &EditorGeo{Segments: segs, Nodes: nodeRows, Sta: sta, Signs: signRows}, nil
}

// setDegree is the number of segments at each node (a loop counts once).
func setDegree(nodeRows []Node, segs []Segment) {
	degree := map[string]int{}
	for _, sg := range segs {
		degree[sg.FromNode]++
		if sg.ToNode != sg.FromNode {
			degree[sg.ToNode]++
		}
	}
	for i := range nodeRows {
		nodeRows[i].Degree = degree[nodeRows[i].ID]
	}
}
