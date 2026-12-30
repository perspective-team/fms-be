package siteprofile

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

const (
	contentTypeJSON    = "application/json"
	contentTypeGeoJSON = "application/geo+json"
	contentTypeWebP    = "image/webp"
	mapCache           = "private, max-age=300"
)

// Handler serves the site profile routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Layout is GET /api/map/layout, open without a session like the old /map/* files (map of control room and tablet). The
// answer is the raw `NextResponse.json(layout(), { cache-control })` of layoutController: GeoJSON with no `{ data }`,
// because it is the URL of a MapLibre source.
func (h *Handler) Layout(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	b, err := h.svc.Layout(ctx)
	if err != nil {
		return nil, err
	}
	return mapResponse(b, contentTypeJSON), nil
}

func mapResponse(b []byte, contentType string) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		hc.SetHeader("Content-Type", contentType)
		hc.SetHeader("Cache-Control", mapCache)
		hc.SetStatus(http.StatusOK)
		_, _ = hc.BodyWriter().Write(b)
	}}
}

// SiteFileInput is GET /api/map/site/{file}.
type SiteFileInput struct {
	File string `path:"file" doc:"site-meta.json, road-nodes.geojson, road-network.geojson, km-markers.geojson, cameras.geojson, contours.geojson, or basemap-dark, basemap-dark@2x, basemap-light and basemap-light@2x with .webp."`
}

// SiteFile is GET /api/map/site/{file}, open without a session like the layout: a map file of the active profile, raw.
func (h *Handler) SiteFile(ctx context.Context, in *SiteFileInput) (*huma.StreamResponse, error) {
	b, contentType, ok, err := h.svc.SiteFile(ctx, in.File)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "File peta"))
	}
	return mapResponse(b, contentType), nil
}
