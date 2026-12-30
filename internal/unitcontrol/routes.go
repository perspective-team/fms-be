package unitcontrol

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/contract"
)

// RegisterRoutes adds the three unit control routes: status and operator need `dispatch`, HM needs `cutover`.
func RegisterRoutes(api huma.API, store *auth.Store) {
	tags := []string{"units"}
	dispatch := huma.Middlewares{auth.RequireAccess(store, access.KeyDispatch)}
	huma.Register(api, huma.Operation{
		OperationID: "units-set-status", Method: http.MethodPost, Path: "/api/units/{id}/status", Tags: tags, Middlewares: dispatch,
		Summary: "Set the unit status from the control room",
	}, contract.Pending[UnitStatusInput, UnitStatusOutput])
	huma.Register(api, huma.Operation{
		OperationID: "units-set-operator", Method: http.MethodPost, Path: "/api/units/{id}/operator", Tags: tags, Middlewares: dispatch,
		Summary: "Choose the operator of a unit",
	}, contract.Pending[OperatorInput, UnitOperatorOutput])
	huma.Register(api, huma.Operation{
		OperationID: "units-set-hm", Method: http.MethodPost, Path: "/api/units/{id}/hm", Tags: tags,
		Summary:     "Correct the HM of a unit; the difference is added to every later reading",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, access.KeyCutover)},
	}, contract.Pending[HMInput, UnitHMOutput])
}
