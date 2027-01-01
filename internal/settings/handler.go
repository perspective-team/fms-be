package settings

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Handler serves the Pengaturan routes. The access key `settings` is checked by the route middleware, before the body is read.
type Handler struct {
	svc  *Service
	core *auth.Core // the quick login switch, which counts for every site
}

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service, core *auth.Core) *Handler { return &Handler{svc: svc, core: core} }

// SettingsOutput is `ok(get())`, the answer of both GET and PUT.
type SettingsOutput struct {
	Body struct {
		Data SettingsView `json:"data"`
	}
}

// Get is GET /api/settings.
func (h *Handler) Get(ctx context.Context, _ *struct{}) (*SettingsOutput, error) {
	v, err := h.svc.Get(ctx)
	if err != nil {
		return nil, err
	}
	out := &SettingsOutput{}
	out.Body.Data = *v
	return out, nil
}

// SaveInput is PUT /api/settings.
type SaveInput struct{ Body SettingsSaveBody }

// Save is PUT /api/settings: the settings after the save.
func (h *Handler) Save(ctx context.Context, in *SaveInput) (*SettingsOutput, error) {
	v, err := h.svc.Save(ctx, &in.Body, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &SettingsOutput{}
	out.Body.Data = *v
	return out, nil
}

// QuickLogin is GET /api/settings/quick-login (developer).
func (h *Handler) QuickLogin(ctx context.Context, _ *struct{}) (*QuickLoginOutput, error) {
	q, err := h.core.QuickLogin(ctx)
	if err != nil {
		return nil, err
	}
	out := &QuickLoginOutput{}
	out.Body.Data = QuickLoginDTO{Enabled: q.Enabled, UpdatedBy: q.UpdatedBy}
	if q.UpdatedAt != nil {
		t := jsjson.Time(*q.UpdatedAt)
		out.Body.Data.UpdatedAt = &t
	}
	return out, nil
}

// SaveQuickLogin is PUT /api/settings/quick-login (developer).
func (h *Handler) SaveQuickLogin(ctx context.Context, in *QuickLoginInput) (*QuickLoginOutput, error) {
	if err := h.core.SetQuickLogin(ctx, in.Body.Enabled, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return h.QuickLogin(ctx, nil)
}
