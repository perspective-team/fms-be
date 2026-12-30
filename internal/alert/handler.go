package alert

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves the control room alert routes (M:alerts/alerts.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// AlertListOutput is `ok(list(...))`.
type AlertListOutput struct {
	Body struct {
		Data AlertListDTO `json:"data"`
	}
}

// List is GET /api/alerts.
func (h *Handler) List(ctx context.Context, in *ListInput) (*AlertListOutput, error) {
	d, err := h.svc.List(ctx, in.q, auth.UserFrom(ctx).BaseRole)
	if err != nil {
		return nil, err
	}
	out := &AlertListOutput{}
	out.Body.Data = d
	return out, nil
}

// AlertDetailOutput is `ok(detail(...))`.
type AlertDetailOutput struct {
	Body struct {
		Data AlertDetailDTO `json:"data"`
	}
}

// Detail is GET /api/alerts/{id}.
func (h *Handler) Detail(ctx context.Context, in *DetailInput) (*AlertDetailOutput, error) {
	d, err := h.svc.Detail(ctx, in.id, auth.UserFrom(ctx).BaseRole)
	if err != nil {
		return nil, err
	}
	out := &AlertDetailOutput{}
	out.Body.Data = d
	return out, nil
}

// Act is POST /api/alerts/{id}/{action}.
func (h *Handler) Act(ctx context.Context, in *ActionRequest) (*AlertDetailOutput, error) {
	u := auth.UserFrom(ctx)
	d, err := h.svc.Act(ctx, in.id, in.Action, in.in, u.UserID, u.BaseRole)
	if err != nil {
		return nil, err
	}
	out := &AlertDetailOutput{}
	out.Body.Data = d
	return out, nil
}
