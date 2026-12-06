package siteprofile

import (
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
)

const (
	contentTypeJSON = "application/json"
	layoutCache     = "private, max-age=300"
	// enumMessage is the Huma enum text httpx turns into zod's `Pilihan tidak valid: diharapkan salah satu dari "bka"|"wbn"`.
	enumMessage = `expected value to be one of "bka, wbn"`
)

// Handler serves the site profile routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Layout is GET /api/map/layout, open without a session like the old /map/* files (map of control room and tablet). The
// answer is the raw `NextResponse.json(layout(), { cache-control })` of layoutController: GeoJSON with no `{ data }`,
// because it is the URL of a MapLibre source.
func (h *Handler) Layout(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	b, err := h.svc.Layout(ctx)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hc huma.Context) {
		hc.SetHeader("Content-Type", contentTypeJSON)
		hc.SetHeader("Cache-Control", layoutCache)
		hc.SetStatus(http.StatusOK)
		_, _ = hc.BodyWriter().Write(b)
	}}, nil
}

// SiteProfileStatusOutput is `ok(status())`.
type SiteProfileStatusOutput struct {
	Body struct {
		Data SiteProfileStatus `json:"data"`
	}
}

// Get is GET /api/settings/site-profile (developer only, checked by the route middleware).
func (h *Handler) Get(ctx context.Context, _ *struct{}) (*SiteProfileStatusOutput, error) {
	st, err := h.svc.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := &SiteProfileStatusOutput{}
	out.Body.Data = st
	return out, nil
}

// SiteProfileSwitchBody is switchSiteProfileSchema: `{ profile }`, one of bka or wbn. The value is any JSON value that Resolve
// checks, because zod's enum says "invalid option" also for a wrong type (Huma would say "expected string").
type SiteProfileSwitchBody struct {
	Profile any `json:"profile,omitempty" doc:"Required. The profile to switch to: bka or wbn."`
}

// SwitchInput is POST /api/settings/site-profile.
type SwitchInput struct{ Body SiteProfileSwitchBody }

// Resolve reports a missing or unknown profile like the zod enum.
func (in *SwitchInput) Resolve(_ huma.Context) []error {
	if p, ok := in.Body.Profile.(string); !ok || !slices.Contains(Profiles, p) {
		// Value "" (a string) makes httpx quote the options, as zod does for a string input
		return []error{&huma.ErrorDetail{Location: "body.profile", Message: enumMessage, Value: ""}}
	}
	return nil
}

// Switch is POST /api/settings/site-profile: 202 with the new status.
func (h *Handler) Switch(ctx context.Context, in *SwitchInput) (*SiteProfileStatusOutput, error) {
	st, err := h.svc.RequestSwitch(ctx, in.Body.Profile.(string), auth.UserFrom(ctx).UserID) //nolint:forcetypeassert // Resolve checked it
	if err != nil {
		return nil, err
	}
	out := &SiteProfileStatusOutput{}
	out.Body.Data = st
	return out, nil
}
