package accessadmin

// Handlers of M:access/access.controller.ts. Every route runs behind the `access` middleware first, then reads its body,
// like the old controllers (requireAccess before parseJson).

import (
	"context"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Handler serves the access routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

func accessOutput(d Data, canEdit bool) *AccessOutput {
	dto := AccessDataDTO{
		Roles: make([]AccessRoleDTO, len(d.Roles)), Catalog: make([]AccessCatalogItemDTO, len(catalog)),
		Version: d.Version, UpdatedBy: d.UpdatedBy, CanEdit: canEdit,
	}
	if d.UpdatedAt != nil {
		t := jsjson.Time(*d.UpdatedAt)
		dto.UpdatedAt = &t
	}
	for i, r := range d.Roles {
		dto.Roles[i] = AccessRoleDTO{
			ID: r.ID, Name: r.Name, BaseRole: r.BaseRole, IsBuiltin: r.IsBuiltin, FullAccess: r.FullAccess, HomeKey: r.HomeKey,
			UserCount: r.UserCount, Keys: r.Keys,
		}
	}
	for i, c := range catalog {
		dto.Catalog[i] = AccessCatalogItemDTO{
			Key: c.Key, Group: c.Group, Label: c.Label, Description: c.Description, LockedTo: access.LockedTo(c.Key),
		}
	}
	out := &AccessOutput{}
	out.Body.Data = dto
	return out
}

// saved is the answer of every change: only a role manager gets this far.
func saved(d Data, err error) (*AccessOutput, error) {
	if err != nil {
		return nil, err
	}
	return accessOutput(d, true), nil
}

// Get is GET /api/access (access `access`).
func (h *Handler) Get(ctx context.Context, _ *struct{}) (*AccessOutput, error) {
	d, err := h.svc.Get(ctx)
	if err != nil {
		return nil, err
	}
	return accessOutput(d, access.CanManageRoles(auth.UserFrom(ctx).Role)), nil
}

// Save is PUT /api/access (role managers).
func (h *Handler) Save(ctx context.Context, in *SaveInput) (*AccessOutput, error) {
	return saved(h.svc.Save(ctx, in.params, auth.UserFrom(ctx).UserID))
}

// CreateRole is POST /api/access/roles (role managers).
func (h *Handler) CreateRole(ctx context.Context, in *RoleCreateInput) (*AccessOutput, error) {
	return saved(h.svc.CreateRole(ctx, in.fields, auth.UserFrom(ctx).UserID))
}

// UpdateRole is PATCH /api/access/roles/{id} (role managers).
func (h *Handler) UpdateRole(ctx context.Context, in *RoleUpdateInput) (*AccessOutput, error) {
	return saved(h.svc.UpdateRole(ctx, in.ID, in.name, in.baseRole, in.version, auth.UserFrom(ctx).UserID))
}

// DeleteRole is DELETE /api/access/roles/{id} (role managers).
func (h *Handler) DeleteRole(ctx context.Context, in *RoleDeleteInput) (*AccessOutput, error) {
	return saved(h.svc.DeleteRole(ctx, in.ID, auth.UserFrom(ctx).UserID))
}

// History is GET /api/access/history (access `access`).
func (h *Handler) History(ctx context.Context, _ *struct{}) (*AccessHistoryOutput, error) {
	rows, err := h.svc.History(ctx)
	if err != nil {
		return nil, err
	}
	out := &AccessHistoryOutput{}
	out.Body.Data = make([]AccessHistoryItemDTO, len(rows))
	for i, r := range rows {
		changes := make([]AccessRoleChangeDTO, len(r.Changes))
		for j, c := range r.Changes {
			changes[j] = AccessRoleChangeDTO(c)
		}
		item := AccessHistoryItemDTO{ID: r.ID, At: jsjson.Time(r.At), By: r.ByName, Action: r.Action, RoleName: r.Name, Changes: changes}
		if r.Name != nil && *r.Name != "" && r.BaseRole != "" && r.PreviousName != "" && r.PreviousBaseRole != "" {
			item.RoleEdit = &AccessRoleEditDTO{
				Name: *r.Name, BaseRole: r.BaseRole, PreviousName: r.PreviousName, PreviousBaseRole: r.PreviousBaseRole,
			}
		}
		out.Body.Data[i] = item
	}
	return out, nil
}
