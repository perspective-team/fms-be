package trail

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

const (
	msPerHour = int64(time.Hour / time.Millisecond)
	// days3 and days7 are the long windows in hours, which read merged cells.
	days3, days7 = 72, 168
	// cell3d and cell7d are the merged cells of the long windows: 2x2 (about 22 m) and 3x3 (about 33 m).
	cell3d, cell7d = 2, 3
)

// Service is M:site/trail.service.ts.
type Service struct{ repo *Repository }

// NewService returns a Service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{repo: NewRepository(pool)} }

// FeatureDTO is one segment: a GeoJSON line of two points with the passes and the units.
type FeatureDTO struct {
	Type       string          `json:"type"`
	Geometry   GeometryDTO     `json:"geometry"`
	Properties FeaturePropsDTO `json:"properties"`
}

// GeometryDTO is the LineString of a segment: [[lon, lat], [lon, lat]] in degrees.
type GeometryDTO struct {
	Type        string           `json:"type"`
	Coordinates [2][2]jsjson.Num `json:"coordinates"`
}

// FeaturePropsDTO is `properties` of a segment (TrailProps): flat, because MapLibre keeps no arrays in a feature, so
// units (at most 6, most passes first), unitN (passes of each, same order) and fleets are joined with commas.
type FeaturePropsDTO struct {
	N      int32  `json:"n"`
	NU     int32  `json:"nu"`
	Units  string `json:"units"`
	UnitN  string `json:"unitN"`
	Fleets string `json:"fleets"`
}

// FeatureCollectionDTO is the trail as GeoJSON.
type FeatureCollectionDTO struct {
	Type     string       `json:"type"`
	Features []FeatureDTO `json:"features"`
}

// TrailDTO is GET /api/site/trail: the window, the fleet filter, the most passes on one segment and the segments.
type TrailDTO struct {
	From    jsjson.Time          `json:"from"`
	To      jsjson.Time          `json:"to"`
	Hours   int                  `json:"hours"`
	FleetID *string              `json:"fleetId"`
	MaxN    int32                `json:"maxN"`
	GeoJSON FeatureCollectionDTO `json:"geojson"`
}

// Cell is trailCell: the merged cell of a window, so the response stays small (3 days 2x2, 7 days 3x3, else 1).
func Cell(hours int) int {
	switch {
	case hours >= days7:
		return cell7d
	case hours >= days3:
		return cell3d
	}
	return 1
}

// Get is getTrail: the trail of the last `hours` hours before now, optionally one fleet.
func (s *Service) Get(ctx context.Context, hours int, fleetID *string, now time.Time) (TrailDTO, error) {
	from := time.UnixMilli(now.UnixMilli() - int64(hours)*msPerHour).UTC()
	rows, err := s.repo.Segments(ctx, from, now, fleetID, Cell(hours))
	if err != nil {
		return TrailDTO{}, err
	}
	fc := GeoJSON(rows)
	maxN := int32(0)
	for _, f := range fc.Features {
		maxN = max(maxN, f.Properties.N)
	}
	return TrailDTO{From: jsjson.Time(from), To: jsjson.Time(now), Hours: hours, FleetID: fleetID, MaxN: maxN, GeoJSON: fc}, nil
}

// RollupHour writes the trail_hourly rows of one closed hour (the INSERT of refreshTrailHourly), for the worker rollup.
func (s *Service) RollupHour(ctx context.Context, h time.Time) error {
	return s.repo.InsertHour(ctx, h)
}

// GeoJSON is trailGeoJSON: each segment becomes a line of two points from Pts (cells near a road already moved onto it).
func GeoJSON(rows []Row) FeatureCollectionDTO {
	fc := FeatureCollectionDTO{Type: "FeatureCollection", Features: make([]FeatureDTO, len(rows))}
	for i, r := range rows {
		unitN := make([]string, len(r.UnitN))
		for j, n := range r.UnitN {
			unitN[j] = strconv.Itoa(int(n))
		}
		fc.Features[i] = FeatureDTO{
			Type: "Feature",
			Geometry: GeometryDTO{Type: "LineString", Coordinates: [2][2]jsjson.Num{
				{jsjson.Num(r.Pts[0]), jsjson.Num(r.Pts[1])},
				{jsjson.Num(r.Pts[2]), jsjson.Num(r.Pts[3])},
			}},
			Properties: FeaturePropsDTO{
				N: r.N, NU: r.NU, Units: strings.Join(r.Units, ","), UnitN: strings.Join(unitN, ","), Fleets: strings.Join(r.Fleets, ","),
			},
		}
	}
	return fc
}
