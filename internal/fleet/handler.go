package fleet

// Handlers of Setting fleet (M:fleets/fleets.controller.ts, R:fleets/**, and fleetsController of M:site). Auth runs first
// as route middleware (requireAccess before anything is read); then the input is checked in the order of the old
// controllers: the id in the URL, then the body (Resolve of each request type).

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
)

const noStore = "no-store"

// Handler serves the Setting fleet routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// FleetListOutput is `ok(await fleets())` of GET /api/fleets.
type FleetListOutput struct {
	Body struct {
		Data []FleetPlainDTO `json:"data"`
	}
}

// List is GET /api/fleets: any logged-in user (requireAccess() without a key).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*FleetListOutput, error) {
	rows, err := h.svc.Plain(ctx)
	if err != nil {
		return nil, err
	}
	out := &FleetListOutput{}
	out.Body.Data = rows
	return out, nil
}

// FleetSettingOutput is the raw `NextResponse.json({ data }, no-store)` of settingController.
type FleetSettingOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data FleetSettingDTO `json:"data"`
	}
}

// Setting is GET /api/fleets/setting.
func (h *Handler) Setting(ctx context.Context, _ *struct{}) (*FleetSettingOutput, error) {
	s, err := h.svc.Setting(ctx)
	if err != nil {
		return nil, err
	}
	out := &FleetSettingOutput{CacheControl: noStore}
	out.Body.Data = s
	return out, nil
}

// FleetPreviewOutput is `ok(await previewFleet(...))`.
type FleetPreviewOutput struct {
	Body struct {
		Data FleetPreviewDTO `json:"data"`
	}
}

// FleetPreviewRequest is POST /api/fleets/preview. The body is read raw (no contentType tag: Huma would then check it
// against its own schema, whose texts differ from zod's) and checked by Resolve, like parseJson(req, schema).
type FleetPreviewRequest struct {
	RawBody []byte
	in      PreviewInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *FleetPreviewRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).preview(r.RawBody)
	return errs
}

// Preview is POST /api/fleets/preview.
func (h *Handler) Preview(ctx context.Context, in *FleetPreviewRequest) (*FleetPreviewOutput, error) {
	p, err := h.svc.Preview(ctx, in.in)
	if err != nil {
		return nil, err
	}
	out := &FleetPreviewOutput{}
	out.Body.Data = p
	return out, nil
}

// FleetSaveOutput is `ok(await createFleet(...), 201)` and `ok(await updateFleet(...))`.
type FleetSaveOutput struct {
	Body struct {
		Data FleetSaveResultDTO `json:"data"`
	}
}

func saveOutput(r FleetSaveResultDTO) *FleetSaveOutput {
	out := &FleetSaveOutput{}
	out.Body.Data = r
	return out
}

// FleetCreateRequest is POST /api/fleets.
type FleetCreateRequest struct {
	RawBody []byte
	in      DraftInput
}

// Resolve parses the body.
func (r *FleetCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).draft(r.RawBody)
	return errs
}

// Create is POST /api/fleets: access `dispatch`, answer 201.
func (h *Handler) Create(ctx context.Context, in *FleetCreateRequest) (*FleetSaveOutput, error) {
	r, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return saveOutput(r), nil
}

// FleetUpdateRequest is PATCH /api/fleets/{id}.
type FleetUpdateRequest struct {
	ID      string `path:"id" doc:"Fleet id, for example F2 (^F\\d{1,3}$)."`
	RawBody []byte
	in      UpdateInput
}

// Resolve checks the id first (fleetIdSchema.parse), then the body.
func (r *FleetUpdateRequest) Resolve(ctx huma.Context) []error {
	z := newZod(ctx.Context())
	if errs := z.fleetIDParam(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.update(r.RawBody)
	return errs
}

// Update is PATCH /api/fleets/{id}: access `dispatch`.
func (h *Handler) Update(ctx context.Context, in *FleetUpdateRequest) (*FleetSaveOutput, error) {
	r, err := h.svc.Update(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return saveOutput(r), nil
}

// FleetDeleteOutput is `ok(await deleteFleet(...))`.
type FleetDeleteOutput struct {
	Body struct {
		Data FleetIDDTO `json:"data"`
	}
}

// FleetDeleteRequest is DELETE /api/fleets/{id}.
type FleetDeleteRequest struct {
	ID string `path:"id" doc:"Fleet id, for example F6 (^F\\d{1,3}$)."`
}

// Resolve checks the id (fleetIdSchema.parse).
func (r *FleetDeleteRequest) Resolve(ctx huma.Context) []error {
	return newZod(ctx.Context()).fleetIDParam(r.ID)
}

// Delete is DELETE /api/fleets/{id}: access `dispatch`.
func (h *Handler) Delete(ctx context.Context, in *FleetDeleteRequest) (*FleetDeleteOutput, error) {
	r, err := h.svc.Delete(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &FleetDeleteOutput{}
	out.Body.Data = r
	return out, nil
}
