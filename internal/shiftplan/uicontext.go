package shiftplan

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/brand"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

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
	Brand            string            `json:"brand" doc:"Active brand id (FMS_BRAND, else btp), the same as GET /api/brand/brand.json."`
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

// UIContext serves GET /api/ui/context. No session is needed, and nothing secret is sent without one.
type UIContext struct {
	core       *auth.Core
	legacySite string // LEGACY_TABLET_SITE
}

// NewUIContext returns the handler.
func NewUIContext(core *auth.Core, legacySite string) *UIContext {
	return &UIContext{core: core, legacySite: legacySite}
}

// uiContextOperation is the one operation of both addresses.
func uiContextOperation() huma.Operation {
	return huma.Operation{
		OperationID: "ui-context", Method: http.MethodGet, Path: "/api/ui/context",
		Summary: "Site profile, zones, shift schedule and the session of the request, for server-rendered screens (no session needed)", Tags: []string{"site"},
	}
}

// RegisterGlobalUIContext adds the address without a site, for the pages login, sites, users and password.
func RegisterGlobalUIContext(api huma.API, u *UIContext) {
	huma.Register(api, uiContextOperation(), func(ctx context.Context, in *UIContextInput) (*UIContextOutput, error) {
		out, _, err := u.shared(ctx, in)
		return out, err
	})
}

// shared is the part without a site, and the session when there is a valid one.
func (u *UIContext) shared(ctx context.Context, in *UIContextInput) (*UIContextOutput, *auth.Session, error) {
	out := &UIContextOutput{}
	d := &out.Body.Data
	b, err := brand.Active(ctx)
	if err != nil {
		return nil, nil, err
	}
	d.Brand = b.ID
	if row, ok, err := u.core.Sites().Active(ctx, u.legacySite); err != nil {
		return nil, nil, err
	} else if ok {
		d.LegacyTabletSite = &row.ID
	}
	if d.QuickLogin, err = u.quickLogin(ctx); err != nil {
		return nil, nil, err
	}
	s, err := u.core.Session(ctx, auth.PickToken(in.Authorization, in.Session))
	if err != nil || s == nil {
		return out, nil, err
	}
	d.Account = &UIAccountDTO{
		ID: s.Account.ID, Name: s.Account.FullName, GlobalRole: s.Account.GlobalRole,
		MustChangePassword: s.Account.MustChangePassword, Sites: make([]UIAccountSiteDTO, len(s.Sites)),
	}
	for i, x := range s.Sites {
		d.Account.Sites[i] = UIAccountSiteDTO{ID: x.ID, Name: x.Name, RoleID: x.RoleID}
	}
	return out, s, nil
}

func (u *UIContext) quickLogin(ctx context.Context) (*UIQuickLoginDTO, error) {
	q, err := u.core.QuickLogin(ctx)
	if err != nil || !q.Enabled {
		return nil, err
	}
	users, err := u.core.QuickUsers(ctx)
	if err != nil {
		return nil, err
	}
	password, err := seed.DemoPassword()
	if err != nil {
		return nil, err
	}
	out := &UIQuickLoginDTO{Users: make([]UIQuickLoginUserDTO, len(users)), Password: password}
	for i, x := range users {
		out.Users[i] = UIQuickLoginUserDTO(x)
	}
	return out, nil
}

// site is the address of a site: the shared part, the site itself, and the session of an account that may open it.
func (u *UIContext) site(h *Handler, siteID string) func(context.Context, *UIContextInput) (*UIContextOutput, error) {
	return func(ctx context.Context, in *UIContextInput) (*UIContextOutput, error) {
		out, s, err := u.shared(ctx, in)
		if err != nil {
			return nil, err
		}
		row, ok, err := u.core.Sites().Active(ctx, siteID)
		if err != nil {
			return nil, err
		}
		if !ok { // switched off since the request was routed
			return nil, auth.SiteNotFound(ctx)
		}
		sched, err := h.ClientSchedule(ctx, nil)
		if err != nil {
			return nil, err
		}
		groups, err := hasHaulGroups(ctx, h.svc.pool)
		if err != nil { // only hides the internal and external split; every screen needs the rest
			slog.ErrorContext(ctx, "shiftplan: haul groups", "err", err)
		}
		var session *UISessionDTO
		if s != nil {
			if session, err = u.session(ctx, s.At(siteID)); err != nil {
				return nil, err
			}
		}
		st := sitestate.From(ctx)
		d := &out.Body.Data
		d.Site = &UISiteDTO{ID: row.ID, Name: row.Name}
		d.Profile, d.ShiftSchedule, d.HasHaulGroups, d.Session = st.Profile, &sched.Body.Data, &groups, &session
		if st.Calendar.Loc != nil {
			d.SiteTimeZone = st.Calendar.Loc.String()
		}
		if session == nil {
			// scheduled changes stay behind the session (GET /api/site/shift-schedule)
			d.ShiftSchedule.Versions = d.ShiftSchedule.Versions[:min(1, len(d.ShiftSchedule.Versions))]
		}
		return out, nil
	}
}

// session is the account on one site, nil when it may not open it.
func (u *UIContext) session(ctx context.Context, user *auth.ControlUser) (*UISessionDTO, error) {
	if user == nil {
		return nil, nil
	}
	m, err := u.core.Access().Get(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := u.core.Access().Roles(ctx)
	if err != nil {
		return nil, err
	}
	out := &UISessionDTO{
		User:   UIUserDTO{ID: user.UserID, Name: user.Name, Role: user.Role, BaseRole: user.BaseRole, RoleName: user.Role},
		Access: access.KeysOf(m, user.Role),
	}
	for _, r := range roles {
		if r.ID == user.Role {
			out.User.RoleName = r.Name
		}
	}
	if home, ok := access.HomeFor(m, user.Role); ok {
		out.Home = &home
	}
	return out, nil
}
