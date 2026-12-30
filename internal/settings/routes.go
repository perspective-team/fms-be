package settings

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/contract"
)

// RegisterRoutes adds GET and PUT /api/settings behind settings, the middleware of `requireAccess('settings')`
// (auth.RequireAccess with access.KeySettings): the session and the role are checked before the body is read.
// The fleet limit and the quick login switch are for the role developer only.
func RegisterRoutes(api huma.API, h *Handler, settings, developer func(huma.Context, func(huma.Context))) {
	tags := []string{"settings"}
	huma.Register(api, huma.Operation{
		OperationID: "settings-get", Method: http.MethodGet, Path: "/api/settings", Tags: tags,
		Summary: "Pengaturan: site.json defaults, what is stored and what applies", Middlewares: huma.Middlewares{settings},
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "settings-save", Method: http.MethodPut, Path: "/api/settings", Tags: tags,
		Summary: "Save the rule and target overrides; the worker loads them without a restart", Middlewares: huma.Middlewares{settings},
	}, h.Save)
	dev := huma.Middlewares{developer}
	huma.Register(api, huma.Operation{
		OperationID: "settings-fleet-limit-get", Method: http.MethodGet, Path: "/api/settings/fleet-limit", Tags: tags,
		Summary: "The most haulers one fleet of this site may have (developer only)", Middlewares: dev,
	}, contract.Pending[struct{}, FleetLimitOutput])
	huma.Register(api, huma.Operation{
		OperationID: "settings-fleet-limit-save", Method: http.MethodPut, Path: "/api/settings/fleet-limit", Tags: tags,
		Summary: "Set the most haulers one fleet may have (developer only)", Middlewares: dev,
	}, contract.Pending[FleetLimitInput, FleetLimitOutput])
	huma.Register(api, huma.Operation{
		OperationID: "settings-quick-login-get", Method: http.MethodGet, Path: "/api/settings/quick-login", Tags: tags,
		Summary: "The quick login switch of the demo accounts, for every site (developer only)", Middlewares: dev,
	}, contract.Pending[struct{}, QuickLoginOutput])
	huma.Register(api, huma.Operation{
		OperationID: "settings-quick-login-save", Method: http.MethodPut, Path: "/api/settings/quick-login", Tags: tags,
		Summary: "Switch the quick login on or off; off also blocks the demo accounts (developer only)", Middlewares: dev,
	}, contract.Pending[QuickLoginInput, QuickLoginOutput])
}
