package overlay

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	// bodyReadTimeout is the time a 20 MB body may take (Huma's default is 5 s).
	bodyReadTimeout = 60 * time.Second

	overlaysPath = "/api/site/overlays"
	overlayPath  = overlaysPath + "/{id}"
	previewPath  = overlaysPath + "/preview"
	multipartMT  = "multipart/form-data"
)

// RegisterRoutes adds the five overlay routes (R:site/overlays). Each runs requireAccess('site_editor') first
// (overlay.controller.ts:19, :35, :46, :52, :58); preview and create then refuse a declared Content-Length over the
// limit before the body is read. The body limits are one byte over the old checks, so the old 413 answers, not Huma's.
// shortcut: a chunked body (no Content-Length) over the limit gets Huma's 413 (BAD_REQUEST); the old code read it and
// answered DXF_TOO_BIG (preview) or parsed it (create). Browsers always send the length.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"site-editor"}
	editor := auth.RequireAccess(store, access.KeySiteEditor)
	huma.Register(api, huma.Operation{
		OperationID: "site-overlays-list", Method: http.MethodGet, Path: overlaysPath, Tags: tags,
		Summary: "List the pit design overlays (without features)", Middlewares: huma.Middlewares{editor},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "site-overlays-create", Method: http.MethodPost, Path: overlaysPath, Tags: tags,
		Summary: "Save a previewed pit design", DefaultStatus: http.StatusCreated,
		Middlewares:  huma.Middlewares{editor, lengthGuard(MaxBytes)},
		MaxBodyBytes: MaxBytes + 1, BodyReadTimeout: bodyReadTimeout,
		Description: "JSON body { name (1 to 80), epsg (32650..32653, 32750..32753, default 32752), fileName (1 to 255), " +
			"data (the preview's FeatureCollection of LineString and Point features, properties { elev }) }. " +
			"The vertex count (100000) and the Indonesia box are checked again.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "site-overlays-preview", Method: http.MethodPost, Path: previewPath, Tags: tags,
		Summary:      "Preview a pit design DXF (writes nothing)",
		Middlewares:  huma.Middlewares{editor, lengthGuard(MaxBytes + multipartSlack)},
		MaxBodyBytes: MaxBytes + multipartSlack + 1, BodyReadTimeout: bodyReadTimeout,
		Description: "Multipart body with the field file (a text DXF up to 20 MB) and epsg (default 32752). " +
			"OUT_OF_REGION carries suggestedEpsg (a zone that puts the design inside the site, or null).",
		// No schema on the media type: Huma would validate the body as JSON; the handler reads the form itself.
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{multipartMT: {}}},
	}, h.Preview)
	// Huma marks a RawBody required and answers an empty body itself; the old controller answered "Pilih file DXF dulu."
	api.OpenAPI().Paths[previewPath].Post.RequestBody.Required = false
	huma.Register(api, huma.Operation{
		OperationID: "site-overlays-update", Method: http.MethodPatch, Path: overlayPath, Tags: tags,
		Summary: "Show or hide a pit design overlay", Middlewares: huma.Middlewares{editor},
		Description: "JSON body { isVisible: boolean }.",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "site-overlays-delete", Method: http.MethodDelete, Path: overlayPath, Tags: tags,
		Summary: "Delete a pit design overlay for good", Middlewares: huma.Middlewares{editor},
	}, h.Delete)
}
