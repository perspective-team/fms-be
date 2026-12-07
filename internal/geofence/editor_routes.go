package geofence

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterEditorRoutes adds the five Site Editor routes of geofences. anyUser is the middleware of the list
// (requireAccess() with no key: any logged-in user); editor is the one of the writes (requireAccess('site_editor',
// 'master'): either key, geofences.controller.ts:41, :46, :52, :57). Both run before the input is read.
func RegisterEditorRoutes(api huma.API, h *EditorHandler, anyUser, editor func(huma.Context, func(huma.Context))) {
	tags := []string{"geofences"}
	huma.Register(api, huma.Operation{
		OperationID: "site-geofences-list", Method: http.MethodGet, Path: "/api/site/geofences",
		Summary: "Every geofence of the site (map and editor), inactive ones too", Tags: tags,
		Middlewares: huma.Middlewares{anyUser},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "site-geofences-create", Method: http.MethodPost, Path: "/api/site/geofences",
		Summary: "Draw a geofence", Tags: tags, DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{editor},
		Description: "JSON body: name (3 to 80 characters, trimmed), type (loading, dumping, checkpoint, speed_zone, " +
			"restricted, facility or destination), speedLimitKmh (integer 5 to 80 or null; required for speed_zone), " +
			"materialCode (up to 20 characters or null), loaderUnitId (unit id or null; front only), isActive (default " +
			"true), geometry (GeoJSON Polygon with one closed ring of 4 to 201 points, or MultiPolygon of 1 to 8 such " +
			"polygons, inside the site box), shape ({kind: polygon} or {kind: circle, center, radiusM 10 to 2000}), " +
			"parentId (the work area of a destination box; only and always for type destination). A new work area gets " +
			"its destination box from the road that enters it (destinationId, null when no road crosses it).",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "site-geofences-update", Method: http.MethodPatch, Path: "/api/site/geofences/{id}",
		Summary: "Change a geofence", Tags: tags, Middlewares: huma.Middlewares{editor},
		Description: "JSON body with at least one of name, type (not destination), speedLimitKmh, materialCode, " +
			"loaderUnitId, isActive, geometry, shape, nodeId (the truck stop point of a work area: a road node inside or " +
			"at most 20 m from the area; null picks it again automatically); plus confirmRouteChange (needed when the " +
			"stop point moves for an active fleet with trucks, 409 GEOFENCE_ROUTE_CONFIRM) and expectUpdatedAt (the " +
			"updatedAt the form was opened with; another value is 409 GEOFENCE_STALE).",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "site-geofences-delete", Method: http.MethodDelete, Path: "/api/site/geofences/{id}",
		Summary: "Delete a geofence drawn in the editor that has no history", Tags: tags,
		Middlewares: huma.Middlewares{editor},
	}, h.Delete)
	huma.Register(api, huma.Operation{
		OperationID: "site-geofences-destination", Method: http.MethodPost, Path: "/api/site/geofences/{id}/destination",
		Summary: "Rebuild the destination box of a work area from the road that enters it", Tags: tags,
		Middlewares: huma.Middlewares{editor},
	}, h.Rebuild)
}
