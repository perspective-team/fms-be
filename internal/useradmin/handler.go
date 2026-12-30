package useradmin

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves /api/users (M:users/users.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func caller(ctx context.Context) string { return auth.SessionFrom(ctx).Account.ID }

func changed(row UserAdminRowDTO, err error) (*UserChangedOutput, error) {
	if err != nil {
		return nil, err
	}
	out := &UserChangedOutput{}
	out.Body.Data.User = row
	return out, nil
}

// secret is an answer with a temporary password: no browser or proxy may keep it.
func secret(d UserPasswordDTO, err error) (*UserPasswordOutput, error) {
	if err != nil {
		return nil, err
	}
	out := &UserPasswordOutput{CacheControl: "no-store"}
	out.Body.Data = d
	return out, nil
}

// List is GET /api/users.
func (h *Handler) List(ctx context.Context, _ *struct{}) (*UsersOutput, error) {
	d, err := h.svc.List(ctx, caller(ctx))
	if err != nil {
		return nil, err
	}
	out := &UsersOutput{}
	out.Body.Data = d
	return out, nil
}

// Create is POST /api/users.
func (h *Handler) Create(ctx context.Context, in *UserCreateInput) (*UserPasswordOutput, error) {
	return secret(h.svc.Create(ctx, caller(ctx), in.user))
}

// Grant is PUT /api/users/{id}/sites/{siteId}.
func (h *Handler) Grant(ctx context.Context, in *UserGrantInput) (*UserChangedOutput, error) {
	return changed(h.svc.SetGrant(ctx, caller(ctx), in.ID, in.SiteID, in.Body.RoleID, in.Body.IsActive))
}

// Status is PUT /api/users/{id}/status.
func (h *Handler) Status(ctx context.Context, in *UserStatusInput) (*UserChangedOutput, error) {
	return changed(h.svc.SetStatus(ctx, caller(ctx), in.ID, *in.Body.IsActive))
}

// GlobalRole is PUT /api/users/{id}/global-role.
func (h *Handler) GlobalRole(ctx context.Context, in *UserGlobalRoleInput) (*UserChangedOutput, error) {
	return changed(h.svc.SetGlobalRole(ctx, caller(ctx), in.ID, in.Body.GlobalRole))
}

// Password is POST /api/users/{id}/password.
func (h *Handler) Password(ctx context.Context, in *UserIDInput) (*UserPasswordOutput, error) {
	return secret(h.svc.ResetPassword(ctx, caller(ctx), in.ID))
}
