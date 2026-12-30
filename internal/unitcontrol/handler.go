package unitcontrol

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler is the old unit-control.controller.ts.
type Handler struct{ svc *Service }

// NewHandler builds the handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetStatus is POST /api/units/{id}/status.
func (h *Handler) SetStatus(ctx context.Context, in *UnitStatusInput) (*UnitStatusOutput, error) {
	d, err := h.svc.SetStatus(ctx, in.ID, in.set, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &UnitStatusOutput{}
	out.Body.Data = d
	return out, nil
}

// SetOperator is POST /api/units/{id}/operator.
func (h *Handler) SetOperator(ctx context.Context, in *OperatorInput) (*UnitOperatorOutput, error) {
	d, err := h.svc.SetOperator(ctx, in.ID, in.operatorID, in.reason, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &UnitOperatorOutput{}
	out.Body.Data = d
	return out, nil
}

// SetHM is POST /api/units/{id}/hm.
func (h *Handler) SetHM(ctx context.Context, in *HMInput) (*UnitHMOutput, error) {
	d, err := h.svc.SetHM(ctx, in.ID, in.hm, in.reason, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &UnitHMOutput{}
	out.Body.Data = d
	return out, nil
}
