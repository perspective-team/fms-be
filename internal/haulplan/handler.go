package haulplan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/zodx"
)

const (
	fileMaxBytes = 2 << 20 // old MAX_BYTES
	maxPlans     = 200
	maxFigure    = 1e11
	maxFigureStr = "100000000000"
	monthPattern = `^20\d{2}-(0[1-9]|1[0-2])$`
	keyPlans     = "plans"
	keyGroup     = "group"
	keyMonth     = "month"
	typeArray    = "array"
)

var haulGroups = []string{mining.HaulInternal, mining.HaulExternal}

// Handler serves the haul plan routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// List is GET /api/haul-plans.
func (h *Handler) List(ctx context.Context, _ *struct{}) (*HaulPlansOutput, error) {
	d, err := h.svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := &HaulPlansOutput{}
	out.Body.Data = d
	return out, nil
}

// uploadForm is the multipart body: the first `file` entry when it is a file part, and the first `group` text. A body that
// is not a readable form has neither.
func uploadForm(contentType string, body []byte) (file []byte, hasFile bool, group string) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, false, ""
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	seen := map[string]bool{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return file, hasFile, group
		}
		if err != nil {
			return nil, false, ""
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, false, ""
		}
		name := part.FormName()
		if seen[name] {
			continue
		}
		seen[name] = true
		_, disp, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		_, isFile := disp["filename"]
		switch {
		case name == "file" && isFile:
			file, hasFile = data, true
		case name == keyGroup && !isFile:
			group = string(data)
		}
	}
}

// Preview is POST /api/haul-plans/preview: the file is there, at most 2 MB, then the group, then the sheet.
func (h *Handler) Preview(ctx context.Context, in *PreviewInput) (*HaulPlanPreviewOutput, error) {
	file, ok, group := uploadForm(in.ContentType, in.RawBody)
	switch {
	case !ok:
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Pilih file Excel dulu."))
	case len(file) > fileMaxBytes:
		return nil, apperr.New(apperr.CodeHaulPlanTooBig, i18n.Tr(ctx, "File lebih dari 2 MB."), nil)
	case !slices.Contains(haulGroups, group):
		return nil, apperr.New(apperr.CodeValidation,
			i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", zodx.Enum(haulGroups).Text(ctx)), nil)
	}
	d, err := h.svc.Preview(ctx, group, file)
	if err != nil {
		return nil, err
	}
	out := &HaulPlanPreviewOutput{}
	out.Body.Data = *d
	return out, nil
}

// SaveInput is POST /api/haul-plans. The body is parsed by hand (importHaulPlansSchema) for the exact zod texts; its shape
// is HaulPlanSaveBody in the OpenAPI document.
type SaveInput struct {
	RawBody []byte

	group string
	plans []Plan
}

// Resolve parses the body; the first zod issue wins.
func (in *SaveInput) Resolve(hc huma.Context) []error {
	ctx := hc.Context()
	var v any
	if err := json.Unmarshal(in.RawBody, &v); err != nil {
		return []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	o, ok := v.(map[string]any)
	if !ok {
		return zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(ctx, zodx.Body, "")
	}
	if in.group, _ = o[keyGroup].(string); !slices.Contains(haulGroups, in.group) {
		return zodx.Enum(haulGroups).At(ctx, zodx.Body, keyGroup)
	}
	raw, present := o[keyPlans]
	list, ok := raw.([]any)
	switch {
	case !ok:
		return zodx.InvalidType(typeArray, zodx.Received(raw, present)).At(ctx, zodx.Body, keyPlans)
	case len(list) == 0:
		return zodx.Custom(ctx, "Tidak ada plan untuk diimport.").At(ctx, zodx.Body, keyPlans)
	case len(list) > maxPlans:
		return zodx.Issue{
			ID: "Terlalu besar: diharapkan array memiliki <=200 item", EN: "Too big: expected array to have <=200 items",
		}.At(ctx, zodx.Body, keyPlans)
	}
	seen := map[string]bool{}
	for i, item := range list {
		p, path, is := parsePlan(item)
		if is != nil {
			return is.At(ctx, zodx.Body, keyPlans+"."+strconv.Itoa(i)+path)
		}
		p.Group, seen[p.Month] = in.group, true
		in.plans = append(in.plans, p)
	}
	if len(seen) != len(list) {
		return zodx.Custom(ctx, "Ada bulan yang dobel.").At(ctx, zodx.Body, keyPlans)
	}
	return nil
}

// parsePlan is haulPlanValuesSchema; path is ".key" of the wrong field.
func parsePlan(item any) (p Plan, path string, issue *zodx.Issue) {
	fail := func(path string, is zodx.Issue) (Plan, string, *zodx.Issue) { return Plan{}, path, &is }
	o, ok := item.(map[string]any)
	if !ok {
		return fail("", zodx.InvalidType(zodx.TypeObject, zodx.JSType(item)))
	}
	raw, present := o[keyMonth]
	if p.Month, ok = raw.(string); !ok {
		return fail("."+keyMonth, zodx.InvalidType(zodx.TypeString, zodx.Received(raw, present)))
	}
	if !isoMonthRe.MatchString(p.Month) {
		return fail("."+keyMonth, zodx.Pattern(monthPattern))
	}
	for k, c := range columns {
		raw, present := o[c.key]
		if raw == nil && k != productionTon && (present || k == reportedTon) { // reportedTon may also be left out
			continue
		}
		x, ok := raw.(float64)
		switch {
		case !ok:
			return fail("."+c.key, zodx.InvalidType(zodx.TypeNumber, zodx.Received(raw, present)))
		case x < 0:
			return fail("."+c.key, zodx.NumBound(zodx.TypeNumber, ">=", "0"))
		case x > maxFigure:
			return fail("."+c.key, zodx.NumBound(zodx.TypeNumber, "<=", maxFigureStr))
		}
		p.Figures[k] = &x
	}
	return p, "", nil
}

// Save is POST /api/haul-plans.
func (h *Handler) Save(ctx context.Context, in *SaveInput) (*HaulPlanSavedOutput, error) {
	n, err := h.svc.Save(ctx, in.group, in.plans, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &HaulPlanSavedOutput{}
	out.Body.Data.Saved = n
	return out, nil
}
