package siteprofile

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the map files of the site profile.
func RegisterRoutes(api huma.API, h *Handler) {
	huma.Register(api, huma.Operation{
		OperationID: "map-layout", Method: http.MethodGet, Path: "/api/map/layout", Tags: []string{"site"},
		Summary: "Map layer of the active site profile (pit, disposal, label) as GeoJSON (control room login of the site, or its tablet cookie; else 404)",
	}, h.Layout)
	huma.Register(api, huma.Operation{
		OperationID: "map-site-file", Method: http.MethodGet, Path: "/api/map/site/{file}", Tags: []string{"site"},
		Summary: "Map file of the active site profile (site meta, roads, KM markers, cameras, contours, base map image; control room login of the site, or its tablet cookie; else 404)",
	}, h.SiteFile)
}
