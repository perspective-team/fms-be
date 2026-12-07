package road

import (
	"context"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	coordScale   = 1e7 // round7 of roadsGeo: Math.round(v * 1e7) / 1e7
	bearingScale = 10  // Math.round(bearing * 10) / 10
	noStore      = "no-store"
	featureType  = "Feature"
	collection   = "FeatureCollection"
)

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.
// Field order of every struct is the order of the TS object literal in roadsGeo (A:modules/roads/roads.service.ts:303).

// SegmentGeometry is the segment line as ST_AsGeoJSON(geom, 7) wrote it (not rounded again).
type SegmentGeometry struct {
	Type        string          `json:"type"`
	Coordinates [][2]jsjson.Num `json:"coordinates"`
}

// SegmentProps is the `properties` of a segment feature in `segments` of roadsGeo.
type SegmentProps struct {
	ID            string      `json:"id"`
	Road          string      `json:"road"`
	RoadName      string      `json:"road_name"`
	Kind          string      `json:"kind"`
	FromNode      string      `json:"from_node"`
	ToNode        string      `json:"to_node"`
	LengthM       jsjson.Num  `json:"length_m"`
	SpeedLimitKmh int16       `json:"speed_limit_kmh"`
	WidthM        *int16      `json:"width_m"`
	GradePct      *jsjson.Num `json:"grade_pct"`
	TwoWay        bool        `json:"two_way"`
	Source        string      `json:"source"`
	IsActive      bool        `json:"is_active"`
	Used          bool        `json:"used"`
	HasSpeedSign  bool        `json:"has_speed_sign"`
}

// SegmentFeature is one segment: type, id, geometry, properties.
type SegmentFeature struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	Geometry   SegmentGeometry `json:"geometry"`
	Properties SegmentProps    `json:"properties"`
}

// SegmentCollection is the `segments` FeatureCollection.
type SegmentCollection struct {
	Type     string           `json:"type"`
	Features []SegmentFeature `json:"features"`
}

// SignGeometry is a sign point, [lon, lat] after round7.
type SignGeometry struct {
	Type        string        `json:"type"`
	Coordinates [2]jsjson.Num `json:"coordinates"`
}

// SignProps is the `properties` of a sign feature in `signs` of roadsGeo. is_active is always true: only active signs are read.
type SignProps struct {
	ID            string      `json:"id"`
	SignType      string      `json:"sign_type"`
	SpeedLimitKmh *int16      `json:"speed_limit_kmh"`
	Label         *string     `json:"label"`
	Direction     string      `json:"direction"`
	Bearing       *jsjson.Num `json:"bearing"`
	SegmentID     string      `json:"segment_id"`
	Road          string      `json:"road"`
	FromNode      string      `json:"from_node"`
	ToNode        string      `json:"to_node"`
	Source        string      `json:"source"`
	IsActive      bool        `json:"is_active"`
}

// SignFeature is one sign: type, id, geometry, properties.
type SignFeature struct {
	Type       string       `json:"type"`
	ID         string       `json:"id"`
	Geometry   SignGeometry `json:"geometry"`
	Properties SignProps    `json:"properties"`
}

// SignCollection is the `signs` FeatureCollection.
type SignCollection struct {
	Type     string        `json:"type"`
	Features []SignFeature `json:"features"`
}

// TabletRoads is `data` of GET /api/tablet/roads: segments and signs (the tablet controller dropped nodes and sta).
type TabletRoads struct {
	Segments SegmentCollection `json:"segments"`
	Signs    SignCollection    `json:"signs"`
}

// RoadsOutput is the raw `NextResponse.json({data}, no-store)` of tabletListController.
type RoadsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data TabletRoads `json:"data"`
	}
}

// Handler serves the road routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// segmentCollection is the `segments` FeatureCollection of roadsGeo.
func segmentCollection(segs []Segment) SegmentCollection {
	out := SegmentCollection{Type: collection, Features: make([]SegmentFeature, len(segs))}
	for i, s := range segs {
		coords := make([][2]jsjson.Num, len(s.Coordinates))
		for j, c := range s.Coordinates {
			coords[j] = [2]jsjson.Num{jsjson.Num(c[0]), jsjson.Num(c[1])}
		}
		p := SegmentProps{
			ID: s.ID, Road: s.RoadCode, RoadName: s.RoadName, Kind: s.Kind, FromNode: s.FromNode, ToNode: s.ToNode,
			LengthM: jsjson.Num(s.LengthM), SpeedLimitKmh: s.SpeedLimitKmh, WidthM: s.WidthM, TwoWay: s.TwoWay,
			Source: s.Source, IsActive: s.IsActive, Used: s.Used, HasSpeedSign: s.HasSpeedSign,
		}
		if s.GradePct != nil {
			gr := jsjson.Num(*s.GradePct)
			p.GradePct = &gr
		}
		out.Features[i] = SegmentFeature{
			Type: featureType, ID: s.ID, Geometry: SegmentGeometry{Type: "LineString", Coordinates: coords}, Properties: p,
		}
	}
	return out
}

// signCollection is the `signs` FeatureCollection of roadsGeo.
func signCollection(signs []Sign) SignCollection {
	out := SignCollection{Type: collection, Features: make([]SignFeature, len(signs))}
	for i, s := range signs {
		p := SignProps{
			ID: s.ID, SignType: s.SignType, SpeedLimitKmh: s.SpeedLimitKmh, Label: s.Label, Direction: s.Direction,
			SegmentID: s.SegmentID, Road: s.Road, FromNode: s.FromNode, ToNode: s.ToNode, Source: s.Source, IsActive: true,
		}
		if s.Bearing != nil {
			b := jsjson.Num(jsmath.Round(*s.Bearing*bearingScale) / bearingScale)
			p.Bearing = &b
		}
		out.Features[i] = SignFeature{
			Type: featureType, ID: s.ID, Properties: p,
			Geometry: SignGeometry{Type: "Point", Coordinates: [2]jsjson.Num{round7(s.Lon), round7(s.Lat)}},
		}
	}
	return out
}

// Tablet is GET /api/tablet/roads (the tablet session is checked by the route middleware).
func (h *Handler) Tablet(ctx context.Context, _ *struct{}) (*RoadsOutput, error) {
	g, err := h.svc.Tablet(ctx)
	if err != nil {
		return nil, err
	}
	out := &RoadsOutput{CacheControl: noStore}
	out.Body.Data = TabletRoads{Segments: segmentCollection(g.Segments), Signs: signCollection(g.Signs)}
	return out, nil
}

// round7 is `Math.round(v * 1e7) / 1e7`.
func round7(v float64) jsjson.Num { return jsjson.Num(jsmath.Round(v*coordScale) / coordScale) }
