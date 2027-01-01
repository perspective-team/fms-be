package report

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the report read routes and the overspeed patch. Each route takes the access keys of its old
// controller (M:reports/reports.controller.ts): production and its cycles `production` or `reports` (:27, :31), fuel
// and the fuel of a unit `fuel` or `reports` (:35, :39), safety `safety` or `reports` (:44), breakdown stats
// `maintenance` or `reports` (:48), the overspeed patch `safety` only (:59). 401 comes first, then 403, both before
// the input is read (requireAccess ran before the period and the body were parsed).
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"reports"}
	reads := func(key string) huma.Middlewares {
		return huma.Middlewares{auth.RequireAccess(store, key, access.KeyReports)}
	}
	huma.Register(api, huma.Operation{
		OperationID: "report-production", Method: http.MethodGet, Path: "/api/production", Tags: tags,
		Summary:     "Production per unit, fleet, day, loading front and the suspect cycles of a period",
		Middlewares: reads(access.KeyProduction),
	}, h.Production)
	huma.Register(api, huma.Operation{
		OperationID: "report-unit-cycles", Method: http.MethodGet, Path: "/api/production/cycles", Tags: tags,
		Summary:     "The latest cycles of one unit in a period",
		Middlewares: reads(access.KeyProduction),
	}, h.UnitCycles)
	huma.Register(api, huma.Operation{
		OperationID: "report-fuel", Method: http.MethodGet, Path: "/api/fuel", Tags: tags,
		Summary:     "Fuel per unit, per fleet and the refuel events of a period",
		Middlewares: reads(access.KeyFuel),
	}, h.Fuel)
	huma.Register(api, huma.Operation{
		OperationID: "report-fuel-unit-hourly", Method: http.MethodGet, Path: "/api/fuel/units/{id}/hourly", Tags: tags,
		Summary:     "Fuel per hour of one unit in a period",
		Middlewares: reads(access.KeyFuel),
	}, h.FuelHourly)
	huma.Register(api, huma.Operation{
		OperationID: "report-safety", Method: http.MethodGet, Path: "/api/safety", Tags: tags,
		Summary:     "Overspeed events, operator safety scores, zone violations and fatigue of a period",
		Middlewares: reads(access.KeySafety),
	}, h.Safety)
	huma.Register(api, huma.Operation{
		OperationID: "report-breakdown-stats", Method: http.MethodGet, Path: "/api/breakdowns/stats", Tags: tags,
		Summary:     "Breakdowns per category, MTTR, MTBF and PA per unit of a period",
		Middlewares: reads(access.KeyMaintenance),
	}, h.BreakdownStats)
	huma.Register(api, huma.Operation{
		OperationID: "report-overspeed-patch", Method: http.MethodPatch, Path: "/api/safety/overspeed/{id}", Tags: tags,
		Summary:     "Mark an overspeed event as acknowledged, coached or closed",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeySafety)},
	}, h.OverspeedPatch)
	// M:reports/reports.controller.ts: the overview takes `overview`, `performance` or `reports`, the report by type
	// `reports` only; the type is parsed after requireAccess, then the period.
	huma.Register(api, huma.Operation{
		OperationID: "report-overview", Method: http.MethodGet, Path: "/api/reports/overview", Tags: tags,
		Summary:     "Overview of a period: production, ratios, time model, constraints and fuel",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyOverview, access.KeyPerformance, access.KeyReports)},
	}, h.Overview)
	huma.Register(api, huma.Operation{
		OperationID: "report-by-type", Method: http.MethodGet, Path: "/api/reports/{type}", Tags: tags,
		Summary:     "A report as JSON preview (default), Excel (format=xlsx) or CSV (format=csv): production, ritase, fuel, overspeed, availability, timemodel or p2h",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyReports)},
	}, h.Report)
	// reportDetailController: `reports` only, then the type literal, then the id.
	huma.Register(api, huma.Operation{
		OperationID: "report-detail", Method: http.MethodGet, Path: "/api/reports/{type}/{id}", Tags: tags,
		Summary:     "Detail of one report row: the P2H checklist and fit form of one operator session (type p2h only)",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyReports)},
	}, h.ReportDetail)
}
