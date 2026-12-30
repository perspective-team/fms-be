package sitemap

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/contract"
)

const (
	basemapsPath = "/api/site/basemaps"
	tagSiteMap   = "site-map"
	// partReadTimeout is the time one part body may take (8 MiB at ~1 Mbit/s).
	partReadTimeout = 60 * time.Second
)

// RegisterRoutes adds the base map routes (R:site/basemaps/**) behind `site_editor`, GET /api/site/map behind any login
// and GET /api/tablet/map behind the tablet session. The checks run before the id, the part number and the body are read
// (401, then 403, then 400), like the old controllers. The tile route is RegisterTileRoute.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store, requireTablet func(huma.Context, func(huma.Context))) {
	tags := []string{tagSiteMap}
	editor := auth.RequireAccess(store, access.KeySiteEditor)
	huma.Register(api, huma.Operation{
		OperationID: "site-basemaps-list", Method: http.MethodGet, Path: basemapsPath, Tags: tags,
		Summary:     "Base map versions, newest first (a ready map whose tile file is gone is marked failed)",
		Middlewares: huma.Middlewares{editor},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "site-basemaps-create", Method: http.MethodPost, Path: basemapsPath, Tags: tags,
		Summary: "Start a base map upload", DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{editor},
		Description: "JSON body: name (1 to 80), fileName (1 to 255), bytes (whole number, up to 1 GiB), kind (pdf or tiff, " +
			"optional: else from the file name). The answer says how many 8 MiB parts to send.",
	}, h.Create)
	// Huma marks a RawBody required and answers an empty body itself; the old parseJson said "not valid JSON".
	api.OpenAPI().Paths[basemapsPath].Post.RequestBody.Required = false
	partPath := basemapsPath + "/{id}/parts/{n}"
	huma.Register(api, huma.Operation{
		OperationID: "site-basemaps-part", Method: http.MethodPut, Path: partPath, Tags: tags,
		Summary:     "Send part n of an upload (raw bytes, at most 8 MiB; a resend replaces it)",
		Middlewares: huma.Middlewares{editor, checkPart},
		// shortcut: a body over 8 MiB without Content-Length gets Huma's 413 where the old service answered PART_TOO_BIG;
		// browsers always send the length of a Blob.
		MaxBodyBytes: PartSize + 1,
		// Huma's default 5 s is 408 for 8 MiB below ~13 Mbit/s (site WiFi, 4G); the old route had no limit.
		BodyReadTimeout: partReadTimeout,
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{
			"application/octet-stream": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
		}},
	}, h.PutPart)
	api.OpenAPI().Paths[partPath].Put.RequestBody.Required = false // an empty part 1 is FILE_TYPE, a later one is stored
	byID := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: basemapsPath + path, Tags: tags, Summary: summary,
			Middlewares: huma.Middlewares{editor, checkID},
		}
	}
	huma.Register(api, byID("site-basemaps-complete", http.MethodPost, "/{id}/complete", "Finish an upload and queue the conversion"), h.Complete)
	huma.Register(api, byID("site-basemaps-activate", http.MethodPost, "/{id}/activate", "Use this base map on every map screen"), h.Activate)
	huma.Register(api, byID("site-basemaps-deactivate", http.MethodPost, "/{id}/deactivate", "Back to the built-in map"), h.Deactivate)
	huma.Register(api, byID("site-basemaps-delete", http.MethodDelete, "/{id}", "Delete a base map that is not active or converting"), h.Delete)
	huma.Register(api, huma.Operation{
		OperationID: "site-map", Method: http.MethodGet, Path: "/api/site/map", Tags: tags,
		Summary:     "The active base map and the visible design overlays (any login)",
		Middlewares: huma.Middlewares{auth.RequireAccess(store)},
	}, h.SiteMap)
	huma.Register(api, huma.Operation{
		OperationID: "site-preview", Method: http.MethodGet, Path: "/api/site/preview", Tags: tags,
		Summary:     "Roads and work areas of the site as small SVG paths (any login; cached 5 minutes)",
		Middlewares: huma.Middlewares{auth.RequireAccess(store)},
	}, contract.Pending[struct{}, SitePreviewOutput])
	huma.Register(api, huma.Operation{
		OperationID: "tablet-map", Method: http.MethodGet, Path: "/api/tablet/map", Tags: []string{"tablet"},
		Summary:     "The active base map and the visible design overlays for the tablet",
		Middlewares: huma.Middlewares{requireTablet},
	}, h.SiteMap)
}

// RegisterTileRoute adds GET /api/map/tiles/{id}/{z}/{x}/{y}. Register it above sitestate.Middleware: the old route ran
// without handle() (hot path, no shift or time zone sync).
func RegisterTileRoute(api huma.API, h *TileHandler, store *auth.Store) {
	huma.Register(api, huma.Operation{
		OperationID: "map-tile", Method: http.MethodGet, Path: "/api/map/tiles/{id}/{z}/{x}/{y}", Tags: []string{tagSiteMap},
		Summary:     "One WebP tile of a base map (control room login of the site, or its tablet cookie; else 404; empty 404 and 204 without a tile)",
		Middlewares: huma.Middlewares{auth.RequireMapSession(store)},
		Responses: map[string]*huma.Response{"200": {Description: "WebP tile", Content: map[string]*huma.MediaType{
			"image/webp": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
		}}},
	}, h.Tile)
}
