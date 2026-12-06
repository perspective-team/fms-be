package breakdown

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// Access keys of the old controller (breakdowns.controller.ts:7-25): the board is for the maintenance, live and alerts
// screens, every write and the suggestion for maintenance and dispatch.
var (
	boardKeys = []string{"maintenance", "live", "alerts"}
	writeKeys = []string{"maintenance", "dispatch"}
)

// RegisterRoutes adds the control room breakdown routes. Each route checks the session and the role first (401, then 403),
// before the old controller read the path or the body.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"breakdowns"}
	huma.Register(api, huma.Operation{
		OperationID: "breakdowns-board", Method: http.MethodGet, Path: "/api/breakdowns", Tags: tags,
		Summary:     "Breakdown board: open breakdowns and those resolved in the last 24 hours, with the category list",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, boardKeys...)},
	}, h.Board)
	huma.Register(api, huma.Operation{
		OperationID: "breakdowns-create", Method: http.MethodPost, Path: "/api/breakdowns", Tags: tags,
		Summary:       "The dispatcher reports a breakdown on behalf of a unit",
		DefaultStatus: http.StatusCreated, Middlewares: huma.Middlewares{auth.RequireAccess(store, writeKeys...)},
	}, h.Create)
	huma.Register(api, huma.Operation{
		OperationID: "breakdowns-update", Method: http.MethodPatch, Path: "/api/breakdowns/{id}", Tags: tags,
		Summary:     "Move a breakdown along its stages, or set its ready estimate, category or HM",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, writeKeys...), checkID},
	}, h.Update)
	huma.Register(api, huma.Operation{
		OperationID: "breakdowns-suggestion", Method: http.MethodGet, Path: "/api/breakdowns/{id}/suggestion", Tags: tags,
		Summary:     "The mechanic vehicle to send and its distance (data is null without a position)",
		Middlewares: huma.Middlewares{auth.RequireAccess(store, writeKeys...)},
	}, h.Suggestion)
}

// checkID is breakdownIdSchema.parse(id) of the old update controller, which ran after requireAccess and before the body
// was read. As a middleware it answers before Huma reads the body, so a bad id wins over a body that is empty or not JSON
// (Huma reports that one before any resolver runs). The suggestion route has no body and checks the id in Resolve.
func checkID(ctx huma.Context, next func(huma.Context)) {
	_, is := parseID(ctx.Param("id"))
	if is == nil {
		next(ctx)
		return
	}
	c := ctx.Context()
	text := is.id
	if i18n.LocaleFrom(c) == i18n.LocaleEN {
		text = is.en
	}
	e := apperr.New(apperr.CodeValidation, i18n.Tr(c, "Data yang dikirim tidak valid{0}: {1}.", "", text), nil)
	b, _ := e.MarshalJSON() // only strings, cannot fail; not json.Marshal, which would HTML-escape again
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.GetStatus())
	_, _ = ctx.BodyWriter().Write(b)
}
