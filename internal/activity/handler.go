package activity

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Handler serves GET /api/activity (M:activity/activity.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func dataDTO(d Data) ActivityDataDTO {
	out := ActivityDataDTO{
		PeriodLabel: d.PeriodLabel, Total: d.Total, Items: make([]ActivityItemDTO, len(d.Items)),
		Summary: ActivitySummaryDTO(d.Summary), Users: make([]ActivityUserDTO, len(d.Users)),
	}
	for i, it := range d.Items {
		dto := ActivityItemDTO{
			ID: it.ID, At: jsjson.Time(it.At), Kind: it.Kind, Action: it.Action, Entity: it.Entity, EntityID: it.EntityID,
			IP: it.IP, UA: it.UA,
		}
		if it.Actor != nil {
			dto.Actor = &ActivityActorDTO{ID: it.Actor.ID, Name: it.Actor.Name, Role: it.Actor.Role}
		}
		// the value was read from JSON, so writing it cannot fail
		dto.Data, _ = it.Data.MarshalJSON()
		out.Items[i] = dto
	}
	for i, u := range d.Users {
		out.Users[i] = ActivityUserDTO{ID: u.ID, Name: u.Name, Role: &d.Users[i].Role}
	}
	return out
}

// List is GET /api/activity (access `activity`, developer only): the JSON timeline, or with `format=xlsx` the Excel of
// every row of the filter (up to 5000) with `Cache-Control: no-store`. One handler for both, so the answer is written
// here (the route documents both bodies).
func (h *Handler) List(ctx context.Context, in *Query) (*huma.StreamResponse, error) {
	now := h.svc.now()
	if in.xlsx {
		file, name, err := h.svc.Export(ctx, in.filter, now)
		if err != nil {
			return nil, err
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			_, w := humago.Unwrap(hc)
			hd := w.Header()
			hd.Set("Content-Type", xlsx.ContentType)
			hd.Set("Content-Disposition", xlsx.Attachment(name))
			hd.Set("Cache-Control", "no-store")
			_, _ = w.Write(file)
		}}, nil
	}
	d, err := h.svc.Activity(ctx, in.filter, now)
	if err != nil {
		return nil, err
	}
	b, err := jsjson.Marshal(ActivityOutputBody{Data: dataDTO(d)})
	if err != nil {
		return nil, apperr.New(apperr.CodeInternal, apperr.InternalMessage, fmt.Errorf("activity: encode: %w", err))
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		_, w := humago.Unwrap(hc)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	}}, nil
}
