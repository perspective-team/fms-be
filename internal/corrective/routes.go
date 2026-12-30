package corrective

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// RegisterRoutes adds the three corrective action routes. All use the `performance` key (the Performance screen): whoever sees
// the pareto may record and close its actions (corrective-actions.controller.ts:10). The check runs before the id and
// the body are read (401, then 403).
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"corrective-actions"}
	performance := auth.RequireAccess(store, access.KeyPerformance)
	huma.Register(api, huma.Operation{
		OperationID: "corrective-actions-list", Method: http.MethodGet, Path: "/api/corrective-actions", Tags: tags,
		Summary: "Corrective actions with the problem hours before and after", Middlewares: huma.Middlewares{performance},
	}, h.List)
	// The bodies are read raw (RawBody) and parsed by hand with zod's texts; the JSON shape is described here.
	huma.Register(api, huma.Operation{
		OperationID: "corrective-actions-create", Method: http.MethodPost, Path: "/api/corrective-actions", Tags: tags,
		Summary: "Record a corrective action for a pareto problem", DefaultStatus: http.StatusCreated,
		Middlewares: huma.Middlewares{performance},
		Description: "JSON body: period (shift, today, 7d, 30d, mtd or custom; default today), from and to (YYYY-MM-DD, for custom), " +
			"problemKey (dc:<delay code> or bd:<breakdown category>), title (3 to 120), description (optional, up to 1000), " +
			"pic (2 to 80), dueDate (YYYY-MM-DD). The baseline is the problem hours of that period, worked out by the server.",
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "corrective-actions-update", Method: http.MethodPatch, Path: "/api/corrective-actions/{id}", Tags: tags,
		Summary: "Change the sent fields of a corrective action", Middlewares: huma.Middlewares{performance, checkID},
		Description: "JSON body with at least one of title, description (\"\" clears it), pic, dueDate, status (open, in_progress or done). " +
			"Done sets the done time once; reopening clears it.",
	}, h.Update)
}
