package auth

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterRoutes adds the control room auth routes (A:app/api/auth/*). Login and logout need no session; me and
// password need one, whatever the state of the password.
func RegisterRoutes(api huma.API, h *Handler) {
	tags := []string{"auth"}
	huma.Register(api, huma.Operation{
		OperationID: "auth-login", Method: http.MethodPost, Path: "/api/auth/login", Tags: tags,
		Summary: "Control room login: sets the fms_session cookie",
	}, h.Login)
	huma.Register(api, huma.Operation{
		OperationID: "auth-logout", Method: http.MethodPost, Path: "/api/auth/logout", Tags: tags,
		Summary: "Control room logout: revokes the session and deletes the cookie",
	}, h.Logout)
	huma.Register(api, huma.Operation{
		OperationID: "auth-me", Method: http.MethodGet, Path: "/api/auth/me", Tags: tags,
		Summary: "The logged-in account and the sites it may open", Middlewares: huma.Middlewares{requireAccount(h.core)},
	}, h.Me)
	huma.Register(api, huma.Operation{
		OperationID: "auth-password", Method: http.MethodPost, Path: "/api/auth/password", Tags: tags,
		Summary:     "Change the own password; also the only thing an account with a temporary password may do",
		Middlewares: huma.Middlewares{requireAccount(h.core)},
	}, h.Password)
}
