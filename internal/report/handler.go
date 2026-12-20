package report

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Handler serves the report read routes and the overspeed patch (M:reports/reports.controller.ts).
type Handler struct {
	svc *Service
	rdb redis.Cmdable
}

// NewHandler returns a Handler. rdb is for siteclock.Now, the site's "now" the period is resolved against.
func NewHandler(svc *Service, rdb redis.Cmdable) *Handler { return &Handler{svc: svc, rdb: rdb} }

// period is the old `period(req)`: the validated query resolved against the site clock and the shift calendar.
func (h *Handler) period(ctx context.Context, q PeriodQuery) (Period, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return Period{}, err
	}
	return ResolvePeriod(ctx, q, siteclock.Now(ctx, h.rdb), cal), nil
}

// atPeriod is the custom period of breakdownStatsController's fromAt branch; the label uses the cut end (fmtDateTime).
func (h *Handler) atPeriod(ctx context.Context, from, toAt time.Time) (Period, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return Period{}, err
	}
	now := time.UnixMilli(siteclock.Now(ctx, h.rdb).UnixMilli()).UTC()
	to := minTime(toAt, now)
	l, display := i18n.LocaleFrom(ctx), sitestate.DisplayLocation(ctx, cal.Loc)
	dt := func(t time.Time) string { return format.Date(l, display, t) + " " + format.Time(l, display, t) }
	end := from
	if to.After(from) {
		end = to
	}
	return Period{PresetCustom, from, end, i18n.Tr(ctx, "{0} sampai {1}", dt(from), dt(to))}, nil
}

// Production is GET /api/production.
func (h *Handler) Production(ctx context.Context, in *PeriodInput) (*ProductionOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Production(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &ProductionOutput{}
	out.Body.Data = d
	return out, nil
}

// UnitCycles is GET /api/production/cycles.
func (h *Handler) UnitCycles(ctx context.Context, in *UnitCyclesInput) (*UnitCyclesOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.UnitCycles(ctx, in.Unit, p)
	if err != nil {
		return nil, err
	}
	out := &UnitCyclesOutput{}
	out.Body.Data = d
	return out, nil
}

// Fuel is GET /api/fuel.
func (h *Handler) Fuel(ctx context.Context, in *PeriodInput) (*FuelOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Fuel(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &FuelOutput{}
	out.Body.Data = d
	return out, nil
}

// FuelHourly is GET /api/fuel/units/{id}/hourly.
func (h *Handler) FuelHourly(ctx context.Context, in *FuelHourlyInput) (*FuelHourlyOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.FuelUnitHourly(ctx, in.ID, p)
	if err != nil {
		return nil, err
	}
	out := &FuelHourlyOutput{}
	out.Body.Data = d
	return out, nil
}

// Safety is GET /api/safety.
func (h *Handler) Safety(ctx context.Context, in *PeriodInput) (*SafetyOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Safety(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &SafetyOutput{}
	out.Body.Data = d
	return out, nil
}

// BreakdownStats is GET /api/breakdowns/stats.
// With fromAt/toAt the period is that range, its end cut to the site clock (and never before its start).
func (h *Handler) BreakdownStats(ctx context.Context, in *BreakdownStatsInput) (*BreakdownStatsOutput, error) {
	var p Period
	var err error
	if in.at {
		p, err = h.atPeriod(ctx, in.fromAt, in.toAt)
	} else {
		p, err = h.period(ctx, in.q)
	}
	if err != nil {
		return nil, err
	}
	d, err := h.svc.BreakdownStats(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &BreakdownStatsOutput{}
	out.Body.Data = d
	return out, nil
}

// OverspeedPatch is PATCH /api/safety/overspeed/{id}: the safety team marks an overspeed event. The session user is
// the handler of the event.
func (h *Handler) OverspeedPatch(ctx context.Context, in *OverspeedPatchInput) (*OverspeedPatchOutput, error) {
	status := *in.Body.Status // Resolve refused a missing status
	err := h.svc.UpdateOverspeed(ctx, in.id, OverspeedPatch{Status: status, Notes: in.Body.Notes}, auth.UserFrom(ctx).UserID, siteclock.Now(ctx, h.rdb))
	if err != nil {
		return nil, err
	}
	out := &OverspeedPatchOutput{}
	out.Body.Data = OverspeedPatchDTO{ID: in.id, Status: status}
	return out, nil
}
