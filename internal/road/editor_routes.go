package road

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterEditorRoutes adds the eight routes of the Site Editor for roads and road points. anyUser is the middleware of
// the two GETs (requireAccess() with no key: any logged-in user); siteEditor is the one of the writes
// (requireAccess('site_editor')). Both run before the input is read.
func RegisterEditorRoutes(api huma.API, h *EditorHandler, anyUser, siteEditor func(huma.Context, func(huma.Context))) {
	tags := []string{"roads"}
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "site-roads-list", Method: http.MethodGet, Path: "/api/site/roads",
		Summary: "Road segments, nodes, STA and signs of the site (map and editor)", Tags: tags,
		Middlewares: huma.Middlewares{anyUser},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "site-roads-create", Method: http.MethodPost, Path: "/api/site/roads",
		Summary: "Draw a road", Tags: tags, DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{siteEditor},
		Description: "JSON body: roadCode (2 to 16 characters A-Z 0-9 -, trimmed, upper case), roadName (1 to 60), " +
			"kind (haul, rim, ramp, dump_ramp or access, default access), speedLimitKmh (integer 5 to 80, default 20), " +
			"widthM (integer 4 to 60, default 15), twoWay (default true), coordinates (2 to 200 [lon, lat] pairs inside the " +
			"site box). An end within 25 m of a node sticks to it, an end on a segment splits it there.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "site-roads-update", Method: http.MethodPatch, Path: "/api/site/roads/{id}",
		Summary: "Change or close a road", Tags: tags, Middlewares: huma.Middlewares{siteEditor},
		Description: "JSON body with at least one of roadName, kind, speedLimitKmh, widthM, twoWay, isActive (same rules " +
			"as create). Closing a road or making it one way is refused while an active fleet uses it (409 ROAD_IN_FLEET) " +
			"or when it is the only road to an important node (409 ROAD_CUTS_OFF).",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "site-roads-delete", Method: http.MethodDelete, Path: "/api/site/roads/{id}",
		Summary: "Delete a road drawn in the editor that no route used", Tags: tags, Middlewares: huma.Middlewares{siteEditor},
	}, h.Delete)
	huma.Register(api, huma.Operation{
		OperationID: "site-road-points-list", Method: http.MethodGet, Path: "/api/site/road-points",
		Summary: "Manual STA points", Tags: tags, Middlewares: huma.Middlewares{anyUser},
	}, h.StaList)
	huma.Register(api, huma.Operation{
		OperationID: "site-road-points-create", Method: http.MethodPost, Path: "/api/site/road-points",
		Summary: "Add a manual STA on the nearest road", Tags: tags, DefaultStatus: http.StatusCreated,
		Middlewares: huma.Middlewares{siteEditor},
		Description: "JSON body: lon and lat (inside the site box), label (optional, 1 to 30 characters, default the road " +
			"chainage). The point sticks to the nearest active road within 30 m.",
	}, h.StaCreate)
	huma.Register(api, huma.Operation{
		OperationID: "site-road-points-update", Method: http.MethodPatch, Path: "/api/site/road-points/{id}",
		Summary: "Change a manual STA", Tags: tags, Middlewares: huma.Middlewares{siteEditor},
		Description: "JSON body with at least one of label (1 to 30 characters), isActive.",
	}, h.StaUpdate)
	huma.Register(api, huma.Operation{
		OperationID: "site-road-points-delete", Method: http.MethodDelete, Path: "/api/site/road-points/{id}",
		Summary: "Delete a manual STA", Tags: tags, Middlewares: huma.Middlewares{siteEditor},
	}, h.StaDelete)
}
