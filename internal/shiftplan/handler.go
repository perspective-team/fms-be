package shiftplan

// Handlers of M:shifts/shifts.controller.ts. Every route runs behind its access middleware first, then reads its body,
// like the old controllers (requireAccess before parseJson).

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/brand"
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

// UIContextInput reads the control room token like every guarded route (cookie, or Bearer), but a missing or
// unknown token is no error here: the login and tablet screens call this before any session exists.
type UIContextInput struct {
	Authorization string `header:"Authorization"`
	Session       string `cookie:"fms_session"`
}

// UISessionDTO is the logged-in user on this site, the menu keys of the role and the page after login (null: no page).
type UISessionDTO struct {
	User   UIUserDTO `json:"user"`
	Access []string  `json:"access"`
	Home   *string   `json:"home"`
}

// UIUserDTO is the user of UISessionDTO.
type UIUserDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Role     string `json:"role" doc:"Role id on this site; a custom role has its own id."`
	BaseRole string `json:"baseRole" doc:"The built-in role behind Role."`
	RoleName string `json:"roleName"`
}

// UISiteDTO is the site of the address.
type UISiteDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// UIAccountSiteDTO is a site the account may open.
type UIAccountSiteDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	RoleID string `json:"roleId"`
}

// UIAccountDTO is the logged-in account, whatever the site.
type UIAccountDTO struct {
	ID                 string             `json:"id"`
	Name               string             `json:"name"`
	GlobalRole         *string            `json:"globalRole" enum:"developer,central_admin"`
	MustChangePassword bool               `json:"mustChangePassword" doc:"Only the change password page may be shown."`
	Sites              []UIAccountSiteDTO `json:"sites"`
}

// UIQuickLoginUserDTO is a demo account of the login page.
type UIQuickLoginUserDTO struct {
	ID       string  `json:"id"`
	FullName string  `json:"fullName"`
	Title    *string `json:"title"`
}

// UIQuickLoginDTO is what the quick login of the login page needs.
type UIQuickLoginDTO struct {
	Users    []UIQuickLoginUserDTO `json:"users"`
	Password string                `json:"password"`
}

// UIContextDTO is what every server-rendered screen needs. New in fms-be (fms-fe Phase 6): the old Next pages read
// it straight from the database, so it has no old counterpart and no parity case. Called at /{site}/api/ui/context for a
// page of a site and at /api/ui/context for the pages without one (login, sites, users, password).
type UIContextDTO struct {
	Brand            string            `json:"brand" doc:"Active brand id (FMS_BRAND, else the brand of the site profile, else btp), the same as GET /api/brand/brand.json."`
	LegacyTabletSite *string           `json:"legacyTabletSite" doc:"Site of tablets that still open /tablet without a site; null: that address is 404."`
	QuickLogin       *UIQuickLoginDTO  `json:"quickLogin" doc:"Null when the quick login is off."`
	Account          *UIAccountDTO     `json:"account" doc:"The control room account of the request, null without a valid session."`
	Site             *UISiteDTO        `json:"site,omitempty" doc:"Only at a site address, like every field below."`
	Profile          string            `json:"profile,omitempty" doc:"Data profile of the site (bka, wbn, mbma)."`
	SiteTimeZone     string            `json:"siteTimeZone,omitempty" doc:"IANA zone of the site; every time is shown and shift hours are read in it."`
	ShiftSchedule    *ShiftScheduleDTO `json:"shiftSchedule,omitempty" doc:"Without a session only the version in force now; with one also the scheduled changes."`
	HasHaulGroups    *bool             `json:"hasHaulGroups,omitempty" doc:"The site splits hauling into internal and external."`
	Session          **UISessionDTO    `json:"session,omitempty" doc:"The session on this site; null without an account that may open it."`
}

// UIContextOutput is `{ data: UIContextDTO }`.
type UIContextOutput struct {
	Body struct {
		Data UIContextDTO `json:"data"`
	}
}

// UIContext returns the handler of GET /api/ui/context (no session needed; nothing secret without one).
func (h *Handler) UIContext(store *auth.Store) func(context.Context, *UIContextInput) (*UIContextOutput, error) {
	return func(ctx context.Context, in *UIContextInput) (*UIContextOutput, error) {
		u, err := store.UserByToken(ctx, auth.PickToken(in.Authorization, in.Session))
		if err != nil {
			return nil, err
		}
		sched, err := h.ClientSchedule(ctx, nil)
		if err != nil {
			return nil, err
		}
		b, err := brand.Active(ctx)
		if err != nil {
			return nil, err
		}
		s := sitestate.From(ctx)
		out := &UIContextOutput{}
		d := &out.Body.Data
		var session *UISessionDTO
		d.Profile, d.Brand, d.ShiftSchedule, d.Session = s.Profile, b.ID, &sched.Body.Data, &session
		if s.Calendar.Loc != nil {
			d.SiteTimeZone = s.Calendar.Loc.String()
		}
		if u == nil {
			// scheduled changes stay behind the session (GET /api/site/shift-schedule)
			d.ShiftSchedule.Versions = d.ShiftSchedule.Versions[:min(1, len(d.ShiftSchedule.Versions))]
			return out, nil
		}
		m, err := store.Access().Get(ctx)
		if err != nil {
			return nil, err
		}
		session = &UISessionDTO{User: UIUserDTO{ID: u.UserID, Name: u.Name, Role: u.Role}, Access: access.KeysOf(m, u.Role)}
		if home, ok := access.HomeFor(m, u.Role); ok {
			session.Home = &home
		}
		return out, nil
	}
}
