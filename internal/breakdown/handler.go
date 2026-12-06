package breakdown

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves the control room breakdown routes (M:breakdowns/breakdowns.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// BreakdownBoardOutput is `ok(board())`.
type BreakdownBoardOutput struct {
	Body struct {
		Data BreakdownBoardDTO `json:"data"`
	}
}

// Board is GET /api/breakdowns.
func (h *Handler) Board(ctx context.Context, _ *struct{}) (*BreakdownBoardOutput, error) {
	b, err := h.svc.Board(ctx)
	if err != nil {
		return nil, err
	}
	out := &BreakdownBoardOutput{}
	out.Body.Data = b
	return out, nil
}

// BreakdownCreateOutput is `ok(create(...), 201)`.
type BreakdownCreateOutput struct {
	Body struct {
		Data BreakdownDTO `json:"data"`
	}
}

// Create is POST /api/breakdowns (201): the dispatcher reports a breakdown on behalf of a unit.
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*BreakdownCreateOutput, error) {
	b, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID, SourceDispatcher, "")
	if err != nil {
		return nil, err
	}
	out := &BreakdownCreateOutput{}
	out.Body.Data = b
	return out, nil
}

// BreakdownUpdateOutput is `ok(update(...))`.
type BreakdownUpdateOutput struct {
	Body struct {
		Data BreakdownUpdateResultDTO `json:"data"`
	}
}

// Update is PATCH /api/breakdowns/{id}.
func (h *Handler) Update(ctx context.Context, in *UpdateRequest) (*BreakdownUpdateOutput, error) {
	r, err := h.svc.Update(ctx, in.id, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &BreakdownUpdateOutput{}
	out.Body.Data = r
	return out, nil
}

// BreakdownSuggestionOutput is `ok(mechanicSuggestion(id))`: data is null for an unknown breakdown or one without a position.
type BreakdownSuggestionOutput struct {
	Body struct {
		Data *BreakdownSuggestionDTO `json:"data"`
	}
}

// Suggestion is GET /api/breakdowns/{id}/suggestion.
func (h *Handler) Suggestion(ctx context.Context, in *SuggestionRequest) (*BreakdownSuggestionOutput, error) {
	s, err := h.svc.Suggestion(ctx, in.id)
	if err != nil {
		return nil, err
	}
	out := &BreakdownSuggestionOutput{}
	out.Body.Data = s
	return out, nil
}
