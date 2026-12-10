package settings

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves the Pengaturan routes. The access key `settings` is checked by the route middleware, before the body is read.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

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
