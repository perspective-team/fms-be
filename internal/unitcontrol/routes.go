package unitcontrol

import (
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the three unit control routes: status and operator need `dispatch`, HM needs `cutover`.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"units"}
	dispatch := huma.Middlewares{auth.RequireAccess(store, access.KeyDispatch)}
	huma.Register(api, huma.Operation{
		OperationID: "units-set-status", Method: http.MethodPost, Path: "/api/units/{id}/status", Tags: tags, Middlewares: dispatch,
		Summary: "Set the unit status from the control room",
	}, h.SetStatus)
	huma.Register(api, huma.Operation{
		OperationID: "units-set-operator", Method: http.MethodPost, Path: "/api/units/{id}/operator", Tags: tags, Middlewares: dispatch,
		Summary: "Choose the operator of a unit",
	}, h.SetOperator)
	huma.Register(api, huma.Operation{
		OperationID: "units-set-hm", Method: http.MethodPost, Path: "/api/units/{id}/hm", Tags: tags,
		Summary:     "Correct the HM of a unit; the difference is added to every later reading",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyCutover)},
	}, h.SetHM)
	jsonBody(api, "/api/units/{id}/status", reflect.TypeFor[UnitStatusSetBody]())
	jsonBody(api, "/api/units/{id}/operator", reflect.TypeFor[UnitOperatorSetBody]())
	jsonBody(api, "/api/units/{id}/hm", reflect.TypeFor[UnitHMSetBody]())
}

// jsonBody documents the JSON body of a POST that is read raw. It runs after Register, else Huma would check the body.
func jsonBody(api huma.API, path string, t reflect.Type) {
	rb := api.OpenAPI().Paths[path].Post.RequestBody
	rb.Required = true
	rb.Content = map[string]*huma.MediaType{"application/json": {Schema: api.OpenAPI().Components.Schemas.Schema(t, true, "")}}
}
