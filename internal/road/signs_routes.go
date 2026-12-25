package road

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	// signUploadMaxBytes is the body limit of the preview (8 MiB). It is above the 5 MiB DXF rule on purpose: the old check
	// answers 413 DXF_TOO_BIG with its own text, where Huma's default limit would answer its own 413.
	// shortcut: a body over 8 MiB still gets Huma's 413 (as BAD_REQUEST), where the old controller read the whole file and
	// answered DXF_TOO_BIG; no CAD export of a site is that large. Upgrade by raising the limit.
	signUploadMaxBytes = 8 << 20
	// signUploadReadTimeout is the time the whole body may take (Huma's default is 5 s, too short for 5 MiB over a slow link).
	signUploadReadTimeout = 30 * time.Second

	signsPath       = "/api/site/road-signs"
	signPath        = signsPath + "/{id}"
	signPreviewPath = signsPath + "/import/preview"
	signImportPath  = signsPath + "/import"
	signMultipart   = "multipart/form-data"
)

// RegisterSignRoutes adds the five road sign routes (R:site/road-signs). Each runs requireAccess('site_editor') as route
// middleware before the id or the body is read (roads.controller.ts:78, :88, :97, :107, :112).
func RegisterSignRoutes(api huma.API, h *SignHandler, store *auth.Store) {
	tags := []string{"site-editor"}
	editor := huma.Middlewares{auth.RequireAccess(store, access.KeySiteEditor)}
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "road-signs-create", Method: http.MethodPost, Path: signsPath, Tags: tags,
		Summary: "Add a road sign", DefaultStatus: http.StatusCreated, Middlewares: editor,
		Description: "JSON body: lon and lat (inside the map of the active site, plus 0.01 degree), signType (speed_limit, uphill, downhill, " +
			"sharp_curve, intersection, stop, equipment_area, dust, no_overtaking or text), speedLimitKmh (integer 5 to 80, " +
			"required for speed_limit), label (1 to 40 characters, required for text), direction (forward, reverse or both, default both). " +
			"The sign sticks to the nearest active road within 30 m; a sign of the same type within 1 m is reused.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "road-signs-update", Method: http.MethodPatch, Path: signPath, Tags: tags,
		Summary: "Change a road sign", Middlewares: editor,
		Description: "JSON body with at least one of signType, speedLimitKmh (or null), label (or null), direction, isActive.",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "road-signs-delete", Method: http.MethodDelete, Path: signPath, Tags: tags,
		Summary: "Delete a road sign for good", Middlewares: editor,
	}, h.Delete)
	huma.Register(api, huma.Operation{
		OperationID: "road-signs-import-preview", Method: http.MethodPost, Path: signPreviewPath, Tags: tags,
		Summary: "Preview a DXF import (writes nothing)", Middlewares: editor,
		MaxBodyBytes: signUploadMaxBytes, BodyReadTimeout: signUploadReadTimeout,
		Description: "Multipart body with the field file (a text DXF up to 5 MB) and epsg (32750 default, 32749, 32650 or 32651).",
		// No schema on the media type: Huma would validate a body that has one as JSON and answer its own 4xx. The fields
		// are in the description; the handler reads the form itself.
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{signMultipart: {}}},
	}, h.Preview)
	// Huma marks every RawBody required and then answers an empty body with its own 400. The old controller read the
	// missing form and answered "Pilih file DXF dulu.", so the flag is cleared (the operation is shared with the handler).
	api.OpenAPI().Paths[signPreviewPath].Post.RequestBody.Required = false
	huma.Register(api, huma.Operation{
		OperationID: "road-signs-import", Method: http.MethodPost, Path: signImportPath, Tags: tags,
		Summary: "Save the rows of a DXF preview", DefaultStatus: http.StatusCreated, Middlewares: editor,
		Description: "JSON body { items: [1 to 500 of { kind (sign or sta), block (string or null), signType, speedLimitKmh, " +
			"label, lon, lat }] }. Every row is checked again; one wrong row rejects all of them.",
	}, h.Import)
}
