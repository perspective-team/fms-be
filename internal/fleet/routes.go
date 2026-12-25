package fleet

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the six Setting fleet routes and the three Excel import routes. anyUser is the middleware of GET /api/fleets (fleetsController of
// site.controller.ts:7, requireAccess() with no key: any logged-in user); dispatchOnly is the one of the others
// (requireAccess('dispatch') at fleets.controller.ts:49, :57, :62, :67 and :73). Both run before the input is read: a
// wrong role gets 403 even with a bad body.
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
		Description: "JSON body: loaderUnitId, materialCode, dumpGeofenceId, truckIds (optional, up to 60, default none), " +
			"fleetId (optional: an existing fleet keeps its stored routes when nothing changed).",
	}, h.Preview)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-create", Method: http.MethodPost, Path: "/api/fleets", Tags: tags,
		Summary: "Add a fleet", DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{dispatchOnly},
		Description: "JSON body: name (3 to 60 characters, trimmed), loaderUnitId, materialCode, dumpGeofenceId, " +
			"truckIds (optional, up to 60), isActive (optional, default true). Saves the fleet with its haul and return routes " +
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
	registerImportRoutes(api, h, dispatchOnly)
}

const (
	// importUploadMaxBytes is the body limit of the import preview (8 MiB). It is above the 2 MiB file rule on purpose:
	// the old check answers 413 FLEET_IMPORT_TOO_BIG with its own text, where Huma's default limit would answer its own.
	// shortcut: a body over 8 MiB still gets Huma's 413; no fleet sheet is that large. Upgrade by raising the limit.
	importUploadMaxBytes = 8 << 20
	// importUploadReadTimeout is the time the whole body may take (Huma's default is 5 s).
	importUploadReadTimeout = 30 * time.Second
	importPreviewPath       = "/api/fleets/import/preview"
)

// registerImportRoutes adds the three Excel import routes, each requireAccess('dispatch') (fleets.controller.ts:20, :32,
// :43) before the form or the body is read.
func registerImportRoutes(api huma.API, h *Handler, dispatchOnly func(huma.Context, func(huma.Context))) {
	tags := []string{"fleets"}
	huma.Register(api, huma.Operation{
		OperationID: "fleets-import-template", Method: http.MethodGet, Path: "/api/fleets/import/template", Tags: tags,
		Summary: "Excel template of the fleet import, with the codes of this site", Middlewares: huma.Middlewares{dispatchOnly},
	}, h.ImportTemplate)
	huma.Register(api, huma.Operation{
		OperationID: "fleets-import-preview", Method: http.MethodPost, Path: importPreviewPath, Tags: tags,
		Summary: "Check an Excel file of fleets (writes nothing)", Middlewares: huma.Middlewares{dispatchOnly},
		MaxBodyBytes: importUploadMaxBytes, BodyReadTimeout: importUploadReadTimeout,
		Description: "Multipart body with the field file: an .xlsx up to 2 MB, sheet Fleet (or the first sheet), at most 50 rows.",
		// No schema on the media type: Huma would validate the body and answer its own 4xx; the handler reads the form.
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{"multipart/form-data": {}}},
	}, h.ImportPreview)
	// Huma marks every RawBody required and answers an empty body itself; the old controller answered "Pilih file Excel
	// dulu.", so the flag is cleared.
	api.OpenAPI().Paths[importPreviewPath].Post.RequestBody.Required = false
	huma.Register(api, huma.Operation{
		OperationID: "fleets-import", Method: http.MethodPost, Path: "/api/fleets/import", Tags: tags,
		Summary: "Save the new rows of an import preview", DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{dispatchOnly},
		Description: "JSON body { items: [1 to 50 of { name, loaderUnitId, materialCode, dumpGeofenceId, truckIds, isActive, n }] }, " +
			"n the Excel row number. Every row is checked again; one wrong row rejects all. A fleet name that exists is skipped.",
	}, h.Import)
}
