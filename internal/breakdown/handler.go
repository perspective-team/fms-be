package breakdown

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves the control room breakdown routes (M:breakdowns/breakdowns.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// BoardOutput is `ok(board())`.
type BoardOutput struct {
	Body struct {
		Data BoardDTO `json:"data"`
	}
}

// Board is GET /api/breakdowns.
func (h *Handler) Board(ctx context.Context, _ *struct{}) (*BoardOutput, error) {
	b, err := h.svc.Board(ctx)
	if err != nil {
		return nil, err
	}
	out := &BoardOutput{}
	out.Body.Data = b
	return out, nil
}

// CreateOutput is `ok(create(...), 201)`.
type CreateOutput struct {
	Body struct {
		Data BreakdownDTO `json:"data"`
	}
}

// Create is POST /api/breakdowns (201): the dispatcher reports a breakdown on behalf of a unit.
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*CreateOutput, error) {
	b, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID, SourceDispatcher, "")
	if err != nil {
		return nil, err
	}
	out := &CreateOutput{}
	out.Body.Data = b
	return out, nil
}

// UpdateOutput is `ok(update(...))`.
type UpdateOutput struct {
	Body struct {
		Data UpdateResult `json:"data"`
	}
}

// Update is PATCH /api/breakdowns/{id}.
func (h *Handler) Update(ctx context.Context, in *UpdateRequest) (*UpdateOutput, error) {
	r, err := h.svc.Update(ctx, in.id, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &UpdateOutput{}
	out.Body.Data = r
	return out, nil
}

// SuggestionOutput is `ok(mechanicSuggestion(id))`: data is null for an unknown breakdown or one without a position.
type SuggestionOutput struct {
	Body struct {
		Data *SuggestionDTO `json:"data"`
	}
}

// Suggestion is GET /api/breakdowns/{id}/suggestion.
func (h *Handler) Suggestion(ctx context.Context, in *SuggestionRequest) (*SuggestionOutput, error) {
	s, err := h.svc.Suggestion(ctx, in.id)
	if err != nil {
		return nil, err
	}
	out := &SuggestionOutput{}
	out.Body.Data = s
	return out, nil
}
