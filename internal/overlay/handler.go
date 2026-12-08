package overlay

// Handlers of the overlay routes (M:site-map/overlay.controller.ts, R:site/overlays). Auth runs first as route
// middleware (requireAccess('site_editor')), then the Content-Length guard of preview and create, then the input in
// the old order: PATCH reads the body before the id (updateController), DELETE only the id.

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

// Size limits of the controller.
const (
	MaxBytes       = 20 * 1024 * 1024 // MAX_OVERLAY_BYTES: the largest DXF, and the largest create body
	multipartSlack = 1024 * 1024      // MULTIPART_SLACK: room for the boundaries and the epsg field
	formFile       = "file"
	formEpsg       = "epsg"
	noStore        = "no-store"
)

// The DTO names are prefixed: Huma names a schema after its Go type and panics on a clash.

// OverlayRowDTO is an OverlayRow, in the column order of COLS.
type OverlayRowDTO struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	SourceName string        `json:"sourceName"`
	Epsg       int           `json:"epsg"`
	LineCount  int           `json:"lineCount"`
	PointCount int           `json:"pointCount"`
	ElevMin    *jsjson.Num   `json:"elevMin"`
	ElevMax    *jsjson.Num   `json:"elevMax"`
	Bounds     [4]jsjson.Num `json:"bounds" doc:"[west, south, east, north]"`
	IsVisible  bool          `json:"isVisible"`
	CreatedBy  string        `json:"createdBy"`
	CreatedAt  jsjson.Time   `json:"createdAt"`
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

func bounds(b [4]float64) [4]jsjson.Num {
	return [4]jsjson.Num{jsjson.Num(b[0]), jsjson.Num(b[1]), jsjson.Num(b[2]), jsjson.Num(b[3])}
}

func rowDTO(r Row) OverlayRowDTO {
	return OverlayRowDTO{
		ID: r.ID, Name: r.Name, SourceName: r.SourceName, Epsg: r.Epsg, LineCount: r.LineCount, PointCount: r.PointCount,
		ElevMin: numPtr(r.ElevMin), ElevMax: numPtr(r.ElevMax), Bounds: bounds(r.Bounds), IsVisible: r.IsVisible,
		CreatedBy: r.CreatedBy, CreatedAt: jsjson.Time(r.CreatedAt),
	}
}

// OverlayElevDTO is `properties` of a feature: `{ elev }`.
type OverlayElevDTO struct {
	Elev *jsjson.Num `json:"elev"`
}

// OverlayGeometryDTO is a LineString (coordinates [[lon, lat], ...]) or a Point (coordinates [lon, lat]).
type OverlayGeometryDTO struct {
	Type        string `json:"type" enum:"LineString,Point"`
	Coordinates any    `json:"coordinates"`
}

func geometryDTO(g Geometry) OverlayGeometryDTO {
	if g.Type == geomPoint {
		c := g.Coords[0]
		return OverlayGeometryDTO{Type: g.Type, Coordinates: [2]jsjson.Num{jsjson.Num(c[0]), jsjson.Num(c[1])}}
	}
	cs := make([][2]jsjson.Num, len(g.Coords))
	for i, c := range g.Coords {
		cs[i] = [2]jsjson.Num{jsjson.Num(c[0]), jsjson.Num(c[1])}
	}
	return OverlayGeometryDTO{Type: g.Type, Coordinates: cs}
}

// OverlayFeatureDTO is a feature built by the preview: `{ type, properties, geometry }`.
type OverlayFeatureDTO struct {
	Type       string             `json:"type" enum:"Feature"`
	Properties OverlayElevDTO     `json:"properties"`
	Geometry   OverlayGeometryDTO `json:"geometry"`
}

// OverlayDataDTO is the preview's FeatureCollection.
type OverlayDataDTO struct {
	Type     string              `json:"type" enum:"FeatureCollection"`
	Features []OverlayFeatureDTO `json:"features"`
}

// OverlayPreviewDTO is an OverlayPreview: `{ name, epsg, ...summary, layers, outsideSite, suggestedEpsg, data }`.
type OverlayPreviewDTO struct {
	Name          string         `json:"name"`
	Epsg          int            `json:"epsg"`
	LineCount     int            `json:"lineCount"`
	PointCount    int            `json:"pointCount"`
	ElevMin       *jsjson.Num    `json:"elevMin"`
	ElevMax       *jsjson.Num    `json:"elevMax"`
	Bounds        [4]jsjson.Num  `json:"bounds"`
	Layers        []string       `json:"layers"`
	OutsideSite   bool           `json:"outsideSite"`
	SuggestedEpsg *int           `json:"suggestedEpsg" doc:"Another UTM zone that puts the design inside the site, set only when outsideSite."`
	Data          OverlayDataDTO `json:"data"`
}

