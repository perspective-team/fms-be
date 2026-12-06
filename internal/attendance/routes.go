package attendance

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the Kehadiran routes (A:app/api/attendance). All need the `attendance` access key, checked before
// the query is read like the old requireAccess.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"attendance"}
	mw := huma.Middlewares{auth.RequireAccess(store, access.KeyAttendance)}
	huma.Register(api, huma.Operation{
		OperationID: "attendance-list", Method: http.MethodGet, Path: "/api/attendance", Tags: tags,
		Summary: "Attendance of one shift (the running shift without date and shift)", Middlewares: mw,
	}, h.List)
	huma.Register(api, huma.Operation{
		OperationID: "attendance-operator", Method: http.MethodGet, Path: "/api/attendance/operator/{id}", Tags: tags,
		Summary: "Drawer of one operator: every session of the shift", Middlewares: mw,
	}, h.Detail)
	huma.Register(api, huma.Operation{
		OperationID: "attendance-export", Method: http.MethodGet, Path: "/api/attendance/export", Tags: tags,
		Summary: "Excel of one date: day shift and night shift", Middlewares: mw,
	}, h.Export)
}
