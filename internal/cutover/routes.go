package cutover

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/contract"
)

// RegisterRoutes adds the cutover routes, all behind the access key `cutover`; reopen also asks for an admin role.
func RegisterRoutes(api huma.API, store *auth.Store) {
	tags := []string{"cutover"}
	mw := huma.Middlewares{auth.RequireAccess(store, access.KeyCutover)}
	huma.Register(api, huma.Operation{
		OperationID: "cutover-shifts", Method: http.MethodGet, Path: "/api/cutover/shifts", Tags: tags, Middlewares: mw,
		Summary: "The shifts of the last 31 days and who closed them",
	}, contract.Pending[struct{}, CutoverShiftsOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-overview", Method: http.MethodGet, Path: "/api/cutover", Tags: tags, Middlewares: mw,
		Summary: "Units, trips, sessions and corrections of one shift",
	}, contract.Pending[ShiftInput, CutoverOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-states", Method: http.MethodGet, Path: "/api/cutover/states", Tags: tags, Middlewares: mw,
		Summary: "Status intervals of one unit in a shift",
	}, contract.Pending[UnitShiftInput, CutoverStatesOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-trips", Method: http.MethodGet, Path: "/api/cutover/trips", Tags: tags, Middlewares: mw,
		Summary: "Trips of one unit in a shift",
	}, contract.Pending[UnitShiftInput, CutoverTripsOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-correct", Method: http.MethodPost, Path: "/api/cutover/corrections", Tags: tags, Middlewares: mw,
		Summary: "Correct one trip, fuel total, HM or status range; refused once the shift is closed",
	}, contract.Pending[CorrectionInput, CutoverCorrectedOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-close", Method: http.MethodPost, Path: "/api/cutover/close", Tags: tags, Middlewares: mw,
		Summary: "Close a shift that is over",
	}, contract.Pending[CloseInput, CutoverClosedOutput])
	huma.Register(api, huma.Operation{
		OperationID: "cutover-reopen", Method: http.MethodPost, Path: "/api/cutover/reopen", Tags: tags, Middlewares: mw,
		Summary: "Open a closed shift again (roles admin, central_admin, developer)",
	}, contract.Pending[ReopenInput, CutoverClosedOutput])
}
