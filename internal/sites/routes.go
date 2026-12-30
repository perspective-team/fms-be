package sites

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the two global site routes. login is the middleware of `requireAccountSites()`.
func RegisterRoutes(api huma.API, h *Handler, login func(huma.Context, func(huma.Context))) {
	tags := []string{"sites"}
	mw := huma.Middlewares{login}
	huma.Register(api, huma.Operation{
		OperationID: "sites-list", Method: http.MethodGet, Path: "/api/sites", Tags: tags, Middlewares: mw,
		Summary: "One card per site the account may open",
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "sites-tv", Method: http.MethodGet, Path: "/api/sites/tv", Tags: tags, Middlewares: mw,
		Summary: "The Sites overview wall: the cards with map, hourly production and alerts",
	}, h.TV)
}
