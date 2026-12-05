package road

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds GET /api/tablet/roads behind the tablet session middleware (auth.RequireTablet).
func RegisterRoutes(api huma.API, h *Handler, tablet func(huma.Context, func(huma.Context))) {
	huma.Register(api, huma.Operation{
		OperationID: "tablet-roads",
		Method:      http.MethodGet,
		Path:        "/api/tablet/roads",
		Summary:     "Road segments and signs for the tablet map",
		Tags:        []string{"tablet"},
		Middlewares: huma.Middlewares{tablet},
	}, h.Tablet)
}
