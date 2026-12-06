package material

// Handlers of the material admin (M:materials/materials.controller.ts, R:materials/route.ts and [code]/route.ts).
// Auth runs first as route middleware (requireAccess before anything is read); then the input is checked in the order
// of the old controllers: the code in the URL, then the body (Resolve of each input type).

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// MaterialPayloadDTO is `{ modelId, payload }` of MaterialDto.payloads (S:material.ts:110).
type MaterialPayloadDTO struct {
	ModelID string     `json:"modelId"`
	Payload jsjson.Num `json:"payload"`
}

// MaterialUsageDTO is MaterialUsage (S:material.ts:90), key order of the type.
type MaterialUsageDTO struct {
	Fleets         int32    `json:"fleets"`
	ActiveFleetIDs []string `json:"activeFleetIds"`
	Geofences      int32    `json:"geofences"`
	Cycles         int32    `json:"cycles"`
	Cycles30d      int32    `json:"cycles30d"`
	Targets        int32    `json:"targets"`
}

// AdminMaterialDTO is MaterialDto (S:material.ts:99): the ten columns of MaterialDTO (the same keys and order), then
// the payloads of the material (by model id) and its usage.
type AdminMaterialDTO struct {
	MaterialDTO
	Payloads []MaterialPayloadDTO `json:"payloads"`
	Usage    MaterialUsageDTO     `json:"usage"`
}

// MaterialTruckModelDTO is TruckModelLite (S:material.ts:114).
type MaterialTruckModelDTO struct {
	ID    string `json:"id"`
	Brand string `json:"brand"`
	Model string `json:"model"`
}

// MaterialsListDTO is MaterialsResponse (S:material.ts:116).
type MaterialsListDTO struct {
	Materials   []AdminMaterialDTO      `json:"materials"`
	TruckModels []MaterialTruckModelDTO `json:"truckModels"`
}

// MaterialCodeDTO is `{ code }`, the answer of create, update and delete.
type MaterialCodeDTO struct {
	Code string `json:"code"`
}

// Handler serves the four material routes.
type Handler struct{ svc *AdminService }

// NewHandler returns a Handler on the admin service.
func NewHandler(svc *AdminService) *Handler { return &Handler{svc: svc} }

// MaterialListOutput is `ok(list())`.
type MaterialListOutput struct {
	Body struct {
		Data MaterialsListDTO `json:"data"`
	}
}

// List is GET /api/materials: any logged-in user (requireAccess() without a key).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*MaterialListOutput, error) {
	r, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &MaterialListOutput{}
	out.Body.Data = r
	return out, nil
}

// MaterialCodeOutput is `ok({ code })`.
type MaterialCodeOutput struct {
	Body struct {
		Data MaterialCodeDTO `json:"data"`
	}
}

func codeOutput(code string) *MaterialCodeOutput {
	out := &MaterialCodeOutput{}
	out.Body.Data = MaterialCodeDTO{Code: code}
	return out
}

// CreateRequest is POST /api/materials. The body is read raw (no contentType tag: Huma would then check it against
// its own schema, whose texts differ from zod's) and checked by Resolve, like parseJson(req, schema).
type CreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *CreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).create(r.RawBody)
	return errs
}

// Create is POST /api/materials: access `master`, answer 201 `{ data: { code } }`.
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*MaterialCodeOutput, error) {
	code, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// UpdateRequest is PATCH /api/materials/{code}.
type UpdateRequest struct {
	Code    string `path:"code" doc:"Material code: ^[A-Z][A-Z0-9_]{1,9}$, upper case as stored."`
	RawBody []byte
	in      PatchInput
}

// Resolve checks the code first (materialCodeParam.parse), then the body.
func (r *UpdateRequest) Resolve(ctx huma.Context) []error {
	z := newZod(ctx.Context())
	if errs := z.codeParam(r.Code); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.patch(r.RawBody)
	return errs
}

// Update is PATCH /api/materials/{code}: access `master`.
func (h *Handler) Update(ctx context.Context, in *UpdateRequest) (*MaterialCodeOutput, error) {
	code, err := h.svc.Update(ctx, in.Code, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}

// DeleteRequest is DELETE /api/materials/{code}.
type DeleteRequest struct {
	Code string `path:"code" doc:"Material code: ^[A-Z][A-Z0-9_]{1,9}$."`
}

// Resolve checks the code (materialCodeParam.parse).
func (r *DeleteRequest) Resolve(ctx huma.Context) []error {
	return newZod(ctx.Context()).codeParam(r.Code)
}

// Delete is DELETE /api/materials/{code}: access `master`.
func (h *Handler) Delete(ctx context.Context, in *DeleteRequest) (*MaterialCodeOutput, error) {
	code, err := h.svc.Remove(ctx, in.Code, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	return codeOutput(code), nil
}
