package fleet

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the six Setting fleet routes. anyUser is the middleware of GET /api/fleets (fleetsController of
// site.controller.ts:7, requireAccess() with no key: any logged-in user); dispatchOnly is the one of the others
// (requireAccess('dispatch') at fleets.controller.ts:49, :57, :62, :67 and :73). Both run before the input is read: a
// wrong role gets 403 even with a bad body.
//
// Task 24 adds the import routes (`/api/fleets/import/...`) to this file.
func RegisterRoutes(api huma.API, h *Handler, anyUser, dispatchOnly func(huma.Context, func(huma.Context))) {
	tags := []string{"fleets"}
	huma.Register(api, huma.Operation{
		OperationID: "fleets-list", Method: http.MethodGet, Path: "/api/fleets", Tags: tags,
		Summary: "The fleets of the site in a plain list", Middlewares: huma.Middlewares{anyUser},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-setting", Method: http.MethodGet, Path: "/api/fleets/setting", Tags: tags,
		Summary: "Everything the Setting fleet screen shows", Middlewares: huma.Middlewares{dispatchOnly},
	}, h.Setting)
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "fleets-preview", Method: http.MethodPost, Path: "/api/fleets/preview", Tags: tags,
		Summary: "Routes and planning figures of a fleet that is not saved", Middlewares: huma.Middlewares{dispatchOnly},
		Description: "JSON body: loaderUnitId, materialCode, dumpGeofenceId, truckIds (optional, up to 20, default none), " +
			"fleetId (optional: an existing fleet keeps its stored routes when nothing changed).",
	}, h.Preview)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-create", Method: http.MethodPost, Path: "/api/fleets", Tags: tags,
		Summary: "Add a fleet", DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{dispatchOnly},
		Description: "JSON body: name (3 to 60 characters, trimmed), loaderUnitId, materialCode, dumpGeofenceId, " +
			"truckIds (optional, up to 20), isActive (optional, default true). Saves the fleet with its haul and return routes " +
			"and gives each truck an assign_fleet order.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-update", Method: http.MethodPatch, Path: "/api/fleets/{id}", Tags: tags,
		Summary: "Change a fleet", Middlewares: huma.Middlewares{dispatchOnly},
		Description: "JSON body with any of name, loaderUnitId, materialCode, dumpGeofenceId, truckIds, isActive (same rules as " +
			"create) and confirmRouteChange. A body without truckIds counts as an empty list and one without isActive as true.",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-delete", Method: http.MethodDelete, Path: "/api/fleets/{id}", Tags: tags,
		Summary: "Delete a fleet that is off, not a seed fleet and has no history", Middlewares: huma.Middlewares{dispatchOnly},
	}, h.Delete)
}
