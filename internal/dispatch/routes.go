package dispatch

import (
	"io"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// RegisterRoutes adds the control-room dispatch routes (R:dispatch/**, R:fleets/[id]/[action]). Every route but the
// unit assign read is behind `requireAccess('dispatch')` (dispatch.controller.ts), as middleware so it runs before the
// input is read.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	guard := huma.Middlewares{auth.RequireAccess(store, access.KeyDispatch)}
	tags := []string{"dispatch"}
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-board", Method: http.MethodGet, Path: "/api/dispatch/board", Tags: tags,
		Summary: "The Dispatch board: fleets, trucks, recent orders and open suggestions", Middlewares: guard,
	}, h.Board)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-orders-list", Method: http.MethodGet, Path: "/api/dispatch/orders", Tags: tags,
		Summary: "Same answer as the board (the old route gave GET orders the board controller)", Middlewares: guard,
	}, h.Board)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-order-create", Method: http.MethodPost, Path: "/api/dispatch/orders", Tags: tags,
		Summary: "Give a unit an order", DefaultStatus: http.StatusCreated, Middlewares: guard,
	}, h.CreateOrder)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-order-cancel", Method: http.MethodPost, Path: "/api/dispatch/orders/{id}/cancel", Tags: tags,
		Summary: "Cancel a Next to dump or Next to load order that has not applied yet", Middlewares: guard,
	}, h.CancelOrder)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-unit-assign", Method: http.MethodGet, Path: "/api/dispatch/assign/{unitId}", Tags: tags,
		Summary: "A dump truck's assignment and the choices of the Assign dialog",
		// `requireAccess()` without a key (dispatch.controller.ts unitAssignController): any signed-in user
		Middlewares: huma.Middlewares{auth.RequireAccess(store)},
	}, h.UnitAssign)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-preview", Method: http.MethodGet, Path: "/api/dispatch/preview", Tags: tags,
		Summary: "Estimated effect of moving a truck to another fleet", Middlewares: guard,
	}, h.Preview)
	huma.Register(api, huma.Operation{
		OperationID: "dispatch-suggestion-decide", Method: http.MethodPost, Path: "/api/dispatch/suggestions/{id}/{decision}",
		Tags: tags, Summary: "Approve or reject a rebalance suggestion (decision: approve or reject)", Middlewares: guard,
	}, h.Decide)
	huma.Register(api, huma.Operation{
		OperationID: "fleet-action", Method: http.MethodPost, Path: "/api/fleets/{id}/{action}", Tags: []string{"fleets"},
		Summary:     "Activate or deactivate a fleet",
		Description: "action is activate or deactivate. The body of activate is optional: {\"unitIds\": [up to 12 unit codes]} gives each truck an assign_fleet order; a body that does not fit is ignored.",
		Middlewares: huma.Middlewares{actionGuard(store)},
	}, h.FleetAction)
}

// maxActivateBody is how much of an `activate` body is read (1 MiB, Huma's own default for a JSON body).
const maxActivateBody = 1 << 20

// actionGuard is the route file of `fleets/[id]/[action]`: the action name is checked (404) before the controller runs
// requireAccess, so an unknown action answers 404 even without a session; then the access check.
func actionGuard(store *auth.Store) func(huma.Context, func(huma.Context)) {
	requireDispatch := auth.RequireAccess(store, access.KeyDispatch)
	return func(ctx huma.Context, next func(huma.Context)) {
		if a := ctx.Param("action"); a != actionActivate && a != actionDeactivate {
			e := apperr.NotFound(ctx.Context(), i18n.Tr(ctx.Context(), "Aksi fleet"))
			b, _ := e.MarshalJSON() // only strings, cannot fail; not json.Marshal, which would HTML-escape again
			ctx.SetHeader("Content-Type", "application/json")
			ctx.SetStatus(e.GetStatus())
			_, _ = ctx.BodyWriter().Write(b)
			return
		}
		requireDispatch(ctx, func(c huma.Context) {
			if c.Param("action") == actionActivate {
				// shortcut: a body over maxActivateBody reads as cut off, so it is not valid JSON and gives no trucks, which is
				// what zod made of the old body (over 12 codes); no upgrade needed
				raw, _ := io.ReadAll(io.LimitReader(c.BodyReader(), maxActivateBody))
				c = huma.WithValue(c, activateBodyKey{}, raw)
			}
			next(c)
		})
	}
}
