package tablet

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/operator"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// AndroidClient is the X-FMS-Client value that gets the session token in the login body (D-P4-3).
const AndroidClient = "android"

// Handler serves the tablet session routes (M:tablet/tablet.controller.ts).
type Handler struct {
	svc   *Service
	store *auth.Store
}

// NewHandler returns a Handler; store sets and clears the session cookie.
func NewHandler(svc *Service, store *auth.Store) *Handler { return &Handler{svc: svc, store: store} }

// timePtr is a nullable timestamptz as the old JSON (a Date, or null).
func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// UnitsOutput is `ok(units)`.
type UnitsOutput struct {
	Body struct {
		Data []TabletUnitDTO `json:"data"`
	}
}

// Units is GET /api/tablet/units (no session: the unit picker of a fresh tablet).
func (h *Handler) Units(ctx context.Context, _ *struct{}) (*UnitsOutput, error) {
	rows, err := h.svc.Units(ctx)
	if err != nil {
		return nil, err
	}
	out := &UnitsOutput{}
	out.Body.Data = make([]TabletUnitDTO, len(rows))
	for i, r := range rows {
		out.Body.Data[i] = TabletUnitDTO{ID: r.ID, Cls: r.Cls, Model: r.Model, FleetID: r.FleetID}
	}
	return out, nil
}

// RosterOutput is `ok(rosterFor(unit))`.
type RosterOutput struct {
	Body struct {
		Data RosterDTO `json:"data"`
	}
}

// Roster is GET /api/tablet/roster?unit= (no session; the query is parsed first, tablet.controller.ts:21).
func (h *Handler) Roster(ctx context.Context, in *RosterInput) (*RosterOutput, error) {
	r, err := h.svc.RosterFor(ctx, sitestate.From(ctx).Calendar, in.Unit)
	if err != nil {
		return nil, err
	}
	out := &RosterOutput{}
	d := RosterDTO{
		ShiftName: r.ShiftName, Crew: string(r.Crew), Expected: r.Expected,
		Operators: make([]RosterOperatorDTO, len(r.Operators)), Others: make([]RosterOtherDTO, len(r.Others)),
		TimeZone: r.TimeZone, TzLabel: format.TZLabel(r.TimeZone),
	}
	for i, o := range r.Operators {
		d.Operators[i] = RosterOperatorDTO{
			ID: o.ID, Name: o.Name, EmployeeNo: o.EmployeeNo,
			PhotoUpdatedAt: timePtr(o.PhotoUpdatedAt), IsRoster: o.IsRoster,
		}
	}
	for i, o := range r.Others {
		d.Others[i] = RosterOtherDTO{
			ID: o.ID, Name: o.Name, EmployeeNo: o.EmployeeNo,
			PhotoUpdatedAt: timePtr(o.PhotoUpdatedAt), UnitID: o.UnitID,
		}
	}
	out.Body.Data = d
	return out, nil
}

// photoResponse is the old photoResponse through operator.WritePhoto.
func photoResponse(p *operator.Photo) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		operator.WritePhoto(w, p)
	}}
}

// RosterPhoto is GET /api/tablet/operators/{id}/photo?unit= (no session): only an operator on the unit's login list.
func (h *Handler) RosterPhoto(ctx context.Context, in *RosterPhotoInput) (*huma.StreamResponse, error) {
	p, err := h.svc.RosterPhoto(ctx, sitestate.From(ctx).Calendar, in.Unit, in.ID)
	if err != nil {
		return nil, err
	}
	return photoResponse(p), nil
}

// Photo is GET /api/tablet/photo: the photo of the session's operator (404 when none).
func (h *Handler) Photo(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	p, err := h.svc.Photo(ctx, auth.TabletFrom(ctx).OperatorID)
	if err != nil {
		return nil, err
	}
	return photoResponse(p), nil
}

// LoginInput is POST /api/tablet/login.
type LoginInput struct {
	Client string `header:"X-FMS-Client" doc:"Send \"android\" to get the session token in the body (Authorization: Bearer)."`
	Body   TabletLoginBody
}

// TabletLoginOutput is `ok(login(...))` with the session cookie.
type TabletLoginOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data TabletLoginDTO `json:"data"`
	}
}

// Login is POST /api/tablet/login (no session).
func (h *Handler) Login(ctx context.Context, in *LoginInput) (*TabletLoginOutput, error) {
	b := in.Body // Resolve has checked the three fields are set
	r, err := h.svc.Login(ctx, sitestate.From(ctx).Calendar, *b.UnitID, *b.OperatorID, *b.Pin)
	if err != nil {
		return nil, err
	}
	out := &TabletLoginOutput{}
	hdr := http.Header{}
	h.store.SetCookie(hdr, auth.KindTablet, r.Token)
	out.SetCookie = hdr.Get("Set-Cookie")
	out.Body.Data = TabletLoginDTO{
		UnitID:    r.UnitID,
		Operator:  TabletLoginOperatorDTO{ID: r.OperatorID, Name: r.OperatorName},
		SessionID: r.SessionID,
	}
	if strings.EqualFold(in.Client, AndroidClient) {
		out.Body.Data.Token = &r.Token
	}
	return out, nil
}

// LogoutInput carries the session token (cookie or Bearer, D-P4-4); logout needs no valid session.
type LogoutInput struct {
	Authorization string `header:"Authorization" doc:"Bearer <token> (Android); the web sends the fms_tablet cookie."`
	Cookie        string `cookie:"fms_tablet"`
}

// TabletLogoutOutput is `ok({ loggedOut: true })` with the delete cookie of session.destroy().
type TabletLogoutOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		Data TabletLogoutDTO `json:"data"`
	}
}

// Logout is POST /api/tablet/logout.
func (h *Handler) Logout(ctx context.Context, in *LogoutInput) (*TabletLogoutOutput, error) {
	owned, err := h.svc.Logout(ctx, auth.PickToken(in.Authorization, in.Cookie))
	if err != nil {
		return nil, err
	}
	out := &TabletLogoutOutput{}
	if owned {
		hdr := http.Header{}
		h.store.ClearCookie(hdr, auth.KindTablet)
		out.SetCookie = hdr.Get("Set-Cookie")
	}
	out.Body.Data = TabletLogoutDTO{LoggedOut: true}
	return out, nil
}
