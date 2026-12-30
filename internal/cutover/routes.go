package cutover

import (
	"net/http"
	"reflect"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the cutover routes, all behind the access key `cutover`; reopen also asks for an admin role.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"cutover"}
	mw := huma.Middlewares{auth.RequireAccess(store, access.KeyCutover)}
	huma.Register(api, huma.Operation{
		OperationID: "cutover-shifts", Method: http.MethodGet, Path: "/api/cutover/shifts", Tags: tags, Middlewares: mw,
		Summary: "The shifts of the last 31 days and who closed them",
	}, h.Shifts)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-overview", Method: http.MethodGet, Path: "/api/cutover", Tags: tags, Middlewares: mw,
		Summary: "Units, trips, sessions and corrections of one shift",
	}, h.Overview)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-states", Method: http.MethodGet, Path: "/api/cutover/states", Tags: tags, Middlewares: mw,
		Summary: "Status intervals of one unit in a shift",
	}, h.States)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-trips", Method: http.MethodGet, Path: "/api/cutover/trips", Tags: tags, Middlewares: mw,
		Summary: "Trips of one unit in a shift",
	}, h.Trips)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-correct", Method: http.MethodPost, Path: "/api/cutover/corrections", Tags: tags, Middlewares: mw,
		Summary: "Correct one trip, fuel total, HM or status range; refused once the shift is closed",
	}, h.Correct)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-close", Method: http.MethodPost, Path: "/api/cutover/close", Tags: tags, Middlewares: mw,
		Summary: "Close a shift that is over",
	}, h.Close)
	huma.Register(api, huma.Operation{
		OperationID: "cutover-reopen", Method: http.MethodPost, Path: "/api/cutover/reopen", Tags: tags, Middlewares: mw,
		Summary: "Open a closed shift again (roles admin, central_admin, developer)",
	}, h.Reopen)
	jsonBody(api, "/api/cutover/corrections", reflect.TypeFor[CutoverCorrectionBody]())
	jsonBody(api, "/api/cutover/close", reflect.TypeFor[CutoverShiftBody]())
	jsonBody(api, "/api/cutover/reopen", reflect.TypeFor[CutoverReopenBody]())
}

// jsonBody documents the JSON body of a POST that is read raw. It runs after Register, else Huma would check the body.
func jsonBody(api huma.API, path string, t reflect.Type) {
	rb := api.OpenAPI().Paths[path].Post.RequestBody
	rb.Required = true
	rb.Content = map[string]*huma.MediaType{"application/json": {Schema: api.OpenAPI().Components.Schemas.Schema(t, true, "")}}
}
