package main

import (
	"context"
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/overlay"
	"github.com/perspective-team/fms-be/internal/sitemap"
)

// overlaySource gives GET /api/site/map the visible pit design overlays of the overlay service (old overlayRepo.visible()).
type overlaySource struct{ svc *overlay.Service }

func (o overlaySource) Visible(ctx context.Context) ([]sitemap.Overlay, error) {
	vs, err := o.svc.Visible(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]sitemap.Overlay, len(vs))
	for i, v := range vs {
		d := overlay.MapDTO(v)
		data, err := json.Marshal(d.Data)
		if err != nil {
			return nil, err
		}
		out[i] = sitemap.Overlay{ID: d.ID, Name: d.Name, Data: data}
	}
	return out, nil
}
