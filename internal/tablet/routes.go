package tablet

import (
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	shiftEndPath = "/api/tablet/shift-end"
	syncPath     = "/api/tablet/sync"
	tagTablet    = "tablet"
)

// RegisterRoutes adds the tablet session routes. Units, roster, the roster photo, login and logout need no session
// (the old controllers did not call requireTablet); GET photo runs behind the tablet session middleware.
func RegisterRoutes(api huma.API, h *Handler, tablet func(huma.Context, func(huma.Context))) {
	tags := []string{tagTablet}
	huma.Register(api, huma.Operation{
		OperationID: "tablet-units", Method: http.MethodGet, Path: "/api/tablet/units",
		Summary: "Units that carry a tablet (unit picker)", Tags: tags,
	}, h.Units)
	huma.Register(api, huma.Operation{
		OperationID: "tablet-roster", Method: http.MethodGet, Path: "/api/tablet/roster",
		Summary: "Operators who may log in on a unit now", Tags: tags,
	}, h.Roster)
	huma.Register(api, huma.Operation{
		OperationID: "tablet-roster-photo", Method: http.MethodGet, Path: "/api/tablet/operators/{id}/photo",
		Summary: "Photo of an operator on the unit's login list", Tags: tags,
	}, h.RosterPhoto)
	huma.Register(api, huma.Operation{
		OperationID: "tablet-login", Method: http.MethodPost, Path: "/api/tablet/login",
		Summary: "Operator login with PIN (sets the fms_tablet cookie)", Tags: tags,
	}, h.Login)
	huma.Register(api, huma.Operation{
		OperationID: "tablet-logout", Method: http.MethodPost, Path: "/api/tablet/logout",
		Summary: "Technical logout: closes the session and holds the unit", Tags: tags,
	}, h.Logout)
	huma.Register(api, huma.Operation{
		OperationID: "tablet-photo", Method: http.MethodGet, Path: "/api/tablet/photo",
		Summary: "Photo of the session's operator", Tags: tags, Middlewares: huma.Middlewares{tablet},
	}, h.Photo)

	// Task 10: the screen state (the stream is a plain handler, RegisterStream).
	huma.Register(api, huma.Operation{
		OperationID: "tablet-state", Method: http.MethodGet, Path: "/api/tablet/state",
		Summary: "Everything the tablet screen needs in one call", Tags: tags, Middlewares: huma.Middlewares{tablet},
	}, h.State)
	registerFlowRoutes(api, h, tablet)
}

// registerFlowRoutes adds the work flow routes (Task 9), all behind the tablet session middleware: the old controllers
// called requireTablet before parseJson.
func registerFlowRoutes(api huma.API, h *Handler, tablet func(huma.Context, func(huma.Context))) {
	op := func(id, method, path, summary string, status int) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{tagTablet},
			DefaultStatus: status, Middlewares: huma.Middlewares{tablet},
		}
	}
	post, get := http.MethodPost, http.MethodGet
	huma.Register(api, op("tablet-p2h", post, "/api/tablet/p2h", "Send the P2H of the session (once; a resend gets the same answer)", 0), h.P2H)
	huma.Register(api, op("tablet-fit-check", post, "/api/tablet/fit-check", "Send the fit to work form (once, after the P2H)", 0), h.FitCheck)
	huma.Register(api, op("tablet-shift-summary", get, "/api/tablet/shift-summary", "Session summary so far for the Shift end dialog", 0), h.ShiftSummary)
	huma.Register(api, op("tablet-shift-end", post, shiftEndPath, "Shift end: close the session with the HM end", 0), h.ShiftEnd)
	// Huma marks every RawBody required and answers an empty body itself; the old parseJsonOrEmpty read it as `{}`. The
	// JSON schema is only documentation: set before Register, Huma would check the raw body with it.
	jsonBody(api, shiftEndPath, reflect.TypeFor[ShiftEndBody](), false)
	huma.Register(api, op("tablet-status", post, "/api/tablet/status", "Set the unit status from the tablet", 0), h.Status)
	huma.Register(api, op("tablet-start-work", post, "/api/tablet/start-work", "Mulai kerja: accept the assignment and go Operating", 0), h.StartWork)
	huma.Register(api, op("tablet-breakdown", post, "/api/tablet/breakdown", "Report a breakdown of the unit", http.StatusCreated), h.Breakdown)
	huma.Register(api, op("tablet-message", post, "/api/tablet/messages", "Send a message to the dispatcher", http.StatusCreated), h.Message)
	huma.Register(api, op("tablet-messages-read", post, "/api/tablet/messages/read", "Mark the dispatcher's messages read", 0), h.ReadMessages)
	// Not the session middleware: the cookie names the operator, its session may be closed already.
	huma.Register(api, huma.Operation{
		OperationID: "tablet-sync", Method: post, Path: syncPath, Tags: []string{tagTablet},
		Summary: "Send the taps that waited for the network", Middlewares: huma.Middlewares{auth.RequireTabletOwner(h.store)},
	}, h.Sync)
	jsonBody(api, syncPath, reflect.TypeFor[TabletSyncBody](), true)
	huma.Register(api, op("tablet-order-ack", post, "/api/tablet/orders/{id}/ack", "Accept a dispatcher order", 0), h.AckOrder)
}

// jsonBody documents the JSON body of a POST that is read raw.
func jsonBody(api huma.API, path string, t reflect.Type, required bool) {
	rb := api.OpenAPI().Paths[path].Post.RequestBody
	rb.Required = required
	rb.Content = map[string]*huma.MediaType{"application/json": {Schema: api.OpenAPI().Components.Schemas.Schema(t, true, "")}}
}
