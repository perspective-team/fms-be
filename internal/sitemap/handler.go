package sitemap

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

const noStore = "no-store"

// nums is a box as JS numbers; nil stays null.
func nums(b []float64) []jsjson.Num {
	if b == nil {
		return nil
	}
	out := make([]jsjson.Num, len(b))
	for i, v := range b {
		out[i] = jsjson.Num(v)
	}
	return out
}

// overlayJSON is stored GeoJSON of an overlay, written as it is (jsonb from the DB, already valid JSON).
type overlayJSON struct{ b []byte }

// MarshalJSON writes the stored JSON.
func (r overlayJSON) MarshalJSON() ([]byte, error) {
	if len(r.b) == 0 {
		return []byte("null"), nil
	}
	return r.b, nil
}

// Handler serves the base map routes (M:site-map/basemap.controller.ts).
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// BasemapDTO is one row of the list, key order of `{...row, errorMessage, outsideSite}` (the repository columns
// without sourceBytes and partsTotal).
type BasemapDTO struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	SourceName   string       `json:"sourceName"`
	SourceKind   string       `json:"sourceKind"`
	Status       string       `json:"status"`
	ErrorCode    *string      `json:"errorCode"`
	Bounds       []jsjson.Num `json:"bounds"`
	MinZoom      *int16       `json:"minZoom"`
	MaxZoom      *int16       `json:"maxZoom"`
	TilesBytes   *int64       `json:"tilesBytes"`
	IsActive     bool         `json:"isActive"`
	CreatedBy    string       `json:"createdBy"`
	CreatedAt    jsjson.Time  `json:"createdAt"`
	ProcessedAt  *jsjson.Time `json:"processedAt"`
	ErrorMessage *string      `json:"errorMessage"`
	OutsideSite  bool         `json:"outsideSite"`
}

// BasemapListOutput is `{ data: list() }` with Cache-Control no-store.
type BasemapListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data []BasemapDTO `json:"data"`
	}
}

// List is GET /api/site/basemaps (site_editor).
func (h *Handler) List(ctx context.Context, _ *struct{}) (*BasemapListOutput, error) {
	rows, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &BasemapListOutput{CacheControl: noStore}
	out.Body.Data = make([]BasemapDTO, len(rows))
	for i, r := range rows {
		var processed *jsjson.Time
		if r.ProcessedAt != nil {
			p := jsjson.Time(*r.ProcessedAt)
			processed = &p
		}
		out.Body.Data[i] = BasemapDTO{
			ID: r.ID, Name: r.Name, SourceName: r.SourceName, SourceKind: r.SourceKind, Status: r.Status,
			ErrorCode: r.ErrorCode, Bounds: nums(r.Bounds), MinZoom: r.MinZoom, MaxZoom: r.MaxZoom, TilesBytes: r.TilesBytes,
			IsActive: r.IsActive, CreatedBy: r.CreatedBy, CreatedAt: jsjson.Time(r.CreatedAt), ProcessedAt: processed,
			ErrorMessage: r.ErrorMessage, OutsideSite: r.OutsideSite,
		}
	}
	return out, nil
}

// BasemapCreateRequest is POST /api/site/basemaps: the JSON body read raw and parsed with zod's texts.
type BasemapCreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *BasemapCreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = parseCreate(ctx.Context(), r.RawBody)
	return errs
}

// BasemapUploadDTO is `{ id, partSize, partsTotal }`.
type BasemapUploadDTO struct {
	ID         string `json:"id"`
	PartSize   int    `json:"partSize"`
	PartsTotal int    `json:"partsTotal"`
}

// BasemapCreateOutput is `ok(..., 201)`.
type BasemapCreateOutput struct {
	Body struct {
		Data BasemapUploadDTO `json:"data"`
	}
}

