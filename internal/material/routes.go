package material

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the four material routes. anyUser is the middleware of GET (requireAccess() with no key: any
// logged-in user); master is the one of the writes (requireAccess('master')). Both run before the input is read.
func RegisterRoutes(api huma.API, h *Handler, anyUser, master func(huma.Context, func(huma.Context))) {
	tags := []string{"materials"}
	huma.Register(api, huma.Operation{
		OperationID: "materials-list", Method: http.MethodGet, Path: "/api/materials",
		Summary: "Materials with payload per truck model and usage", Tags: tags, Middlewares: huma.Middlewares{anyUser},
	}, h.List)
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "materials-create", Method: http.MethodPost, Path: "/api/materials",
		Summary: "Add a material", Tags: tags, DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{master},
		Description: "JSON body: code (2 to 10 characters, A-Z 0-9 _, starts with a letter; trimmed, upper case), name (2 to 60), " +
			"kind (waste or product), unit (BCM or TON for waste, TON or WMT for product), densityTPerBcm (optional, > 0 and <= 10, or null), " +
			"color (chart-1 to chart-6), sort (integer 0 to 999), isActive (optional, default true), " +
			"payloads (optional list of { modelId, payload > 0 and <= 500 }, a model once).",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "materials-update", Method: http.MethodPatch, Path: "/api/materials/{code}",
		Summary: "Change a material (and its payload table)", Tags: tags, Middlewares: huma.Middlewares{master},
		Description: "JSON body with at least one of name, kind, unit, densityTPerBcm, color, sort, isActive, payloads (same rules " +
			"as create); a payloads list replaces the whole table of the material.",
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "materials-delete", Method: http.MethodDelete, Path: "/api/materials/{code}",
		Summary: "Delete a material that is not used anywhere", Tags: tags, Middlewares: huma.Middlewares{master},
	}, h.Delete)
}
