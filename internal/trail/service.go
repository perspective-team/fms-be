package trail

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

const msPerHour = int64(time.Hour / time.Millisecond)

// Service is M:site/trail.service.ts.
type Service struct{ repo *Repository }

// NewService returns a Service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{repo: NewRepository(pool)} }

// FeatureDTO is one segment: a GeoJSON line of two points with the number of passes.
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

// FeaturePropsDTO is `properties` of a segment.
type FeaturePropsDTO struct {
	N int32 `json:"n"`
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

// Get is getTrail: the trail of the last `hours` hours (1, 8 or 24) before now, optionally one fleet.
func (s *Service) Get(ctx context.Context, hours int, fleetID *string, now time.Time) (TrailDTO, error) {
	from := time.UnixMilli(now.UnixMilli() - int64(hours)*msPerHour).UTC()
	rows, err := s.repo.Segments(ctx, from, now, fleetID)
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

// GeoJSON is trailGeoJSON: whole grid cells become a line of two points with the number of passes `n`.
func GeoJSON(rows []Row) FeatureCollectionDTO {
	fc := FeatureCollectionDTO{Type: "FeatureCollection", Features: make([]FeatureDTO, len(rows))}
	for i, r := range rows {
		fc.Features[i] = FeatureDTO{
			Type: "Feature",
			Geometry: GeometryDTO{Type: "LineString", Coordinates: [2][2]jsjson.Num{
				{jsjson.Num(float64(r.X1) / Grid), jsjson.Num(float64(r.Y1) / Grid)},
				{jsjson.Num(float64(r.X2) / Grid), jsjson.Num(float64(r.Y2) / Grid)},
			}},
			Properties: FeaturePropsDTO{N: r.N},
		}
	}
	return fc
}
