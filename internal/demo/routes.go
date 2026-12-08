package demo

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// Enabled is the old enabled(): with DEMO_PANEL_ENABLED false every demo route is 404 "Demo Panel tidak ditemukan",
// before the session check (demo.controller.ts:10).
func Enabled(on bool) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if !on {
			zodx.WriteError(ctx, apperr.NotFound(ctx.Context(), "Demo Panel"))
			return
		}
		next(ctx)
	}
}

// RegisterRoutes adds the five /api/demo routes. enabled is Enabled(cfg), view the old requireUser (the scenario list),
// dispatch the old requireAccess('dispatch') (every action); both run before the input is read.
func RegisterRoutes(api huma.API, h *Handler, enabled, view, dispatch func(huma.Context, func(huma.Context))) {
	tags := []string{"demo"}
	act := huma.Middlewares{enabled, dispatch}
	huma.Register(api, huma.Operation{
		OperationID: "demo-scenarios", Method: http.MethodGet, Path: "/api/demo/scenarios", Tags: tags,
		Summary: "Demo scenarios of the site profile", Middlewares: huma.Middlewares{enabled, view},
	}, h.Scenarios)
	huma.Register(api, huma.Operation{
		OperationID: "demo-run", Method: http.MethodPost, Path: "/api/demo/scenarios/{id}/run", Tags: tags,
		Summary: "Run a demo scenario", Middlewares: act,
	}, h.Run)
	huma.Register(api, huma.Operation{
		OperationID: "demo-speed", Method: http.MethodPost, Path: "/api/demo/speed", Tags: tags,
		Summary: "Pause, resume or set the simulation speed", Middlewares: act,
	}, h.Speed)
	huma.Register(api, huma.Operation{
		OperationID: "demo-weather", Method: http.MethodPost, Path: "/api/demo/weather", Tags: tags,
		Summary: "Set the weather from the Demo Panel", Middlewares: act,
	}, h.Weather)
	huma.Register(api, huma.Operation{
		OperationID: "demo-reset", Method: http.MethodPost, Path: "/api/demo/reset", Tags: tags,
		Summary: "Reset the demo to the seeded state", Middlewares: act,
	}, h.Reset)
}
