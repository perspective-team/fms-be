package fleet

// Handlers of the Excel import (fleets.controller.ts:16-46, R:fleets/import/**). Auth runs first as route middleware
// (requireAccess('dispatch') before the form or the body is read). The preview reads the multipart body by hand because
// the old texts and codes ("Pilih file Excel dulu.", FLEET_IMPORT_TOO_BIG) differ from Huma's.

import (
	"bytes"
	"context"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

const (
	// importMaxBytes is IMPORT_MAX_BYTES: the largest Excel file (bytes).
	importMaxBytes = 2 * 1024 * 1024
	templateName   = "template-import-fleet.xlsx"
	formFile       = "file"

	// importFleetsSchema: 1 to 50 items, n an integer 1 to 10 000 (Indonesian source texts).
	importMaxItems = 50
	rowNumberMax   = 10_000
	maxSafeInt     = 1<<53 - 1
	msgImportEmpty = "Tidak ada fleet untuk diimport."
	msgImportMany  = "Maksimal 50 fleet sekali import."
	keyItems       = "items"
	keyRowNumber   = "n"
)

// FleetImportRowDTO is FleetImportRow (A:lib/fleet-setting.ts:101) in the key order of `{ n, ...draft, dumpName, status,
// errors }` (checkImport).
type FleetImportRowDTO struct {
	N              int      `json:"n" doc:"Row number in the Excel sheet."`
	Name           string   `json:"name"`
	LoadGeofenceID *string  `json:"loadGeofenceId"`
	MaterialCode   *string  `json:"materialCode"`
	DumpGeofenceID *string  `json:"dumpGeofenceId"`
	TruckIDs       []string `json:"truckIds"`
	IsActive       bool     `json:"isActive"`
	DumpName       *string  `json:"dumpName"`
	Status         string   `json:"status" enum:"new,skip,error" doc:"new: will be made; skip: a fleet with this name exists; error: see errors."`
	Errors         []string `json:"errors"`
}

// FleetImportSummaryDTO counts the rows per status.
type FleetImportSummaryDTO struct {
	New   int `json:"new"`
	Skip  int `json:"skip"`
	Error int `json:"error"`
}

// FleetImportPreviewDTO is FleetImportPreview: `{ rows, summary }`.
type FleetImportPreviewDTO struct {
	Rows    []FleetImportRowDTO   `json:"rows"`
	Summary FleetImportSummaryDTO `json:"summary"`
}

// FleetImportPreviewOutput is `ok(await previewFleetImport(...))`.
type FleetImportPreviewOutput struct {
	Body struct {
		Data FleetImportPreviewDTO `json:"data"`
	}
}

// FleetImportCreatedDTO is a fleet the import made: `{ id, name }`.
type FleetImportCreatedDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FleetImportResultDTO is FleetImportResult: `{ created, existing, orders, skipped }`.
type FleetImportResultDTO struct {
	Created  []FleetImportCreatedDTO `json:"created"`
	Existing []string                `json:"existing" doc:"Names of fleets that exist; their rows were skipped."`
	Orders   []FleetOrderRefDTO      `json:"orders"`
	Skipped  []FleetSkippedDTO       `json:"skipped"`
}

// FleetImportOutput is `ok(await importFleets(...), 201)`.
type FleetImportOutput struct {
	Body struct {
		Data FleetImportResultDTO `json:"data"`
	}
}

// ImportTemplate is GET /api/fleets/import/template: the Excel with `Cache-Control: no-store`.
func (h *Handler) ImportTemplate(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
	file, err := h.svc.ImportTemplate(ctx)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		hd := w.Header()
		hd.Set("Content-Type", xlsx.ContentType)
		hd.Set("Content-Disposition", xlsx.Attachment(templateName))
		hd.Set("Cache-Control", noStore)
		_, _ = w.Write(file)
	}}, nil
}

// FleetImportPreviewRequest is POST /api/fleets/import/preview: a multipart body with the field file.
type FleetImportPreviewRequest struct {
	RawBody     []byte
	contentType string
}

// Resolve keeps the Content-Type (it carries the multipart boundary); the body is read by the handler.
func (r *FleetImportPreviewRequest) Resolve(ctx huma.Context) []error {
	r.contentType = ctx.Header("Content-Type")
	return nil
}

// formFileOf is `(await req.formData().catch(() => null))?.get('file')` checked with `instanceof File`: the first
// `file` entry when it is a file part. A body that is not a readable multipart form is no form at all.
func formFileOf(contentType string, body []byte) ([]byte, bool) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, false
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var file []byte
	seen, isFile := false, false
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return file, seen && isFile
		}
		if err != nil {
			return nil, false
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, false
		}
		if part.FormName() == formFile && !seen {
			_, disp, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			_, isFile = disp["filename"]
			seen, file = true, data
		}
	}
}

