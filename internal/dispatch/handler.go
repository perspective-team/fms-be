package dispatch

import (
	"context"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// Handler serves the control-room dispatch routes (M:dispatch/dispatch.controller.ts). The access check runs as Huma
// middleware (routes.go) before any of these reads its input, like the old requireAccess.
type Handler struct{ svc *APIService }

// NewHandler returns a Handler on the service.
func NewHandler(svc *APIService) *Handler { return &Handler{svc: svc} }

// BoardOutput is `ok(board())`.
type BoardOutput struct {
	Body struct {
		Data BoardDTO `json:"data"`
	}
}

// Board is GET /api/dispatch/board and GET /api/dispatch/orders (the old route file gives both the same controller).
func (h *Handler) Board(ctx context.Context, _ *struct{}) (*BoardOutput, error) {
	b, err := h.svc.Board(ctx)
	if err != nil {
		return nil, err
	}
	out := &BoardOutput{}
	out.Body.Data = b
	return out, nil
}

// CreateOrderOutput is `ok(order, 201)`.
type CreateOrderOutput struct {
	Body struct {
		Data OrderDTO `json:"data"`
	}
}

// CreateOrder is POST /api/dispatch/orders.
func (h *Handler) CreateOrder(ctx context.Context, in *CreateOrderRequest) (*CreateOrderOutput, error) {
	o, err := h.svc.CreateOrder(ctx, in.Input(), auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &CreateOrderOutput{}
	out.Body.Data = o
	return out, nil
}

// CancelOrderOutput is `ok(cancelAssign(...))`.
type CancelOrderOutput struct {
	Body struct {
		Data OrderDTO `json:"data"`
	}
}

// CancelOrder is POST /api/dispatch/orders/{id}/cancel.
func (h *Handler) CancelOrder(ctx context.Context, in *CancelOrderInput) (*CancelOrderOutput, error) {
	o, err := h.svc.CancelAssign(ctx, in.id, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &CancelOrderOutput{}
	out.Body.Data = o
	return out, nil
}

// UnitAssignOutput is `ok(unitAssign(...))`.
type UnitAssignOutput struct {
	Body struct {
		Data UnitAssignDTO `json:"data"`
	}
}

// UnitAssign is GET /api/dispatch/assign/{unitId}.
func (h *Handler) UnitAssign(ctx context.Context, in *UnitAssignInput) (*UnitAssignOutput, error) {
	a, err := h.svc.UnitAssign(ctx, in.UnitID)
	if err != nil {
		return nil, err
	}
	out := &UnitAssignOutput{}
	out.Body.Data = a
	return out, nil
}

// PreviewOutput is `ok(previewMove(...))`.
type PreviewOutput struct {
	Body struct {
		Data PreviewDTO `json:"data"`
	}
}

// Preview is GET /api/dispatch/preview?unit=&fleet=.
func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*PreviewOutput, error) {
	p, err := h.svc.PreviewMove(ctx, in.Unit, in.To())
	if err != nil {
		return nil, err
	}
	out := &PreviewOutput{}
	out.Body.Data = p
	return out, nil
}

// SuggestionOutput is `ok(approveSuggestion(...))` or `ok(rejectSuggestion(...))`.
type SuggestionOutput struct {
	Body struct {
		Data SuggestionResult `json:"data"`
	}
}

// Decide is POST /api/dispatch/suggestions/{id}/{decision}: the id is checked first (Resolve), then the decision name.
func (h *Handler) Decide(ctx context.Context, in *DecisionInput) (*SuggestionOutput, error) {
	actor := auth.UserFrom(ctx).UserID
	var r SuggestionResult
	var err error
	switch in.Decision {
	case decisionApprove:
		r, err = h.svc.ApproveSuggestion(ctx, in.SuggestionID(), actor)
	case decisionReject:
		r, err = h.svc.RejectSuggestion(ctx, in.SuggestionID(), actor)
	default:
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Aksi saran"))
	}
	if err != nil {
		return nil, err
	}
	out := &SuggestionOutput{}
	out.Body.Data = r
	return out, nil
}

// FleetActiveOutput is `ok(setFleet(...))`.
type FleetActiveOutput struct {
	Body struct {
		Data FleetResult `json:"data"`
	}
}

// FleetAction is POST /api/fleets/{id}/{action}: the action name was checked by the route guard (routes.go).
func (h *Handler) FleetAction(ctx context.Context, in *FleetActionInput) (*FleetActiveOutput, error) {
	r, err := h.svc.SetFleet(ctx, in.ID, in.Action == actionActivate, auth.UserFrom(ctx).UserID, in.UnitIDs())
	if err != nil {
		return nil, err
	}
	out := &FleetActiveOutput{}
	out.Body.Data = r
	return out, nil
}
