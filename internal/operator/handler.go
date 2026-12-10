package operator

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Handler serves the Operator menu routes (M:operators/operators.controller.ts).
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

// OperatorCardDTO is one entry of the list, in the key order of the old object (the repository columns, with the two
// times as ISO strings).
type OperatorCardDTO struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	EmployeeNo     *string      `json:"employeeNo"`
	Crew           string       `json:"crew"`
	Role           string       `json:"role"`
	Title          *string      `json:"title"`
	IsActive       bool         `json:"isActive"`
	Units          *string      `json:"units" doc:"Default roster units of the operator, joined with a comma."`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
	UpdatedAt      *jsjson.Time `json:"updatedAt" doc:"Last change of the photo or the data (audit log), null when never changed."`
}

// OperatorListOutput is `ok(await service.list())`.
type OperatorListOutput struct {
	Body struct {
		Data []OperatorCardDTO `json:"data"`
	}
}

// List is GET /api/operators (access operators or master).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*OperatorListOutput, error) {
	cards, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &OperatorListOutput{}
	out.Body.Data = make([]OperatorCardDTO, len(cards))
	for i, c := range cards {
		out.Body.Data[i] = OperatorCardDTO{
			ID: c.ID, Name: c.Name, EmployeeNo: c.EmployeeNo, Crew: c.Crew, Role: c.Role, Title: c.Title,
			IsActive: c.IsActive, Units: c.Units, PhotoUpdatedAt: timePtr(c.PhotoUpdatedAt), UpdatedAt: timePtr(c.UpdatedAt),
		}
	}
	return out, nil
}

// OperatorIDDTO is `{ id }`.
type OperatorIDDTO struct {
	ID string `json:"id"`
}

// OperatorUpdateOutput is `ok({ id })`.
type OperatorUpdateOutput struct {
	Body struct {
		Data OperatorIDDTO `json:"data"`
	}
}

// Update is PATCH /api/operators/{id} (access master).
func (h *Handler) Update(ctx context.Context, in *ProfileInput) (*OperatorUpdateOutput, error) {
	if err := h.svc.UpdateProfile(ctx, in.ID, in.name, in.nik, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	out := &OperatorUpdateOutput{}
	out.Body.Data = OperatorIDDTO{ID: in.ID}
	return out, nil
}

// Photo is GET /api/operators/{id}/photo (any session): the image with a one-day private cache.
func (h *Handler) Photo(ctx context.Context, in *KeyInput) (*huma.StreamResponse, error) {
	p, err := h.svc.Photo(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		WritePhoto(w, p)
	}}, nil
}

// PhotoSavedDTO is `{ id, photoUpdatedAt }` of a photo write; photoUpdatedAt is null after a removal.
type PhotoSavedDTO struct {
	ID             string       `json:"id"`
	PhotoUpdatedAt *jsjson.Time `json:"photoUpdatedAt"`
}

// PhotoSavedOutput is `ok({ id, photoUpdatedAt })`.
type PhotoSavedOutput struct {
	Body struct {
		Data PhotoSavedDTO `json:"data"`
	}
}

func photoSavedOutput(r PhotoSaved) *PhotoSavedOutput {
	out := &PhotoSavedOutput{}
	out.Body.Data = PhotoSavedDTO{ID: r.ID, PhotoUpdatedAt: timePtr(r.UpdatedAt)}
	return out
}

// PhotoPutInput is PUT /api/operators/{id}/photo: the raw image is the body, its type the Content-Type.
type PhotoPutInput struct {
	KeyInput
	RawBody  []byte
	mime     string
	declared float64
}

// Resolve checks the key, then reads the two headers the old controller used: the type before any parameter
// (`;charset` cut, trimmed, case kept) and the declared length (an unreadable value counts as 0).
func (in *PhotoPutInput) Resolve(ctx huma.Context) []error {
	if errs := in.KeyInput.Resolve(ctx); errs != nil {
		return errs
	}
	mime, _, _ := strings.Cut(ctx.Header("Content-Type"), ";")
	in.mime = jsstr.Trim(mime)
	if n, err := strconv.ParseFloat(jsstr.Trim(ctx.Header("Content-Length")), 64); err == nil {
		in.declared = n
	}
	return nil
}

// PutPhoto is PUT /api/operators/{id}/photo (access master). A wrong type or a declared length over 200 KiB is refused
// before the body counts (the old controller did not read the body then); the real size is checked after.
func (h *Handler) PutPhoto(ctx context.Context, in *PhotoPutInput) (*PhotoSavedOutput, error) {
	size := int64(1)
	if in.declared > PhotoMaxBytes {
		size = PhotoMaxBytes + 1
	}
	if problem := PhotoProblem(in.mime, size); problem != "" {
		return nil, apperr.BadRequest(i18n.Tr(ctx, problem))
	}
	r, err := h.svc.PutPhoto(ctx, in.ID, in.mime, in.RawBody, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return photoSavedOutput(r), nil
}

// DeletePhoto is DELETE /api/operators/{id}/photo (access master).
func (h *Handler) DeletePhoto(ctx context.Context, in *KeyInput) (*PhotoSavedOutput, error) {
	r, err := h.svc.DeletePhoto(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return photoSavedOutput(r), nil
}
