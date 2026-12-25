package unit

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Handler serves the unit routes (M:units/units.controller.ts). rdb gives the site clock (`siteNow`), store the role
// access map (`columnAccess`).
type Handler struct {
	svc   *Service
	store *auth.Store
	rdb   redis.Cmdable
}

// NewHandler returns a Handler.
func NewHandler(svc *Service, store *auth.Store, rdb redis.Cmdable) *Handler {
	return &Handler{svc: svc, store: store, rdb: rdb}
}

// Outputs: `{ "data": ... }`.
type (
	// UnitListOutput is the response of GET /api/units.
	UnitListOutput struct {
		Body struct {
			Data []UnitRowDTO `json:"data"`
		}
	}
	// UnitStatsOutput is the response of GET /api/units/{id}.
	UnitStatsOutput struct {
		Body struct {
			Data UnitStatsDTO `json:"data"`
		}
	}
	// UnitSummaryOutput is the response of GET /api/units/summary.
	UnitSummaryOutput struct {
		Body struct {
			Data UnitSummaryDTO `json:"data"`
		}
	}
	// UnitPerformanceOutput is the response of GET /api/units/{id}/performance.
	UnitPerformanceOutput struct {
		Body struct {
			Data UnitPerformanceDTO `json:"data"`
		}
	}
	// UnitFuelOutput is the response of GET /api/units/{id}/fuel.
	UnitFuelOutput struct {
		Body struct {
			Data UnitFuelDTO `json:"data"`
		}
	}
	// UnitSafetyOutput is the response of GET /api/units/{id}/safety.
	UnitSafetyOutput struct {
		Body struct {
			Data UnitSafetyDTO `json:"data"`
		}
	}
	// UnitMaintenanceOutput is the response of GET /api/units/{id}/maintenance.
	UnitMaintenanceOutput struct {
		Body struct {
			Data UnitMaintenanceDTO `json:"data"`
		}
	}
	// UnitHistoryOutput is the response of GET /api/units/{id}/history.
	UnitHistoryOutput struct {
		Body struct {
			Data UnitHistoryDTO `json:"data"`
		}
	}
	// UnitTrackOutput is the response of GET /api/units/{id}/track.
	UnitTrackOutput struct {
		Body struct {
			Data UnitTrackDTO `json:"data"`
		}
	}
)

// access is columnAccess: whether the role of the caller sees the production and fuel columns.
func (h *Handler) access(ctx context.Context) (Access, error) {
	m, err := h.store.Access().Get(ctx)
	if err != nil {
		return Access{}, err
	}
	role := auth.UserFrom(ctx).Role
	return Access{Production: access.CanAccess(m, role, access.KeyProduction), Fuel: access.CanAccess(m, role, access.KeyFuel)}, nil
}

// List is GET /api/units (any session).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*UnitListOutput, error) {
	d, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &UnitListOutput{}
	out.Body.Data = d
	return out, nil
}

// Stats is GET /api/units/{id} (any session).
func (h *Handler) Stats(ctx context.Context, in *StatsInput) (*UnitStatsOutput, error) {
	d, err := h.svc.Stats(ctx, in.ID, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &UnitStatsOutput{}
	out.Body.Data = d
	return out, nil
}

// Summary is GET /api/units/summary (access units): the running shift per unit.
func (h *Handler) Summary(ctx context.Context, _ *struct{}) (*UnitSummaryOutput, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return nil, err
	}
	rng, err := ResolveRange(ctx, report.PeriodQuery{Period: report.PresetShift}, siteclock.Now(ctx, h.rdb), cal)
	if err != nil {
		return nil, err
	}
	can, err := h.access(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.svc.Summary(ctx, rng.From, rng.To, can)
	if err != nil {
		return nil, err
	}
	out := &UnitSummaryOutput{}
	out.Body.Data = UnitSummaryDTO{Period: UnitSummaryPeriodDTO{Label: rng.Label, From: jsjson.Time(rng.From), To: jsjson.Time(rng.To)}, Rows: rows}
	return out, nil
}

// Export is GET /api/units/export?ids= (access units): the Excel of the table, `Cache-Control: no-store`.
func (h *Handler) Export(ctx context.Context, in *ExportInput) (*huma.StreamResponse, error) {
	can, err := h.access(ctx)
	if err != nil {
		return nil, err
	}
	file, name, err := h.svc.Export(ctx, in.ids, siteclock.Now(ctx, h.rdb), can)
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

// rangeOf is `resolveUnitPeriod(q, await siteNow())` of a tab or the history.
func (h *Handler) rangeOf(ctx context.Context, q report.PeriodQuery) (Range, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return Range{}, err
	}
	return ResolveRange(ctx, q, siteclock.Now(ctx, h.rdb), cal)
}

// Performance is GET /api/units/{id}/performance?period= (access units and production).
func (h *Handler) Performance(ctx context.Context, in *PeriodInput) (*UnitPerformanceOutput, error) {
	r, err := h.rangeOf(ctx, in.q)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Performance(ctx, in.ID, r)
	if err != nil {
		return nil, err
	}
	out := &UnitPerformanceOutput{}
	out.Body.Data = d
	return out, nil
}

// Fuel is GET /api/units/{id}/fuel?period= (access units and fuel).
func (h *Handler) Fuel(ctx context.Context, in *PeriodInput) (*UnitFuelOutput, error) {
	r, err := h.rangeOf(ctx, in.q)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Fuel(ctx, in.ID, r)
	if err != nil {
		return nil, err
	}
	out := &UnitFuelOutput{}
	out.Body.Data = d
	return out, nil
}

// Safety is GET /api/units/{id}/safety?period= (access units and safety).
func (h *Handler) Safety(ctx context.Context, in *PeriodInput) (*UnitSafetyOutput, error) {
	r, err := h.rangeOf(ctx, in.q)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Safety(ctx, in.ID, r)
	if err != nil {
		return nil, err
	}
	out := &UnitSafetyOutput{}
	out.Body.Data = d
	return out, nil
}

// Maintenance is GET /api/units/{id}/maintenance?period= (access units and maintenance).
func (h *Handler) Maintenance(ctx context.Context, in *PeriodInput) (*UnitMaintenanceOutput, error) {
	r, err := h.rangeOf(ctx, in.q)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Maintenance(ctx, in.ID, r)
	if err != nil {
		return nil, err
	}
	out := &UnitMaintenanceOutput{}
	out.Body.Data = d
	return out, nil
}

// History is GET /api/units/{id}/history?period= (access live).
func (h *Handler) History(ctx context.Context, in *PeriodInput) (*UnitHistoryOutput, error) {
	r, err := h.rangeOf(ctx, in.q)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.History(ctx, in.ID, r.From, r.To)
	if err != nil {
		return nil, err
	}
	out := &UnitHistoryOutput{}
	out.Body.Data = d
	return out, nil
}

// Track is GET /api/units/{id}/track?period= or ?hours= (access playback or live).
func (h *Handler) Track(ctx context.Context, in *TrackInput) (*UnitTrackOutput, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return nil, err
	}
	from, to := trackWindow(ctx, in.q, in.hours, siteclock.Now(ctx, h.rdb), cal)
	d, err := h.svc.Track(ctx, in.ID, from, to)
	if err != nil {
		return nil, err
	}
	out := &UnitTrackOutput{}
	out.Body.Data = d
	return out, nil
}
