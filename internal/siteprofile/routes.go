package siteprofile

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the site profile routes. The map files need no session (the old proxy left /api/map/layout and
// /api/map/site public, like the /map/* files before them); the profile list and the switch run behind `developer`, the middleware
// the caller passes (auth.RequireRole), before the body is read.
func RegisterRoutes(api huma.API, h *Handler, developer func(huma.Context, func(huma.Context))) {
	tags := []string{"settings"}
	huma.Register(api, huma.Operation{
		OperationID: "map-layout", Method: http.MethodGet, Path: "/api/map/layout", Tags: []string{"site"},
		Summary: "Map layer of the active site profile (pit, disposal, label) as GeoJSON, open without a session",
	}, h.Layout)
	huma.Register(api, huma.Operation{
		OperationID: "map-site-file", Method: http.MethodGet, Path: "/api/map/site/{file}", Tags: []string{"site"},
		Summary: "Map file of the active site profile (site meta, roads, KM markers, cameras, contours, base map image), open without a session",
	}, h.SiteFile)
	huma.Register(api, huma.Operation{
		OperationID: "site-profile-get", Method: http.MethodGet, Path: "/api/settings/site-profile", Tags: tags,
		Summary: "Active site profile, the choices and the last switch job (developer only)", Middlewares: huma.Middlewares{developer},
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "site-profile-switch", Method: http.MethodPost, Path: "/api/settings/site-profile", Tags: tags,
		Summary: "Locked: always 409 SITE_PROFILE_LOCKED (SITE_PROFILE_ACTIVE for the active one). A site is changed on the " +
			"server, each site has its own database (developer only)",
		DefaultStatus: http.StatusAccepted, Middlewares: huma.Middlewares{developer},
	}, h.Switch)
}
