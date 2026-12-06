package weather

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds GET and POST /api/weather. view is the middleware of the old `requireAccess()` (any control room
// user, auth.RequireAccess without keys); dispatch is `requireAccess('dispatch')`. Both run before the body is read.
func RegisterRoutes(api huma.API, h *Handler, view, dispatch func(huma.Context, func(huma.Context))) {
	tags := []string{"weather"}
	huma.Register(api, huma.Operation{
		OperationID: "weather-state", Method: http.MethodGet, Path: "/api/weather", Tags: tags,
		Summary: "Weather now, the rain time of the running shift and its rain records", Middlewares: huma.Middlewares{view},
	}, h.State)
	huma.Register(api, huma.Operation{
		OperationID: "weather-set", Method: http.MethodPost, Path: "/api/weather", Tags: tags,
		Summary: "Record rain or clear (the worker closes and opens the weather record, the simulator follows)", Middlewares: huma.Middlewares{dispatch},
	}, h.Set)
}
