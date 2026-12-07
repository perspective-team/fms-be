package trail

import (
	"context"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Handler serves GET /api/site/trail (trailController of M:site/site.controller.ts). rdb gives the site clock.
type Handler struct {
	svc *Service
	rdb redis.Cmdable
}

// NewHandler returns a Handler.
func NewHandler(svc *Service, rdb redis.Cmdable) *Handler { return &Handler{svc: svc, rdb: rdb} }

// TrailOutput is `{ "data": ... }` of GET /api/site/trail.
type TrailOutput struct {
	Body struct {
		Data TrailDTO `json:"data"`
	}
}

// Get is GET /api/site/trail (access site_editor).
func (h *Handler) Get(ctx context.Context, in *Input) (*TrailOutput, error) {
	d, err := h.svc.Get(ctx, in.hours, in.fleetID, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &TrailOutput{}
	out.Body.Data = d
	return out, nil
}
