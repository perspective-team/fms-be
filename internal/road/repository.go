package road

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// Segment is SegmentGeoRow of A:modules/roads/roads.repository.ts plus HasSpeedSign, which the service fills.
type Segment struct {
	ID, RoadCode, RoadName, Kind, FromNode, ToNode string
	LengthM                                        float64
	SpeedLimitKmh                                  int16
	WidthM                                         *int16
	GradePct                                       *float64
	TwoWay                                         bool
	Source                                         string
	IsActive, Used, HasSpeedSign                   bool
	Coordinates                                    []geo.LonLat
}

// Sign is SignRow of A:modules/roads/roads.repository.ts. Bearing is nil for a two-way sign.
type Sign struct {
	ID, SignType               string
	SpeedLimitKmh              *int16
	Label                      *string
	Direction, SegmentID, Road string
	FromNode, ToNode, Source   string
	Lon, Lat                   float64
	Bearing                    *float64
}

// segments is segmentsGeo: every segment (active and not), ordered by road code and id.
func segments(ctx context.Context, db dbgen.DBTX) ([]Segment, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadSegmentsGeo(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: segments: %w", err)
	}
	out := make([]Segment, len(rows))
	for i, r := range rows {
		var line struct {
			Coordinates []geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(r.Geometry, &line); err != nil {
			return nil, fmt.Errorf("road: geometry of segment %s: %w", r.ID, err)
		}
		out[i] = Segment{
			ID: r.ID, RoadCode: r.RoadCode, RoadName: r.RoadName, Kind: r.Kind, FromNode: r.FromNode, ToNode: r.ToNode,
			LengthM: r.LengthM, SpeedLimitKmh: r.SpeedLimitKmh, WidthM: r.WidthM, GradePct: r.GradePct, TwoWay: r.TwoWay,
			Source: r.Source, IsActive: r.IsActive, Used: r.Used, Coordinates: line.Coordinates,
		}
	}
	return out, nil
}

// signs is listSigns: active signs on active segments, ordered by road code and id.
func signs(ctx context.Context, db dbgen.DBTX) ([]Sign, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadSigns(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: signs: %w", err)
	}
	out := make([]Sign, len(rows))
	for i, r := range rows {
		s := Sign{
			ID: r.ID, SpeedLimitKmh: r.SpeedLimitKmh, Label: r.Label, Direction: r.Direction, SegmentID: r.SegmentID,
			Road: r.Road, FromNode: r.FromNode, ToNode: r.ToNode, Source: r.Source, Lon: r.Lon, Lat: r.Lat,
		}
		if r.SignType != nil { // kind 'sign' always has one (table check)
			s.SignType = *r.SignType
		}
		if !r.NoBearing {
			b := r.Bearing
			s.Bearing = &b
		}
		out[i] = s
	}
	return out, nil
}
