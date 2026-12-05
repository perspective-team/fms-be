package tablet

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the tablet session routes. Units, roster, the roster photo, login and logout need no session
// (the old controllers did not call requireTablet); GET photo runs behind the tablet session middleware.
func RegisterRoutes(api huma.API, h *Handler, tablet func(huma.Context, func(huma.Context))) {
	tags := []string{"tablet"}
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
}
