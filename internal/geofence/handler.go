// Package geofence serves the geofence map of the tablet (A:app/api/tablet/geofences/route.ts). Geofence editing
// (Site Editor) is a later phase.
package geofence

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// GeofenceGeometry is the ST_AsGeoJSON(geom, 7) of a geofence (always a MultiPolygon). Numbers are jsjson.Num so they
// print like the JS numbers the old route parsed and stringified again.
type GeofenceGeometry struct {
	Type        string             `json:"type"`
	Coordinates [][][][]jsjson.Num `json:"coordinates"`
}

// GeofenceProps is the `properties` literal of the old route: id, name, type, speedLimitKmh, isActive.
type GeofenceProps struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	SpeedLimitKmh *int16 `json:"speedLimitKmh"`
	IsActive      bool   `json:"isActive"`
}

// GeofenceFeature is one geofence: type, id, geometry, properties.
type GeofenceFeature struct {
	Type       string           `json:"type"`
	ID         string           `json:"id"`
	Geometry   GeofenceGeometry `json:"geometry"`
	Properties GeofenceProps    `json:"properties"`
}

// GeofenceCollection is the FeatureCollection inside {data}.
type GeofenceCollection struct {
	Type     string            `json:"type"`
	Features []GeofenceFeature `json:"features"`
}

// GeofencesOutput is the response: {"data": FeatureCollection}, sent by the old `ok(...)` without cache headers.
type GeofencesOutput struct {
	Body struct {
		Data GeofenceCollection `json:"data"`
	}
}

// Handler serves the geofence routes.
type Handler struct{ pool *pgxpool.Pool }

// NewHandler returns a Handler on the pool.
func NewHandler(pool *pgxpool.Pool) *Handler { return &Handler{pool: pool} }

// Tablet is GET /api/tablet/geofences (the tablet session is checked by the route middleware).
func (h *Handler) Tablet(ctx context.Context, _ *struct{}) (*GeofencesOutput, error) {
	rows, err := list(ctx, h.pool)
	if err != nil {
		return nil, err
	}
	out := &GeofencesOutput{}
	out.Body.Data = GeofenceCollection{Type: "FeatureCollection", Features: make([]GeofenceFeature, 0, len(rows))}
	for _, r := range rows {
		var g GeofenceGeometry
		if err := json.Unmarshal(r.Geometry, &g); err != nil {
			return nil, fmt.Errorf("geofence: geometry of %s: %w", r.ID, err)
		}
		out.Body.Data.Features = append(out.Body.Data.Features, GeofenceFeature{
			Type: "Feature", ID: r.ID, Geometry: g,
			Properties: GeofenceProps{ID: r.ID, Name: r.Name, Type: r.Type, SpeedLimitKmh: r.SpeedLimitKmh, IsActive: r.IsActive},
		})
	}
	return out, nil
}
