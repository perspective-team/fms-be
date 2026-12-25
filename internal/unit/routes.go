package unit

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the unit routes. Each takes the access keys of its old controller (M:units/units.controller.ts):
// the list and the stats of a unit any session (`requireAccess()`, :30, :35), the summary and the Excel `units` (:42,
// :50), a tab `units` and the key of the tab (`requireAccess('units')` then `requireAccess(TAB_KEY[tab])`, :81-82:
// production, fuel, safety, maintenance), the history `live` (:95) and the track `playback` or `live` (:118). 401 comes
// first, then 403, both before the input is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"units"}
	session := huma.Middlewares{auth.RequireAccess(store)}
	units := auth.RequireAccess(store, access.KeyUnits)
	tab := func(key string) huma.Middlewares { return huma.Middlewares{units, auth.RequireAccess(store, key)} }

	huma.Register(api, huma.Operation{
		OperationID: "unit-list", Method: http.MethodGet, Path: "/api/units", Tags: tags,
		Summary: "Every active unit with its model, fleet and default operators", Middlewares: session,
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "unit-summary", Method: http.MethodGet, Path: "/api/units/summary", Tags: tags,
		Summary: "Running shift per unit: volume, fuel and hour meter", Middlewares: huma.Middlewares{units},
	}, h.Summary)
	huma.Register(api, huma.Operation{
		OperationID: "unit-export", Method: http.MethodGet, Path: "/api/units/export", Tags: tags,
		Summary: "Excel of the unit table for the running shift", Middlewares: huma.Middlewares{units},
	}, h.Export)
	huma.Register(api, huma.Operation{
		OperationID: "unit-stats", Method: http.MethodGet, Path: "/api/units/{id}", Tags: tags,
		Summary: "Stats of the running shift of one unit", Middlewares: session,
	}, h.Stats)
	huma.Register(api, huma.Operation{
		OperationID: "unit-performance", Method: http.MethodGet, Path: "/api/units/{id}/performance", Tags: tags,
		Summary: "Performance tab: ritase, volume, cycle phases and time model of a period", Middlewares: tab(access.KeyProduction),
	}, h.Performance)
	huma.Register(api, huma.Operation{
		OperationID: "unit-fuel", Method: http.MethodGet, Path: "/api/units/{id}/fuel", Tags: tags,
		Summary: "Fuel tab: liters, burn rate, series and refuels of a period", Middlewares: tab(access.KeyFuel),
	}, h.Fuel)
	huma.Register(api, huma.Operation{
		OperationID: "unit-safety", Method: http.MethodGet, Path: "/api/units/{id}/safety", Tags: tags,
		Summary: "Safety tab: overspeed, fatigue and operator sessions of a period", Middlewares: tab(access.KeySafety),
	}, h.Safety)
	huma.Register(api, huma.Operation{
		OperationID: "unit-maintenance", Method: http.MethodGet, Path: "/api/units/{id}/maintenance", Tags: tags,
		Summary: "Maintenance tab: breakdowns, MTBF and MTTR of a period", Middlewares: tab(access.KeyMaintenance),
	}, h.Maintenance)
	huma.Register(api, huma.Operation{
		OperationID: "unit-history", Method: http.MethodGet, Path: "/api/units/{id}/history", Tags: tags,
		Summary:     "History of a period: status bars per calendar day, totals, events, breakdowns and operators",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyLive)},
	}, h.History)
	huma.Register(api, huma.Operation{
		OperationID: "unit-track", Method: http.MethodGet, Path: "/api/units/{id}/track", Tags: tags,
		Summary:     "GPS track, markers and activity band of a period of at most 24 hours, for the playback",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyPlayback, access.KeyLive)},
	}, h.Track)
}