// Create is POST /api/site/basemaps (site_editor): start an upload.
func (h *Handler) Create(ctx context.Context, in *BasemapCreateRequest) (*BasemapCreateOutput, error) {
	u, err := h.svc.CreateUpload(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &BasemapCreateOutput{}
	out.Body.Data = BasemapUploadDTO{ID: u.ID, PartSize: PartSize, PartsTotal: u.PartsTotal}
	return out, nil
}

// BasemapIDInput is a route with the base map id (checked by checkID before this is read).
type BasemapIDInput struct {
	ID string `path:"id" doc:"Base map id, BM- and at least 4 digits."`
}

// BasemapPartInput is PUT /api/site/basemaps/{id}/parts/{n}: the raw bytes of part n (checked by checkPart first).
type BasemapPartInput struct {
	ID      string `path:"id" doc:"Base map id."`
	N       string `path:"n" doc:"Part number, 1 to 128."`
	RawBody []byte
}

// BasemapReceivedDTO is `{ received }`: the part numbers on the server, ascending.
type BasemapReceivedDTO struct {
	Received []int `json:"received"`
}

// BasemapPartOutput is `ok({ received })`.
type BasemapPartOutput struct {
	Body struct {
		Data BasemapReceivedDTO `json:"data"`
	}
}

// PutPart is PUT /api/site/basemaps/{id}/parts/{n} (site_editor).
func (h *Handler) PutPart(ctx context.Context, in *BasemapPartInput) (*BasemapPartOutput, error) {
	n, _ := parsePartNo(in.N) // checked by checkPart
	got, err := h.svc.PutPart(ctx, in.ID, n, in.RawBody)
	if err != nil {
		return nil, err
	}
	out := &BasemapPartOutput{}
	out.Body.Data = BasemapReceivedDTO{Received: got}
	return out, nil
}

// BasemapQueuedDTO is `{ id, status: 'queued' }`.
type BasemapQueuedDTO struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// BasemapCompleteOutput is `ok({ id, status })`.
type BasemapCompleteOutput struct {
	Body struct {
		Data BasemapQueuedDTO `json:"data"`
	}
}

// Complete is POST /api/site/basemaps/{id}/complete (site_editor).
func (h *Handler) Complete(ctx context.Context, in *BasemapIDInput) (*BasemapCompleteOutput, error) {
	if err := h.svc.CompleteUpload(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	out := &BasemapCompleteOutput{}
	out.Body.Data = BasemapQueuedDTO{ID: in.ID, Status: StatusQueued}
	return out, nil
}

// BasemapIDDTO is `{ id }`.
type BasemapIDDTO struct {
	ID string `json:"id"`
}

// BasemapIDOutput is `ok({ id })`.
type BasemapIDOutput struct {
	Body struct {
		Data BasemapIDDTO `json:"data"`
	}
}

func idOutput(id string) *BasemapIDOutput {
	out := &BasemapIDOutput{}
	out.Body.Data = BasemapIDDTO{ID: id}
	return out
}

// Activate is POST /api/site/basemaps/{id}/activate (site_editor).
func (h *Handler) Activate(ctx context.Context, in *BasemapIDInput) (*BasemapIDOutput, error) {
	if err := h.svc.Activate(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// Deactivate is POST /api/site/basemaps/{id}/deactivate (site_editor).
func (h *Handler) Deactivate(ctx context.Context, in *BasemapIDInput) (*BasemapIDOutput, error) {
	if err := h.svc.Deactivate(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// Delete is DELETE /api/site/basemaps/{id} (site_editor).
func (h *Handler) Delete(ctx context.Context, in *BasemapIDInput) (*BasemapIDOutput, error) {
	if err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// ActiveBasemapDTO is ActiveBasemap.
type ActiveBasemapDTO struct {
	ID      string       `json:"id"`
	Version int64        `json:"version"`
	Bounds  []jsjson.Num `json:"bounds"`
	MinZoom int16        `json:"minZoom"`
	MaxZoom int16        `json:"maxZoom"`
}

// SiteOverlayDTO is OverlayFeatureCollection; data is the stored GeoJSON, sent as it is.
type SiteOverlayDTO struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Data overlayJSON `json:"data"`
}

// SiteMapDTO is SiteMapData.
type SiteMapDTO struct {
	Basemap  *ActiveBasemapDTO `json:"basemap"`
	Overlays []SiteOverlayDTO  `json:"overlays"`
}

// SiteMapOutput is `{ data: siteMap() }` with Cache-Control no-store.
type SiteMapOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data SiteMapDTO `json:"data"`
	}
}

// SiteMap is GET /api/site/map (any login) and GET /api/tablet/map (tablet session).
func (h *Handler) SiteMap(ctx context.Context, _ *struct{}) (*SiteMapOutput, error) {
	bm, ov, err := h.svc.SiteMap(ctx)
	if err != nil {
		return nil, err
	}
	out := &SiteMapOutput{CacheControl: noStore}
	if bm != nil {
		out.Body.Data.Basemap = &ActiveBasemapDTO{ID: bm.ID, Version: bm.Version, Bounds: nums(bm.Bounds), MinZoom: bm.MinZoom, MaxZoom: bm.MaxZoom}
	}
	out.Body.Data.Overlays = make([]SiteOverlayDTO, len(ov))
	for i, o := range ov {
		out.Body.Data.Overlays[i] = SiteOverlayDTO{ID: o.ID, Name: o.Name, Data: overlayJSON{o.Data}}
	}
	return out, nil
}
