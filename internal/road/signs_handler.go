package road

// Handlers of the road sign routes (M:roads/roads.controller.ts:77-110, R:site/road-signs). Auth runs first as route
// middleware (requireAccess('site_editor') before anything is read); then the input is checked in the order of the old
// controllers: the id in the URL, then the body (Resolve of each input type). The preview reads a multipart body by
// hand because the old controller's texts and codes (DXF_TOO_BIG, "Pilih file DXF dulu.") differ from Huma's.

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// dxfMaxBytes is DXF_MAX_BYTES: the largest DXF file (bytes).
const dxfMaxBytes = 5 * 1024 * 1024

// Names of the multipart fields of the preview.
const (
	formFile = "file"
	formEPSG = "epsg"
)

// The DTO names are unique across the api on purpose: Huma names a schema after its Go type and panics on a clash.

// RoadSignCreatedDTO is `{ id, segmentId, offsetM }` of createSign.
type RoadSignCreatedDTO struct {
	ID        string     `json:"id"`
	SegmentID string     `json:"segmentId"`
	OffsetM   jsjson.Num `json:"offsetM"`
}

// RoadSignCreatedOutput is `ok({ id, segmentId, offsetM }, 201)`.
type RoadSignCreatedOutput struct {
	Body struct {
		Data RoadSignCreatedDTO `json:"data"`
	}
}

// RoadSignIDDTO is `{ id }` of an update or a delete.
type RoadSignIDDTO struct {
	ID string `json:"id"`
}

// RoadSignIDOutput is `ok({ id })`.
type RoadSignIDOutput struct {
	Body struct {
		Data RoadSignIDDTO `json:"data"`
	}
}

// RoadSignPreviewRowDTO is a PreviewRow of dxf-import.service.ts, in the key order of the object literal.
type RoadSignPreviewRowDTO struct {
	N             int         `json:"n"`
	Kind          string      `json:"kind" enum:"sign,sta"`
	Block         *string     `json:"block"`
	SignType      *string     `json:"signType"`
	SpeedLimitKmh *int        `json:"speedLimitKmh"`
	Label         *string     `json:"label"`
	Text          *string     `json:"text" doc:"The nearest CAD text within 10 m as it is in the file."`
	Lon           jsjson.Num  `json:"lon"`
	Lat           jsjson.Num  `json:"lat"`
	SegmentID     *string     `json:"segmentId"`
	Road          *string     `json:"road"`
	DistM         *jsjson.Num `json:"distM"`
	Status        string      `json:"status" enum:"ok,far,unmapped,no_limit" doc:"far: more than 30 m from an active road; unmapped: a block without a sign type; no_limit: a speed limit without a number."`
}

// RoadSignPreviewBlockDTO is one CAD block of the file: `{ block, signType, count }`.
type RoadSignPreviewBlockDTO struct {
	Block    string  `json:"block"`
	SignType *string `json:"signType"`
	Count    int     `json:"count"`
}

// RoadSignPreviewDTO is a Preview: `{ rows, blocks, skipped, outside }`.
type RoadSignPreviewDTO struct {
	Rows    []RoadSignPreviewRowDTO   `json:"rows"`
	Blocks  []RoadSignPreviewBlockDTO `json:"blocks"`
	Skipped int                       `json:"skipped"`
	Outside bool                      `json:"outside" doc:"True when no row is within 2000 m of the site centre: the coordinate system is probably wrong."`
}

// RoadSignPreviewOutput is `ok(preview)`.
type RoadSignPreviewOutput struct {
	Body struct {
		Data RoadSignPreviewDTO `json:"data"`
	}
}

// RoadSignImportedDTO is `{ batch, ids }` of importDxf.
type RoadSignImportedDTO struct {
	Batch string   `json:"batch" doc:"DXF-yyyyMMddHHmmss in the site time zone."`
	IDs   []string `json:"ids"`
}

