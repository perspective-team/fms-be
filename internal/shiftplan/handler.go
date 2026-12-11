package shiftplan

// Handlers of M:shifts/shifts.controller.ts. Every route runs behind its access middleware first, then reads its body,
// like the old controllers (requireAccess before parseJson).

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Handler serves the shift schedule routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// ShiftIshomaDTO is `ishoma` of the overview: the day shift break.
type ShiftIshomaDTO struct {
	DurationMin int `json:"durationMin"`
	Groups      int `json:"groups"`
}

// ShiftVersionRowDTO is one version of the overview (old ShiftVersionRow, key order of overview()). effectiveFrom is
// null for the first version (`-infinity` in the table), as in the old endpoint.
type ShiftVersionRowDTO struct {
	ID              int32        `json:"id"`
	EffectiveFrom   *jsjson.Time `json:"effectiveFrom" doc:"When the version takes effect; null for the first version."`
	TransitionStart *jsjson.Time `json:"transitionStart" doc:"When its transition shift starts; null for the first version."`
	DSStart         string       `json:"dsStart"`
	NSStart         string       `json:"nsStart"`
	DSIshomaStart   string       `json:"dsIshomaStart"`
	NSIshomaStart   string       `json:"nsIshomaStart"`
	Status          string       `json:"status" enum:"active,transition,scheduled,past,cancelled"`
	CreatedByName   *string      `json:"createdByName"`
	CreatedAt       jsjson.Time  `json:"createdAt"`
	CancelledAt     *jsjson.Time `json:"cancelledAt"`
	CancelledByName *string      `json:"cancelledByName"`
}

// ShiftOverviewDTO is the old ShiftsOverview.
type ShiftOverviewDTO struct {
	Now             jsjson.Time          `json:"now" doc:"Site clock when the answer was made."`
	IshomaWindowMin int                  `json:"ishomaWindowMin" doc:"Width of the ISHOMA window in minutes: duration times groups."`
	Ishoma          ShiftIshomaDTO       `json:"ishoma"`
	Versions        []ShiftVersionRowDTO `json:"versions" doc:"Newest first, cancelled ones included."`
}

func overviewDTO(o Overview) ShiftOverviewDTO {
	d := ShiftOverviewDTO{
		Now: jsjson.Time(o.Now), IshomaWindowMin: o.IshomaWindowMin,
		Ishoma:   ShiftIshomaDTO{DurationMin: o.Ishoma.DurationMin, Groups: o.Ishoma.Groups},
		Versions: make([]ShiftVersionRowDTO, len(o.Versions)),
	}
	for i, r := range o.Versions {
		d.Versions[i] = ShiftVersionRowDTO{
			ID: r.ID, EffectiveFrom: timePtr(r.EffectiveFrom), TransitionStart: timePtr(r.TransitionStart),
			DSStart: r.DSStart, NSStart: r.NSStart, DSIshomaStart: r.DSIshomaStart, NSIshomaStart: r.NSIshomaStart,
			Status: r.Status, CreatedByName: r.CreatedByName, CreatedAt: jsjson.Time(r.CreatedAt),
			CancelledAt: timePtr(r.CancelledAt), CancelledByName: r.CancelledByName,
		}
	}
	return d
}

// ShiftOverviewOutput is `ok(overview())`.
type ShiftOverviewOutput struct {
	Body struct {
		Data ShiftOverviewDTO `json:"data"`
	}
}

func overviewOutput(o Overview) *ShiftOverviewOutput {
	out := &ShiftOverviewOutput{}
	out.Body.Data = overviewDTO(o)
	return out
}

// Overview is GET /api/shifts (access `shifts`).
func (h *Handler) Overview(ctx context.Context, _ *struct{}) (*ShiftOverviewOutput, error) {
	o, err := h.svc.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return overviewOutput(o), nil
}

// ShiftWireDTO is a schedule version as the browser and the Redis copy read it (ShiftScheduleVersionWire). A null
// effectiveFrom is the first version.
type ShiftWireDTO struct {
	EffectiveFrom   *string `json:"effectiveFrom"`
	TransitionStart *string `json:"transitionStart"`
	DSStart         string  `json:"dsStart"`
	NSStart         string  `json:"nsStart"`
	DSIshomaStart   string  `json:"dsIshomaStart"`
	NSIshomaStart   string  `json:"nsIshomaStart"`
}

// ShiftTransitionDTO is the transition shift of a preview.
type ShiftTransitionDTO struct {
	Code      string      `json:"code" enum:"DS,NS"`
	ShiftDate string      `json:"shiftDate"`
	Start     jsjson.Time `json:"start"`
	End       jsjson.Time `json:"end"`
}

