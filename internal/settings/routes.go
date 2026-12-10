package settings

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds GET and PUT /api/settings behind settings, the middleware of `requireAccess('settings')`
// (auth.RequireAccess with access.KeySettings): the session and the role are checked before the body is read.
func RegisterRoutes(api huma.API, h *Handler, settings func(huma.Context, func(huma.Context))) {
	tags := []string{"settings"}
	huma.Register(api, huma.Operation{
		OperationID: "settings-get", Method: http.MethodGet, Path: "/api/settings", Tags: tags,
		Summary: "Pengaturan: site.json defaults, what is stored and what applies", Middlewares: huma.Middlewares{settings},
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "settings-save", Method: http.MethodPut, Path: "/api/settings", Tags: tags,
		Summary: "Save the rule and target overrides and the display zone; the worker loads them without a restart", Middlewares: huma.Middlewares{settings},
	}, h.Save)
}