// RoadSignImportedOutput is `ok({ batch, ids }, 201)`.
type RoadSignImportedOutput struct {
	Body struct {
		Data RoadSignImportedDTO `json:"data"`
	}
}

// SignHandler serves the five road sign routes.
type SignHandler struct{ svc *SignService }

// NewSignHandler returns a SignHandler on the service.
func NewSignHandler(svc *SignService) *SignHandler { return &SignHandler{svc: svc} }

// SignCreateInput is POST /api/site/road-signs. The body is read raw and checked by Resolve like parseJson(req,
// createSignSchema).
type SignCreateInput struct {
	RawBody []byte
	in      signCreate
}

// Resolve parses the body (400 for a body that is not JSON, VALIDATION for the first zod issue).
func (r *SignCreateInput) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newSignZod(ctx.Context()).create(r.RawBody)
	return errs
}

// Create is POST /api/site/road-signs: access `site_editor`, answer 201.
func (h *SignHandler) Create(ctx context.Context, in *SignCreateInput) (*RoadSignCreatedOutput, error) {
	c, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &RoadSignCreatedOutput{}
	out.Body.Data = RoadSignCreatedDTO{ID: c.ID, SegmentID: c.SegmentID, OffsetM: jsjson.Num(c.OffsetM)}
	return out, nil
}

// SignPatchInput is PATCH /api/site/road-signs/{id}.
type SignPatchInput struct {
	ID      string `path:"id" doc:"Sign id, RS- and four digits."`
	RawBody []byte
	in      signPatch
}

// Resolve checks the id first (signIdSchema.parse, evaluated before the body in the old call), then the body.
func (r *SignPatchInput) Resolve(ctx huma.Context) []error {
	z := newSignZod(ctx.Context())
	if errs := z.signID(r.ID); errs != nil {
		return errs
	}
	var errs []error
	r.in, errs = z.patch(r.RawBody)
	return errs
}

func signIDOutput(id string) *RoadSignIDOutput {
	out := &RoadSignIDOutput{}
	out.Body.Data = RoadSignIDDTO{ID: id}
	return out
}

// Update is PATCH /api/site/road-signs/{id}: access `site_editor`.
func (h *SignHandler) Update(ctx context.Context, in *SignPatchInput) (*RoadSignIDOutput, error) {
	if err := h.svc.Update(ctx, in.ID, in.in, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return signIDOutput(in.ID), nil
}

// SignDeleteInput is DELETE /api/site/road-signs/{id}.
type SignDeleteInput struct {
	ID string `path:"id" doc:"Sign id, RS- and four digits."`
}

// Resolve checks the id (signIdSchema.parse).
func (r *SignDeleteInput) Resolve(ctx huma.Context) []error {
	return newSignZod(ctx.Context()).signID(r.ID)
}

// Delete is DELETE /api/site/road-signs/{id}: access `site_editor`.
func (h *SignHandler) Delete(ctx context.Context, in *SignDeleteInput) (*RoadSignIDOutput, error) {
	if err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return signIDOutput(in.ID), nil
}

// SignPreviewInput is POST /api/site/road-signs/import/preview: a multipart body with the fields file and epsg.
type SignPreviewInput struct {
	RawBody     []byte
	contentType string
}

// Resolve keeps the Content-Type (it carries the multipart boundary); the body is read by the handler.
func (r *SignPreviewInput) Resolve(ctx huma.Context) []error {
	r.contentType = ctx.Header("Content-Type")
	return nil
}

// dxfForm is what the preview reads of the form: the first `file` entry (isFile when it is a real file part), and the
// first `epsg` entry.
type dxfForm struct {
	hasFile, fileIsFile bool
	file                []byte
	epsg                *string
	epsgIsFile          bool
}

// readDxfForm is `await req.formData().catch(() => null)` and the two get() calls: a body that is not a readable
// multipart form is no form at all (the file is then missing).
func readDxfForm(contentType string, body []byte) dxfForm {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return dxfForm{}
	}
	var f dxfForm
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	seenEPSG := false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return f
		}
		if err != nil {
			return dxfForm{}
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return dxfForm{}
		}
		_, disp, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		_, isFile := disp["filename"]
		switch part.FormName() {
		case formFile:
			if !f.hasFile {
				f.hasFile, f.fileIsFile, f.file = true, isFile, data
			}
		case formEPSG:
			if !seenEPSG {
				seenEPSG, f.epsgIsFile = true, isFile
				s := string(data)
				f.epsg = &s
			}
		}
	}
}

