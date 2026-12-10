package activity

import (
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// RegisterRoutes adds GET /api/activity. It needs the access key `activity` (M:activity/activity.controller.ts:34:
// requireAccess('activity') before the query is read): 401 first, then 403. The key is locked to the developer role,
// so an admin gets 403 too.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	registry := api.OpenAPI().Components.Schemas
	huma.Register(api, huma.Operation{
		OperationID: "activity-list", Method: http.MethodGet, Path: "/api/activity", Tags: []string{"activity"},
		Summary:     "Timeline of logins, failed logins, data changes and tablet logins, as JSON or (format=xlsx) Excel",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyActivity)},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "`{ data }` with the timeline, or the Excel file when `format=xlsx`.",
				Content: map[string]*huma.MediaType{
					"application/json": {Schema: huma.SchemaFromType(registry, reflect.TypeFor[ActivityOutputBody]())},
					xlsx.ContentType:   {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}},
				},
			},
		},
	}, h.List)
}
