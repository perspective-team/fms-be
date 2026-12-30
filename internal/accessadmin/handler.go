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

func accessOutput(d Data) *AccessOutput {
	dto := AccessDataDTO{
		Roles: make([]AccessRoleDTO, len(d.Roles)), Catalog: make([]AccessCatalogItemDTO, len(catalog)),
		Version: d.Version, UpdatedBy: d.UpdatedBy,
	}
	if d.UpdatedAt != nil {
		t := jsjson.Time(*d.UpdatedAt)
		dto.UpdatedAt = &t
	}
	for i, r := range d.Roles {
		dto.Roles[i] = AccessRoleDTO{
			ID: r.ID, Name: r.Name, BaseRole: r.ID, IsBuiltin: true, FullAccess: r.FullAccess, HomeKey: r.HomeKey,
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

// Get is GET /api/access (access `access`).
func (h *Handler) Get(ctx context.Context, _ *struct{}) (*AccessOutput, error) {
	d, err := h.svc.Get(ctx)
	if err != nil {
		return nil, err
	}
	return accessOutput(d), nil
}

// Save is PUT /api/access (access `access`).
func (h *Handler) Save(ctx context.Context, in *SaveInput) (*AccessOutput, error) {
	d, err := h.svc.Save(ctx, in.params, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return accessOutput(d), nil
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
			changes[j] = AccessRoleChangeDTO{Added: c.Added, HomeTo: c.HomeTo, RoleID: c.RoleID, Removed: c.Removed, HomeFrom: c.HomeFrom}
		}
		out.Body.Data[i] = AccessHistoryItemDTO{ID: r.ID, At: jsjson.Time(r.At), By: r.ByName, Action: "access_update", Changes: changes}
	}
	return out, nil
}
