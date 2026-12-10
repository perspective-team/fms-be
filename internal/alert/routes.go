package alert

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// viewKeys are the access keys of the list and the detail (alerts.controller.ts:8 and :13).
var viewKeys = []string{access.KeyAlerts, access.KeyLive, access.KeySafety, access.KeyMaintenance}

// RegisterRoutes adds the control room alert routes. Each route checks the session and the role first (401, then 403),
// before the old controller read the query, the id or the body.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"alerts"}
	view := huma.Middlewares{auth.RequireAccess(store, viewKeys...)}
	huma.Register(api, huma.Operation{
		OperationID: "alerts-list", Method: http.MethodGet, Path: "/api/alerts", Tags: tags,
		Summary: "Alerts of the last hours for the role, and how many are open", Middlewares: view,
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "alerts-detail", Method: http.MethodGet, Path: "/api/alerts/{id}", Tags: tags,
		Summary:     "One alert with its activity and, for a breakdown alert, the stage of the breakdown",
		Middlewares: view,
	}, h.Detail)
	huma.Register(api, huma.Operation{
		OperationID: "alerts-action", Method: http.MethodPost, Path: "/api/alerts/{id}/{action}", Tags: tags,
		Summary: "Acknowledge, assign, note, resolve or dismiss an alert",
		Description: "action is ack, assign, note, resolve or dismiss. The optional JSON body {\"note\": up to 500 characters, " +
			"\"assignee\": up to 80} is trimmed; a body that does not fit is ignored. A breakdown alert is acknowledged, " +
			"assigned (to a mechanic) and resolved through its breakdown.",
		Middlewares: huma.Middlewares{actionGuard(store)},
	}, h.Act)
}