func previewDTO(p Preview) OverlayPreviewDTO {
	d := OverlayPreviewDTO{
		Name: p.Name, Epsg: p.Epsg, LineCount: p.Sum.LineCount, PointCount: p.Sum.PointCount,
		ElevMin: numPtr(p.Sum.ElevMin), ElevMax: numPtr(p.Sum.ElevMax), Bounds: bounds(p.Sum.Bounds), Layers: p.Layers,
		OutsideSite: p.OutsideSite, SuggestedEpsg: p.SuggestedEpsg,
		Data: OverlayDataDTO{Type: typeFC, Features: make([]OverlayFeatureDTO, len(p.Features))},
	}
	if d.Layers == nil {
		d.Layers = []string{}
	}
	for i, f := range p.Features {
		d.Data.Features[i] = OverlayFeatureDTO{Type: typeFeat, Properties: OverlayElevDTO{numPtr(f.Elev)}, Geometry: geometryDTO(f.Geometry)}
	}
	return d
}

// OverlayStoredFeatureDTO is a feature as the jsonb column gives it back: Postgres orders the keys by length, so
// geometry comes before properties.
type OverlayStoredFeatureDTO struct {
	Type       string             `json:"type" enum:"Feature"`
	Geometry   OverlayGeometryDTO `json:"geometry"`
	Properties OverlayElevDTO     `json:"properties"`
}

// OverlayStoredDataDTO is the stored FeatureCollection.
type OverlayStoredDataDTO struct {
	Type     string                    `json:"type" enum:"FeatureCollection"`
	Features []OverlayStoredFeatureDTO `json:"features"`
}

// OverlayMapDTO is one overlay of `GET /api/site/map` (OverlayFeatureCollection: `{ id, name, data }`).
type OverlayMapDTO struct {
	ID   string               `json:"id"`
	Name string               `json:"name"`
	Data OverlayStoredDataDTO `json:"data"`
}

// MapDTO turns a shown overlay into its DTO of GET /api/site/map (for C4a).
func MapDTO(v Visible) OverlayMapDTO {
	d := OverlayMapDTO{ID: v.ID, Name: v.Name, Data: OverlayStoredDataDTO{Type: typeFC, Features: make([]OverlayStoredFeatureDTO, len(v.Features))}}
	for i, f := range v.Features {
		d.Data.Features[i] = OverlayStoredFeatureDTO{Type: typeFeat, Geometry: geometryDTO(f.Geometry), Properties: OverlayElevDTO{numPtr(f.Elev)}}
	}
	return d
}

// OverlayListOutput is the list with `Cache-Control: no-store`.
type OverlayListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		Data []OverlayRowDTO `json:"data"`
	}
}

// OverlayRowOutput is `ok(row, 201)` of a create.
type OverlayRowOutput struct {
	Body struct {
		Data OverlayRowDTO `json:"data"`
	}
}

// OverlayPreviewOutput is `ok(preview)`.
type OverlayPreviewOutput struct {
	Body struct {
		Data OverlayPreviewDTO `json:"data"`
	}
}

// OverlayIDDTO is `{ id }`.
type OverlayIDDTO struct {
	ID string `json:"id"`
}

// OverlayIDOutput is `ok({ id })`.
type OverlayIDOutput struct {
	Body struct {
		Data OverlayIDDTO `json:"data"`
	}
}

func idOutput(id string) *OverlayIDOutput {
	out := &OverlayIDOutput{}
	out.Body.Data = OverlayIDDTO{ID: id}
	return out
}

// Handler serves the five overlay routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// List is GET /api/site/overlays.
func (h *Handler) List(ctx context.Context, _ *struct{}) (*OverlayListOutput, error) {
	rows, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &OverlayListOutput{CacheControl: noStore}
	out.Body.Data = make([]OverlayRowDTO, len(rows))
	for i, r := range rows {
		out.Body.Data[i] = rowDTO(r)
	}
	return out, nil
}

// PreviewInput is POST /api/site/overlays/preview: a multipart body with the fields file and epsg.
type PreviewInput struct {
	RawBody     []byte
	contentType string
}

// Resolve keeps the Content-Type (it carries the boundary); the body is read by the handler.
func (r *PreviewInput) Resolve(ctx huma.Context) []error {
	r.contentType = ctx.Header("Content-Type")
	return nil
}

// form is what the preview reads: the first `file` entry (isFile when it is a real file part, with its name), the
// first `epsg` entry.
type form struct {
	hasFile, fileIsFile bool
	file                []byte
	fileName            string
	epsg                *string
	epsgIsFile          bool
}

