package haulplan

import (
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	// uploadMaxBytes is above the 2 MiB file rule on purpose: the old check answers 413 HAUL_PLAN_TOO_BIG itself.
	uploadMaxBytes = 8 << 20
	uploadTimeout  = 30 * time.Second
	plansPath      = "/api/haul-plans"
	previewPath    = "/api/haul-plans/preview"
)

// RegisterRoutes adds the haul plan routes: read with `settings` or `performance`, write with `settings`.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"haul-plans"}
	write := huma.Middlewares{auth.RequireAccess(store, access.KeySettings)}
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-list", Method: http.MethodGet, Path: plansPath, Tags: tags,
		Summary:     "Monthly hauling plans per group",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeySettings, access.KeyPerformance)},
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-preview", Method: http.MethodPost, Path: previewPath, Tags: tags, Middlewares: write,
		Summary:      "Check an Excel file of plans (writes nothing)",
		MaxBodyBytes: uploadMaxBytes, BodyReadTimeout: uploadTimeout,
		Description: "Multipart body with the fields file (an .xlsx up to 2 MB) and group (internal or external).",
		// No schema on the media type: Huma would validate the body and answer its own 4xx; the handler reads the form.
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{"multipart/form-data": {}}},
	}, h.Preview)
	api.OpenAPI().Paths[previewPath].Post.RequestBody.Required = false // a missing file has its own text
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-save", Method: http.MethodPost, Path: plansPath, Tags: tags, Middlewares: write,
		Summary: "Save the plans of one group; a stored month is replaced",
	}, h.Save)
	// Only documented here: the handler parses the raw body with the texts of the old schema, Huma must not validate it.
	api.OpenAPI().Paths[plansPath].Post.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
		"application/json": {Schema: api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[HaulPlanSaveBody](), true, "")},
	}}
}
