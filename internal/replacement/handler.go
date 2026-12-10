package replacement

// Handlers of M:replacements/replacements.controller.ts. requireAccess('dispatch') runs first as route middleware
// (controller lines 9, 18, 23), then the query or body is parsed (Resolve of each input).

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/fleet"
)

// Handler serves the Cari pengganti routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// ReplacementViewOutput is the raw `NextResponse.json({ data }, no-store)` of replacementsController.
type ReplacementViewOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data ReplacementViewDTO `json:"data"`
	}
}

// Replacements is GET /api/dispatch/replacements.
func (h *Handler) Replacements(ctx context.Context, in *ReplacementsInput) (*ReplacementViewOutput, error) {
	v, err := h.svc.Replacements(ctx, in.unitID)
	if err != nil {
		return nil, err
	}
	out := &ReplacementViewOutput{CacheControl: "no-store"}
	out.Body.Data = v
	return out, nil
}

// ReplaceResultOutput is `ok(await replace(...))`.
type ReplaceResultOutput struct {
	Body struct {
		Data ReplaceResultDTO `json:"data"`
	}
}

// Replace is POST /api/dispatch/replace.
func (h *Handler) Replace(ctx context.Context, in *ReplaceRequest) (*ReplaceResultOutput, error) {
	r, err := h.svc.Replace(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &ReplaceResultOutput{}
	out.Body.Data = r
	return out, nil
}

// ReplaceReturnOutput is `ok(await returnLoader(...))`: `{ id }` of the fleet.
type ReplaceReturnOutput struct {
	Body struct {
		Data fleet.FleetIDDTO `json:"data"`
	}
}

// Return is POST /api/dispatch/replace/return.
func (h *Handler) Return(ctx context.Context, in *ReturnRequest) (*ReplaceReturnOutput, error) {
	r, err := h.svc.ReturnLoader(ctx, in.breakdownID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &ReplaceReturnOutput{}
	out.Body.Data = r
	return out, nil
}
