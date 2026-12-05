// Package road serves the road map of the tablet: segments and signs as GeoJSON (port of roadsGeo of
// A:modules/roads/roads.service.ts:303). Road editing, STA points and the DXF import are a later phase.
package road

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/geo"
)

// staStepM is the default `step` of the old staPoints.
const staStepM = 50

// Service reads the road map.
type Service struct {
	pool *pgxpool.Pool
	proj geo.Projection
}

// NewService returns a Service on the pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool, proj: geo.NewProjection(geo.SiteOrigin)}
}

// Geo is what the tablet map needs of roadsGeo: the segments and the active signs.
type Geo struct {
	Segments []Segment
	Signs    []Sign
}

// Tablet is roadsGeo as the tablet reads it. The old function also loaded the nodes and the manual STA and built the
// automatic STA points, then the tablet controller dropped all three. The STA chain is still built here (it does not
// change the answer, it keeps the old work and the old failure mode); the two extra reads are not repeated.
func (s *Service) Tablet(ctx context.Context) (*Geo, error) {
	segs, err := segments(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	signRows, err := signs(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	speedSigned := map[string]bool{}
	for _, sg := range signRows {
		if sg.SignType == "speed_limit" {
			speedSigned[sg.SegmentID] = true
		}
	}
	chain := make([]geo.StaSegment, len(segs))
	for i := range segs {
		segs[i].HasSpeedSign = speedSigned[segs[i].ID]
		active := segs[i].IsActive
		chain[i] = geo.StaSegment{
			ID: segs[i].ID, Road: segs[i].RoadCode, FromNode: segs[i].FromNode, ToNode: segs[i].ToNode,
			Coordinates: segs[i].Coordinates, Active: &active,
		}
	}
	_ = geo.StaPoints(chain, staStepM, s.proj) // result dropped by the tablet, like the old controller
	return &Geo{Segments: segs, Signs: signRows}, nil
}