// fileText is `await file.text()`: UTF-8 decoded, a leading BOM dropped, bad bytes replaced.
// shortcut: strings.ToValidUTF8 replaces a run of bad bytes with one U+FFFD, the Blob decoder one per byte; it only
// changes a label that had invalid UTF-8.
func fileText(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "�")
}

func dxfPreviewDTO(p DxfPreview) RoadSignPreviewDTO {
	d := RoadSignPreviewDTO{
		Rows: make([]RoadSignPreviewRowDTO, len(p.Rows)), Blocks: make([]RoadSignPreviewBlockDTO, len(p.Blocks)),
		Skipped: p.Skipped, Outside: p.Outside,
	}
	for i, r := range p.Rows {
		row := RoadSignPreviewRowDTO{
			N: r.N, Kind: r.Kind, Block: r.Block, SignType: r.SignType, SpeedLimitKmh: r.SpeedLimitKmh, Label: r.Label,
			Text: r.Text, Lon: jsjson.Num(r.Lon), Lat: jsjson.Num(r.Lat), SegmentID: r.SegmentID, Road: r.Road, Status: r.Status,
		}
		if r.DistM != nil {
			v := jsjson.Num(*r.DistM)
			row.DistM = &v
		}
		d.Rows[i] = row
	}
	for i, b := range p.Blocks {
		d.Blocks[i] = RoadSignPreviewBlockDTO(b)
	}
	return d
}

// Preview is POST /api/site/road-signs/import/preview: access `site_editor`. The checks run in the old order: the file
// is there (400 BAD_REQUEST), at most 5 MB (413 DXF_TOO_BIG), then the coordinate system.
func (h *SignHandler) Preview(ctx context.Context, in *SignPreviewInput) (*RoadSignPreviewOutput, error) {
	form := readDxfForm(in.contentType, in.RawBody)
	if !form.hasFile || !form.fileIsFile {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Pilih file DXF dulu."))
	}
	if len(form.file) > dxfMaxBytes {
		return nil, apperr.New(apperr.CodeDxfTooBig, i18n.Tr(ctx, "File lebih dari 5 MB."), nil)
	}
	epsg, errs := newSignZod(ctx).epsg(form.epsg, form.epsgIsFile)
	if errs != nil {
		return nil, signValidation(ctx, errs)
	}
	p, err := h.svc.PreviewDxf(ctx, fileText(form.file), epsg)
	if err != nil {
		return nil, err
	}
	out := &RoadSignPreviewOutput{}
	out.Body.Data = dxfPreviewDTO(p)
	return out, nil
}

// SignImportInput is POST /api/site/road-signs/import.
type SignImportInput struct {
	RawBody []byte
	items   []importItem
}

// Resolve parses the body (importSchema).
func (r *SignImportInput) Resolve(ctx huma.Context) []error {
	var errs []error
	r.items, errs = newSignZod(ctx.Context()).importBody(r.RawBody)
	return errs
}

// Import is POST /api/site/road-signs/import: access `site_editor`, answer 201.
func (h *SignHandler) Import(ctx context.Context, in *SignImportInput) (*RoadSignImportedOutput, error) {
	r, err := h.svc.ImportDxf(ctx, in.items, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &RoadSignImportedOutput{}
	out.Body.Data = RoadSignImportedDTO(r)
	return out, nil
}
