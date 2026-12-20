package trail

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds GET /api/site/trail. It needs the `site_editor` key (`requireAccess('site_editor')`, :16 of
// M:site/site.controller.ts), checked before the query is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	huma.Register(api, huma.Operation{
		OperationID: "site-trail", Method: http.MethodGet, Path: "/api/site/trail", Tags: []string{"site"},
		Summary:     "Where the haulers drove in the last 1, 8, 24, 72 or 168 hours, as grid segments with the passes and units, snapped to the roads",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeySiteEditor)},
	}, h.Get)
}
