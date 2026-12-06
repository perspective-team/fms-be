package attendance

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Handler serves the Kehadiran routes (M:attendance/attendance.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// AttendanceOutput is `ok(await service.attendance(...))`.
type AttendanceOutput struct {
	Body struct {
		Data AttendanceView `json:"data"`
	}
}

// List is GET /api/attendance?date=&shift= (access attendance).
func (h *Handler) List(ctx context.Context, in *Query) (*AttendanceOutput, error) {
	v, err := h.svc.View(ctx, sitestate.From(ctx).Calendar, *in)
	if err != nil {
		return nil, err
	}
	out := &AttendanceOutput{}
	out.Body.Data = v
	return out, nil
}

// DetailOutput is `ok(await service.operatorDetail(...))`.
type DetailOutput struct {
	Body struct {
		Data AttendanceDetail `json:"data"`
	}
}

// Detail is GET /api/attendance/operator/{id}?date=&shift= (access attendance).
func (h *Handler) Detail(ctx context.Context, in *DetailInput) (*DetailOutput, error) {
	d, err := h.svc.Detail(ctx, sitestate.From(ctx).Calendar, in.ID, in.Query)
	if err != nil {
		return nil, err
	}
	out := &DetailOutput{}
	out.Body.Data = d
	return out, nil
}

// Export is GET /api/attendance/export?date= (access attendance): the Excel with `Cache-Control: no-store`.
func (h *Handler) Export(ctx context.Context, in *ExportInput) (*huma.StreamResponse, error) {
	file, name, err := h.svc.Export(ctx, sitestate.From(ctx).Calendar, in.Date)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		hd := w.Header()
		hd.Set("Content-Type", xlsx.ContentType)
		hd.Set("Content-Disposition", xlsx.Attachment(name))
		hd.Set("Cache-Control", "no-store")
		_, _ = w.Write(file)
	}}, nil
}
