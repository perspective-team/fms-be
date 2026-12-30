package useradmin

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/contract"
)

// RegisterRoutes adds the account routes (old users.controller.ts). login is the middleware of `requireAccount()`: a
// session of an active account that does not have to change its password. What the caller may do is decided per action
// in the service.
func RegisterRoutes(api huma.API, login func(huma.Context, func(huma.Context))) {
	tags := []string{"users"}
	mw := huma.Middlewares{login}
	huma.Register(api, huma.Operation{
		OperationID: "users-list", Method: http.MethodGet, Path: "/api/users", Tags: tags, Middlewares: mw,
		Summary: "Accounts the caller may see, with the sites and roles that can be given",
	}, contract.Pending[struct{}, UsersOutput])
	huma.Register(api, huma.Operation{
		OperationID: "users-create", Method: http.MethodPost, Path: "/api/users", Tags: tags, Middlewares: mw,
		Summary: "Add an account; the answer holds its temporary password once", DefaultStatus: http.StatusCreated,
	}, contract.Pending[UserCreateInput, UserPasswordOutput])
	huma.Register(api, huma.Operation{
		OperationID: "users-grant", Method: http.MethodPut, Path: "/api/users/{id}/sites/{siteId}", Tags: tags, Middlewares: mw,
		Summary: "Set the role or the access of an account on one site",
	}, contract.Pending[UserGrantInput, UserChangedOutput])
	huma.Register(api, huma.Operation{
		OperationID: "users-status", Method: http.MethodPut, Path: "/api/users/{id}/status", Tags: tags, Middlewares: mw,
		Summary: "Switch an account on or off",
	}, contract.Pending[UserStatusInput, UserChangedOutput])
	huma.Register(api, huma.Operation{
		OperationID: "users-global-role", Method: http.MethodPut, Path: "/api/users/{id}/global-role", Tags: tags, Middlewares: mw,
		Summary: "Give or take the role that opens every site",
	}, contract.Pending[UserGlobalRoleInput, UserChangedOutput])
	huma.Register(api, huma.Operation{
		OperationID: "users-password", Method: http.MethodPost, Path: "/api/users/{id}/password", Tags: tags, Middlewares: mw,
		Summary: "Reset the password; every session of the account ends",
	}, contract.Pending[UserIDInput, UserPasswordOutput])
}
