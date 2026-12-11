package shiftplan

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the shift schedule routes. The four /api/shifts routes need the access key `shifts`
// (M:shifts/shifts.controller.ts: requireAccess('shifts') first, then the body); GET /api/site/shift-schedule needs
// only a session (requireAccess() without keys).
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	shifts := huma.Middlewares{auth.RequireAccess(store, access.KeyShifts)}
	tags := []string{"shifts"}
	huma.Register(api, huma.Operation{
		OperationID: "shifts-overview", Method: http.MethodGet, Path: "/api/shifts",
		Summary: "Schedule versions with their status", Tags: tags, Middlewares: shifts,
	}, h.Overview)
	huma.Register(api, huma.Operation{
		OperationID: "shifts-save", Method: http.MethodPost, Path: "/api/shifts",
		Summary: "Save a schedule change as a scheduled change", Tags: tags, Middlewares: shifts,
	}, h.Save)
	huma.Register(api, huma.Operation{
		OperationID: "shifts-preview", Method: http.MethodPost, Path: "/api/shifts/preview",
		Summary: "Plan a schedule change without saving it", Tags: tags, Middlewares: shifts,
	}, h.Preview)
	huma.Register(api, huma.Operation{
		OperationID: "shifts-cancel", Method: http.MethodDelete, Path: "/api/shifts/scheduled",
		Summary: "Cancel the scheduled change whose transition shift has not started", Tags: tags, Middlewares: shifts,
	}, h.Cancel)
	huma.Register(api, huma.Operation{
		OperationID: "site-shift-schedule", Method: http.MethodGet, Path: "/api/site/shift-schedule",
		Summary: "The schedule in force now and after, for the browser", Tags: []string{"site"},
		Middlewares: huma.Middlewares{auth.RequireAccess(store)},
	}, h.ClientSchedule)
	huma.Register(api, huma.Operation{
		OperationID: "ui-context", Method: http.MethodGet, Path: "/api/ui/context",
		Summary: "Site profile, zones, shift schedule and the session of the request, for server-rendered screens (no session needed)", Tags: []string{"site"},
	}, h.UIContext(store))
}