// readForm is `await req.formData().catch(() => null)` and the get() calls: a body that is not a readable multipart
// form is no form (the file is then missing). The file name is the raw filename parameter (File.name), not its base.
func readForm(contentType string, body []byte) form {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return form{}
	}
	var f form
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	seenEpsg := false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return f
		}
		if err != nil {
			return form{}
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return form{}
		}
		_, disp, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		name, isFile := disp["filename"]
		switch part.FormName() {
		case formFile:
			if !f.hasFile {
				f.hasFile, f.fileIsFile, f.file, f.fileName = true, isFile, data, name
			}
		case formEpsg:
			if !seenEpsg {
				seenEpsg, f.epsgIsFile = true, isFile
				s := string(data)
				f.epsg = &s
			}
		}
	}
}

// fileText is `await file.text()`: UTF-8 decoded, a leading BOM dropped, bad bytes replaced.
// shortcut: strings.ToValidUTF8 replaces a run of bad bytes with one U+FFFD, the Blob decoder one per byte; only a
// layer name with invalid UTF-8 differs.
func fileText(b []byte) string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "�")
}

func tooBig(ctx context.Context) *apperr.Error {
	return apperr.New(apperr.CodeDxfTooBig, i18n.Tr(ctx, "File lebih dari 20 MB. Sederhanakan filenya dulu."), nil)
}

// Preview is POST /api/site/overlays/preview: the file is there (400), at most 20 MB (413 DXF_TOO_BIG), then the epsg.
func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*OverlayPreviewOutput, error) {
	f := readForm(in.contentType, in.RawBody)
	if !f.hasFile || !f.fileIsFile {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Pilih file DXF dulu."))
	}
	if len(f.file) > MaxBytes {
		return nil, tooBig(ctx)
	}
	epsg, e := FormEpsg(ctx, f.epsg, f.epsgIsFile)
	if e != nil {
		return nil, e
	}
	p, err := h.svc.Preview(ctx, fileText(f.file), f.fileName, epsg)
	if err != nil {
		return nil, err
	}
	out := &OverlayPreviewOutput{}
	out.Body.Data = previewDTO(p)
	return out, nil
}

// CreateRequest is POST /api/site/overlays, parsed like parseJson(req, createOverlaySchema).
type CreateRequest struct {
	RawBody []byte
	in      CreateInput
}

// Resolve parses the body.
func (r *CreateRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.in, errs = newZod(ctx.Context()).create(r.RawBody)
	return errs
}

// Create is POST /api/site/overlays: answer 201 with the row.
func (h *Handler) Create(ctx context.Context, in *CreateRequest) (*OverlayRowOutput, error) {
	row, err := h.svc.Create(ctx, in.in, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &OverlayRowOutput{}
	out.Body.Data = rowDTO(row)
	return out, nil
}

// PatchInput is PATCH /api/site/overlays/{id}.
type PatchInput struct {
	ID        string `path:"id" doc:"Overlay id, OV- and at least four digits."`
	RawBody   []byte
	isVisible bool
}

// Resolve parses the body first, then the id (updateController's order).
func (r *PatchInput) Resolve(ctx huma.Context) []error {
	z := newZod(ctx.Context())
	var errs []error
	if r.isVisible, errs = z.patch(r.RawBody); errs != nil {
		return errs
	}
	return z.id(r.ID)
}

// Update is PATCH /api/site/overlays/{id}: show or hide.
func (h *Handler) Update(ctx context.Context, in *PatchInput) (*OverlayIDOutput, error) {
	if err := h.svc.SetVisible(ctx, in.ID, in.isVisible, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// DeleteInput is DELETE /api/site/overlays/{id}.
type DeleteInput struct {
	ID string `path:"id" doc:"Overlay id, OV- and at least four digits."`
}

// Resolve checks the id.
func (r *DeleteInput) Resolve(ctx huma.Context) []error { return newZod(ctx.Context()).id(r.ID) }

// Delete is DELETE /api/site/overlays/{id}.
func (h *Handler) Delete(ctx context.Context, in *DeleteInput) (*OverlayIDOutput, error) {
	if err := h.svc.Remove(ctx, in.ID, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	return idOutput(in.ID), nil
}

// lengthGuard is checkLength(req, max): a declared Content-Length over max answers 413 DXF_TOO_BIG before the body is
// read. No header or one that is not a number passes (Number() is NaN or 0), the second guard catches it.
func lengthGuard(maxBytes int) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if stringNumber(ctx.Header("Content-Length")) > float64(maxBytes) {
			b, _ := tooBig(ctx.Context()).MarshalJSON()
			ctx.SetHeader("Content-Type", "application/json")
			ctx.SetStatus(apperr.Status(apperr.CodeDxfTooBig))
			_, _ = ctx.BodyWriter().Write(b)
			return
		}
		next(ctx)
	}
}
