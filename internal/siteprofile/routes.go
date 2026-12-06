package siteprofile

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the site profile routes. The map layout needs no session (the old proxy left /api/map/layout
// public, like the /map/* files before it); the profile list and the switch run behind `developer`, the middleware
// the caller passes (auth.RequireRole), before the body is read.
func RegisterRoutes(api huma.API, h *Handler, developer func(huma.Context, func(huma.Context))) {
	tags := []string{"settings"}
	huma.Register(api, huma.Operation{
		OperationID: "map-layout", Method: http.MethodGet, Path: "/api/map/layout", Tags: []string{"site"},
		Summary: "Map layer of the active site profile (pit, disposal, label) as GeoJSON, open without a session",
	}, h.Layout)
	huma.Register(api, huma.Operation{
		OperationID: "site-profile-get", Method: http.MethodGet, Path: "/api/settings/site-profile", Tags: tags,
		Summary: "Active site profile, the choices and the last switch job (developer only)", Middlewares: huma.Middlewares{developer},
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "site-profile-switch", Method: http.MethodPost, Path: "/api/settings/site-profile", Tags: tags,
		Summary:       "Ask the worker to seed again with another profile (data is replaced, developer only)",
		DefaultStatus: http.StatusAccepted, Middlewares: huma.Middlewares{developer},
	}, h.Switch)
}
