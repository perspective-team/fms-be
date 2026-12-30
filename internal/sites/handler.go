package sites

import (
	"context"
	"net/http"
	"slices"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves /api/sites (M:sites/sites.controller.ts).
type Handler struct {
	svc  *Service
	core *auth.Core
}

// NewHandler returns a Handler on the service; core renews the session of a wall.
func NewHandler(svc *Service, core *auth.Core) *Handler { return &Handler{svc: svc, core: core} }

// List is GET /api/sites.
func (h *Handler) List(ctx context.Context, _ *struct{}) (*SitesOutput, error) {
	rows, err := h.svc.Overview(ctx, auth.SessionFrom(ctx).Sites)
	if err != nil {
		return nil, err
	}
	out := &SitesOutput{}
	out.Body.Data.Sites = rows
	return out, nil
}

// TV is GET /api/sites/tv. A wall runs for days, so an account that can only look is not logged out after 13 hours; every
// other account keeps the normal limit.
func (h *Handler) TV(ctx context.Context, _ *struct{}) (*TVOutput, error) {
	s, out := auth.SessionFrom(ctx), &TVOutput{}
	canWrite := func(x auth.AccountSite) bool { return !access.ReadOnly(x.RoleID) }
	if s.Account.GlobalRole == nil && len(s.Sites) > 0 && !slices.ContainsFunc(s.Sites, canWrite) {
		cookie := http.Header{}
		if err := h.core.Renew(ctx, cookie, s); err != nil {
			return nil, err
		}
		out.SetCookie = cookie.Get("Set-Cookie")
	}
	rows, err := h.svc.Wall(ctx, s.Sites)
	if err != nil {
		return nil, err
	}
	out.Body.Data.Sites = rows
	return out, nil
}
