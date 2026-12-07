package report

import (
	"context"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// formatXLSX is the `format` value that asks for the Excel file; any other value (or none) is the JSON preview.
const formatXLSX = "xlsx"

// ReportInput is GET /api/reports/{type}: the type is checked first (z.enum(REPORT_TYPES).parse(rawType), a bare parse
// with zod's own text), then the period (reportController -> buildReport -> period).
type ReportInput struct {
	PeriodQuery
	Type   string `path:"type" doc:"Report type: production, ritase, fuel, overspeed, availability or timemodel."`
	Format string `query:"format" doc:"xlsx gives the Excel file; any other value gives the JSON preview (the same sheets)."`
}

// Resolve checks the type, then the period.
func (in *ReportInput) Resolve(ctx huma.Context) []error {
	if !slices.Contains(reportTypes, in.Type) {
		return []error{&huma.ErrorDetail{Message: `expected value to be one of "` + strings.Join(reportTypes, ", ") + `"`, Value: in.Type}}
	}
	return in.PeriodQuery.Resolve(ctx)
}

// OverviewOutput is the response of GET /api/reports/overview: {"data": ...}.
type OverviewOutput struct {
	Body struct {
		Data OverviewDTO `json:"data"`
	}
}

// Overview is GET /api/reports/overview (access `overview` or `reports`).
func (h *Handler) Overview(ctx context.Context, in *PeriodInput) (*OverviewOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Overview(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &OverviewOutput{}
	out.Body.Data = d
	return out, nil
}

// Report is GET /api/reports/{type}?format= (access `reports`): the Excel file (`Cache-Control: no-store`) for
// format=xlsx, else the JSON preview `{data: {title, periodLabel, sheets}}`. Both are written here (not as a Huma body):
// the preview rows are objects with the key order of the old literals, and the encoder must not escape HTML ("&").
func (h *Handler) Report(ctx context.Context, in *ReportInput) (*huma.StreamResponse, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	book, err := h.svc.Report(ctx, in.Type, p)
	if err != nil {
		return nil, err
	}
	if in.Format != formatXLSX {
		body, err := jsjson.Marshal(struct {
			Data ReportBookDTO `json:"data"`
		}{book})
		if err != nil {
			return nil, err
		}
		return &huma.StreamResponse{Body: func(ctx huma.Context) {
			_, w := humago.Unwrap(ctx)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		}}, nil
	}
	file, name, err := h.svc.Workbook(ctx, book)
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		hd := w.Header()
		hd.Set("Content-Type", xlsx.ContentType)
		hd.Set("Content-Disposition", xlsx.Attachment(name))
		hd.Set("Cache-Control", "no-store")
		_, _ = w.Write(file)
	}}, nil
}
