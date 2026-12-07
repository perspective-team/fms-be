package route

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the five route editor routes. The access keys are the ones the old controller passed to
// requireAccess (M:routes/routes.controller.ts): the list needs only a session (:8), preview, create and delete need
// `site_editor` (:13, :18, :24), send needs `dispatch` (:29). The check runs as middleware, before the input is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	anyUser := huma.Middlewares{auth.RequireAccess(store)}
	editor := huma.Middlewares{auth.RequireAccess(store, access.KeySiteEditor)}
	dispatcher := huma.Middlewares{auth.RequireAccess(store, access.KeyDispatch)}
	tags := []string{"site"}
	huma.Register(api, huma.Operation{
		OperationID: "site-routes-list", Method: http.MethodGet, Path: "/api/site/routes", Tags: tags,
		Summary: "Routes: custom ones first, with their line and whether a fleet or an order uses them", Middlewares: anyUser,
	}, h.List)
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "site-routes-preview", Method: http.MethodPost, Path: "/api/site/routes/preview", Tags: tags,
		Summary: "Find a route over the road network without saving it", Middlewares: editor,
		Description: "JSON body: from and to (road node ids, 2 to 12 characters A-Z 0-9 _), via (optional, up to 8 waypoint node ids). " +
			"Answers the edges, node ids, length in metres, trip minutes and the GeoJSON line. 422 NO_ROUTE when the points are not connected.",
	}, h.Preview)
	huma.Register(api, huma.Operation{
		OperationID: "site-routes-create", Method: http.MethodPost, Path: "/api/site/routes", Tags: tags,
		Summary: "Save a custom route", DefaultStatus: http.StatusCreated, Middlewares: editor,
		Description: "JSON body: name (3 to 80 characters, trimmed) and stops ({ from, to, via }, as for the preview). Answers the id (R-C-01, ...) and the computed route.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "site-routes-delete", Method: http.MethodDelete, Path: "/api/site/routes/{id}", Tags: tags,
		Summary: "Delete a custom route that no fleet or order used", Middlewares: editor,
	}, h.Delete)
	huma.Register(api, huma.Operation{
		OperationID: "site-routes-send", Method: http.MethodPost, Path: "/api/site/routes/{id}/send", Tags: tags,
		Summary: "Send a route to units or a fleet as follow_route orders", Middlewares: dispatcher,
		Description: "JSON body: unitIds (up to 40 unit codes) and/or fleetId (every truck now in the fleet), note (optional, up to 300 characters). " +
			"A unit the order is refused for (breakdown, not live, a road switched off) is listed in skipped with the reason.",
	}, h.Send)
}
