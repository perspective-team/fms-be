package accessadmin

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the three access routes. Each needs the access key `access` (M:access/access.controller.ts:7, :12,
// :17: requireAccess('access') first, then the body), so 401 comes first, then 403, both before the body is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"access"}
	mw := huma.Middlewares{auth.RequireAccess(store, access.KeyAccess)}
	huma.Register(api, huma.Operation{
		OperationID: "access-get", Method: http.MethodGet, Path: "/api/access", Tags: tags,
		Summary: "Access of every role, the menu catalog and the version of the last change", Middlewares: mw,
	}, h.Get)
	huma.Register(api, huma.Operation{
		OperationID: "access-save", Method: http.MethodPut, Path: "/api/access", Tags: tags,
		Summary: "Save the access of the roles sent, with a version check", Middlewares: mw,
	}, h.Save)
	huma.Register(api, huma.Operation{
		OperationID: "access-history", Method: http.MethodGet, Path: "/api/access/history", Tags: tags,
		Summary: "The last 20 access changes, newest first", Middlewares: mw,
	}, h.History)
}
