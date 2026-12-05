package geofence

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds GET /api/tablet/geofences behind the tablet session middleware (auth.RequireTablet).
func RegisterRoutes(api huma.API, h *Handler, tablet func(huma.Context, func(huma.Context))) {
	huma.Register(api, huma.Operation{
		OperationID: "tablet-geofences",
		Method:      http.MethodGet,
		Path:        "/api/tablet/geofences",
		Summary:     "Geofences for the tablet map and zone banners",
		Tags:        []string{"tablet"},
		Middlewares: huma.Middlewares{tablet},
	}, h.Tablet)
}