// ImportPreview is POST /api/fleets/import/preview: the file is there (400 BAD_REQUEST), at most 2 MB (413
// FLEET_IMPORT_TOO_BIG), then read and checked. It writes nothing.
func (h *Handler) ImportPreview(ctx context.Context, in *FleetImportPreviewRequest) (*FleetImportPreviewOutput, error) {
	file, ok := formFileOf(in.contentType, in.RawBody)
	if !ok {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Pilih file Excel dulu."))
	}
	if len(file) > importMaxBytes {
		return nil, apperr.New(apperr.CodeFleetImportTooBig, i18n.Tr(ctx, "File lebih dari 2 MB."), nil)
	}
	p, err := h.svc.PreviewImport(ctx, file)
	if err != nil {
		return nil, err
	}
	out := &FleetImportPreviewOutput{}
	out.Body.Data = FleetImportPreviewDTO{
		Rows:    make([]FleetImportRowDTO, len(p.Rows)),
		Summary: FleetImportSummaryDTO{New: p.New, Skip: p.Skip, Error: p.Error},
	}
	for i, r := range p.Rows {
		out.Body.Data.Rows[i] = FleetImportRowDTO{
			N: r.N, Name: r.Draft.Name, LoadGeofenceID: r.Draft.LoadGeofenceID, MaterialCode: r.Draft.MaterialCode,
			DumpGeofenceID: r.Draft.DumpGeofenceID, TruckIDs: r.Draft.TruckIDs, IsActive: r.Draft.IsActive,
			DumpName: r.DumpName, Status: r.Status, Errors: r.Errors,
		}
	}
	return out, nil
}

// FleetImportRequest is POST /api/fleets/import.
type FleetImportRequest struct {
	RawBody []byte
	items   []ImportItem
}

// Resolve parses the body (importFleetsSchema).
func (r *FleetImportRequest) Resolve(ctx huma.Context) []error {
	var errs []error
	r.items, errs = newZod(ctx.Context()).importBody(r.RawBody)
	return errs
}

// Import is POST /api/fleets/import: access `dispatch`, answer 201.
func (h *Handler) Import(ctx context.Context, in *FleetImportRequest) (*FleetImportOutput, error) {
	res, err := h.svc.CreateMany(ctx, in.items, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &FleetImportOutput{}
	out.Body.Data = FleetImportResultDTO{
		Created: make([]FleetImportCreatedDTO, len(res.Created)), Existing: res.Existing, Orders: res.Orders, Skipped: res.Skipped,
	}
	for i, c := range res.Created {
		out.Body.Data.Created[i] = FleetImportCreatedDTO(c)
	}
	return out, nil
}

// importBody is importFleetsSchema.parse: `items` an array of 1 to 50 (the length is checked before the items, as zod
// reports it first), each item the draft fields then n.
func (z zod) importBody(raw []byte) ([]ImportItem, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return nil, errs
	}
	v, present := m[keyItems]
	list, ok := v.([]any)
	switch {
	case !ok:
		return nil, []error{z.invalidType(keyItems, typeArray, v, present)}
	case len(list) < 1:
		return nil, []error{z.custom(keyItems, msgImportEmpty)}
	case len(list) > importMaxItems:
		return nil, []error{z.custom(keyItems, msgImportMany)}
	}
	items := make([]ImportItem, len(list))
	for i, item := range list {
		path := keyItems + "." + strconv.Itoa(i)
		im, ok := item.(map[string]any)
		if !ok {
			return nil, []error{z.invalidType(path, typeObject, item, true)}
		}
		d, errs := z.draftFields(im)
		if errs != nil {
			for _, e := range errs {
				if ed, ok := e.(*huma.ErrorDetail); ok { // "body.name" becomes "body.items.0.name"
					ed.Location = keyPrefix + "." + path + ed.Location[len(keyPrefix):]
				}
			}
			return nil, errs
		}
		n, e := z.rowNumber(im, path+"."+keyRowNumber)
		if e != nil {
			return nil, []error{e}
		}
		items[i] = ImportItem{DraftInput: d, N: n}
	}
	return items, nil
}

// rowNumber is `z.number().int().min(1).max(10_000)` of n: the type, then whole and safe, then the range.
func (z zod) rowNumber(m map[string]any, path string) (int, *huma.ErrorDetail) {
	v, present := m[keyRowNumber]
	x, ok := v.(float64)
	switch {
	case !ok:
		return 0, z.invalidType(path, "number", v, present)
	case x != math.Trunc(x):
		return 0, z.issue(path, "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined")
	case x > maxSafeInt:
		return 0, z.issue(path, "Terlalu besar: diharapkan int menjadi <=9007199254740991", "Too big: expected int to be <=9007199254740991")
	case x < -maxSafeInt:
		return 0, z.issue(path, "Terlalu kecil: diharapkan int menjadi >=-9007199254740991", "Too small: expected int to be >=-9007199254740991")
	case x < 1:
		return 0, z.issue(path, "Terlalu kecil: diharapkan number menjadi >=1", "Too small: expected number to be >=1")
	case x > rowNumberMax:
		return 0, z.issue(path, "Terlalu besar: diharapkan number menjadi <=10000", "Too big: expected number to be <=10000")
	}
	return int(x), nil
}