// ShiftPreviewDTO is the old PreviewResult. Two shapes share it: `ok: true` has version, transition and
// replacesScheduled; `ok: false` has code, field (null when the refusal is about no single field) and message.
type ShiftPreviewDTO struct {
	OK                bool                `json:"ok"`
	Now               jsjson.Time         `json:"now"`
	Version           *ShiftWireDTO       `json:"version,omitempty"`
	Transition        *ShiftTransitionDTO `json:"transition,omitempty"`
	ReplacesScheduled *bool               `json:"replacesScheduled,omitempty"`
	Code              *string             `json:"code,omitempty" enum:"format,step,order,length,ishoma_ds,ishoma_ns,unchanged,transition,date"`
	Field             **string            `json:"field,omitempty" doc:"Name of the body field the refusal is about, or null."`
	Message           *string             `json:"message,omitempty"`
}

// ShiftPreviewOutput is `ok(preview(...))`.
type ShiftPreviewOutput struct {
	Body struct {
		Data ShiftPreviewDTO `json:"data"`
	}
}

// Preview is POST /api/shifts/preview (access `shifts`).
func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*ShiftPreviewOutput, error) {
	p, err := h.svc.Preview(ctx, in.Body.input())
	if err != nil {
		return nil, err
	}
	d := ShiftPreviewDTO{OK: p.Plan.OK, Now: jsjson.Time(p.Now)}
	if p.Plan.OK {
		w := ShiftWireDTO(p.Plan.Version.Wire())
		replaces := p.Plan.ReplacesScheduled
		t := p.Plan.Transition
		d.Version, d.ReplacesScheduled = &w, &replaces
		d.Transition = &ShiftTransitionDTO{Code: string(t.Code), ShiftDate: t.ShiftDate, Start: jsjson.Time(t.Start), End: jsjson.Time(t.End)}
	} else {
		code, msg := string(p.Plan.Code), p.Message
		var field *string
		if p.Plan.Field != "" { // Plan.Field "" is the old null
			field = &p.Plan.Field
		}
		d.Code, d.Field, d.Message = &code, &field, &msg
	}
	out := &ShiftPreviewOutput{}
	out.Body.Data = d
	return out, nil
}

// Save is POST /api/shifts (access `shifts`).
func (h *Handler) Save(ctx context.Context, in *SaveInput) (*ShiftOverviewOutput, error) {
	o, err := h.svc.Save(ctx, in.params(), auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return overviewOutput(o), nil
}

// Cancel is DELETE /api/shifts/scheduled (access `shifts`).
func (h *Handler) Cancel(ctx context.Context, _ *struct{}) (*ShiftOverviewOutput, error) {
	o, err := h.svc.Cancel(ctx, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return overviewOutput(o), nil
}

// ShiftScheduleDTO is the old ClientSchedule.
type ShiftScheduleDTO struct {
	Versions []ShiftWireDTO `json:"versions" doc:"The version in force now (as the first version, effectiveFrom null) and the ones after it."`
}

// ShiftScheduleOutput is `ok(clientSchedule())`.
type ShiftScheduleOutput struct {
	Body struct {
		Data ShiftScheduleDTO `json:"data"`
	}
}

// ClientSchedule is GET /api/site/shift-schedule (any session).
func (h *Handler) ClientSchedule(ctx context.Context, _ *struct{}) (*ShiftScheduleOutput, error) {
	vs := h.svc.Client(ctx)
	out := &ShiftScheduleOutput{}
	out.Body.Data.Versions = make([]ShiftWireDTO, len(vs))
	for i, v := range vs {
		out.Body.Data.Versions[i] = ShiftWireDTO(v)
	}
	return out, nil
}

// UIContextDTO is what every screen needs before it renders. New in fms-be (fms-fe Phase 6): the old Next pages read
// it straight from the database, so it has no old counterpart and no parity case.
type UIContextDTO struct {
	Profile         string           `json:"profile" doc:"Active site profile id (bka, wbn)."`
	SiteTimeZone    string           `json:"siteTimeZone" doc:"IANA zone of the site; shift hours are read in it."`
	DisplayTimeZone string           `json:"displayTimeZone" doc:"Display zone chosen in Pengaturan > Umum, empty when none (then the site zone applies)."`
	ShiftSchedule   ShiftScheduleDTO `json:"shiftSchedule" doc:"Only the version in force now; scheduled changes need a session (GET /api/site/shift-schedule)."`
}

// UIContextOutput is `{ data: UIContextDTO }`.
type UIContextOutput struct {
	Body struct {
		Data UIContextDTO `json:"data"`
	}
}

// UIContext is GET /api/ui/context (no session: the login and tablet screens render before one; nothing secret).
func (h *Handler) UIContext(ctx context.Context, _ *struct{}) (*UIContextOutput, error) {
	s := sitestate.From(ctx)
	sched, err := h.ClientSchedule(ctx, nil)
	if err != nil {
		return nil, err
	}
	// no session here: only the version in force now; scheduled changes stay behind GET /api/site/shift-schedule
	sched.Body.Data.Versions = sched.Body.Data.Versions[:min(1, len(sched.Body.Data.Versions))]
	out := &UIContextOutput{}
	out.Body.Data = UIContextDTO{Profile: s.Profile, DisplayTimeZone: s.DisplayTZ, ShiftSchedule: sched.Body.Data}
	if s.Calendar.Loc != nil {
		out.Body.Data.SiteTimeZone = s.Calendar.Loc.String()
	}
	return out, nil
}
