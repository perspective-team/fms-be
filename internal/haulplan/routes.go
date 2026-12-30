package haulplan

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/contract"
)

const (
	// uploadMaxBytes is above the 2 MiB file rule on purpose: the old check answers 413 HAUL_PLAN_TOO_BIG itself.
	uploadMaxBytes = 8 << 20
	uploadTimeout  = 30 * time.Second
	previewPath    = "/api/haul-plans/preview"
)

// RegisterRoutes adds the haul plan routes: read with `settings` or `performance`, write with `settings`.
func RegisterRoutes(api huma.API, store *auth.Store) {
	tags := []string{"haul-plans"}
	write := huma.Middlewares{auth.RequireAccess(store, access.KeySettings)}
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-list", Method: http.MethodGet, Path: "/api/haul-plans", Tags: tags,
		Summary:     "Monthly hauling plans per group",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeySettings, access.KeyPerformance)},
	}, contract.Pending[struct{}, HaulPlansOutput])
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-preview", Method: http.MethodPost, Path: previewPath, Tags: tags, Middlewares: write,
		Summary:      "Check an Excel file of plans (writes nothing)",
		MaxBodyBytes: uploadMaxBytes, BodyReadTimeout: uploadTimeout,
		Description: "Multipart body with the fields file (an .xlsx up to 2 MB) and group (internal or external).",
		// No schema on the media type: Huma would validate the body and answer its own 4xx; the handler reads the form.
		RequestBody: &huma.RequestBody{Content: map[string]*huma.MediaType{"multipart/form-data": {}}},
	}, contract.Pending[PreviewInput, HaulPlanPreviewOutput])
	api.OpenAPI().Paths[previewPath].Post.RequestBody.Required = false // a missing file has its own text
	huma.Register(api, huma.Operation{
		OperationID: "haul-plans-save", Method: http.MethodPost, Path: "/api/haul-plans", Tags: tags, Middlewares: write,
		Summary: "Save the plans of one group; a stored month is replaced",
	}, contract.Pending[SaveInput, HaulPlanSavedOutput])
}
