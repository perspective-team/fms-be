package corrective

import (
	"context"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Handler serves the corrective action routes (M:corrective-actions/corrective-actions.controller.ts).
type Handler struct {
	svc *Service
	rdb redis.Cmdable
}

// NewHandler returns a Handler. rdb is for siteclock.Now, the site's "now" (`siteNow()` of the old controller).
func NewHandler(svc *Service, rdb redis.Cmdable) *Handler { return &Handler{svc: svc, rdb: rdb} }

// CorrectiveListOutput is `ok(list(now))`.
type CorrectiveListOutput struct {
	Body struct {
		Data []CorrectiveActionDTO `json:"data"`
	}
}

// List is GET /api/corrective-actions.
func (h *Handler) List(ctx context.Context, _ *struct{}) (*CorrectiveListOutput, error) {
	d, err := h.svc.List(ctx, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &CorrectiveListOutput{}
	out.Body.Data = d
	return out, nil
}

// CorrectiveActionOutput is `ok(action)`, for create (201) and update.
type CorrectiveActionOutput struct {
	Body struct {
		Data CorrectiveActionDTO `json:"data"`
	}
}

// Create is POST /api/corrective-actions (201).
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*CorrectiveActionOutput, error) {
	d, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &CorrectiveActionOutput{}
	out.Body.Data = d
	return out, nil
}

// Update is PATCH /api/corrective-actions/{id}.
func (h *Handler) Update(ctx context.Context, in *UpdateRequest) (*CorrectiveActionOutput, error) {
	d, err := h.svc.Update(ctx, in.id, in.patch, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &CorrectiveActionOutput{}
	out.Body.Data = d
	return out, nil
}
