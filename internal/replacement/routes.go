package replacement

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds R:dispatch/replacements, R:dispatch/replace and R:dispatch/replace/return. All three are behind
// `requireAccess('dispatch')` (replacements.controller.ts:9, :18, :23), as middleware so it runs before the input is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	guard := huma.Middlewares{auth.RequireAccess(store, access.KeyDispatch)}
	tags := []string{"dispatch"}
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-replacements", Method: http.MethodGet, Path: "/api/dispatch/replacements", Tags: tags,
		Summary: "Cari pengganti: candidates for a truck or excavator in breakdown", Middlewares: guard,
	}, h.Replacements)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-replace", Method: http.MethodPost, Path: "/api/dispatch/replace", Tags: tags,
		Summary: "Replace a truck or excavator in breakdown with a candidate", Middlewares: guard,
	}, h.Replace)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-replace-return", Method: http.MethodPost, Path: "/api/dispatch/replace/return", Tags: tags,
		Summary: "Give the excavator back to its fleet after the repair", Middlewares: guard,
	}, h.Return)
}
