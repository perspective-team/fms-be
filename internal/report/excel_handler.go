package report

import (
	"context"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/xlsx"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// formatXLSX and formatCSV are the `format` values that ask for a file; any other value (or none) is the JSON preview.
const (
	formatXLSX = "xlsx"
	formatCSV  = "csv"
)

// ReportInput is GET /api/reports/{type}: the type is checked first (z.enum(REPORT_TYPES).parse(rawType), a bare parse
// with zod's own text), then the period (reportController -> buildReport -> period).
type ReportInput struct {
	PeriodQuery
	HaulQuery
	Type   string `path:"type" doc:"Report type: production, ritase, fuel, overspeed, availability, timemodel or p2h."`
	Format string `query:"format" doc:"xlsx gives the Excel file, csv the CSV file; any other value gives the JSON preview (the same sheets)."`
}

// ReportDetailInput is GET /api/reports/{type}/{id}: only type p2h has a detail (z.literal('p2h').parse(rawType)), then
// the session id (z.coerce.number().int().positive().parse(rawId)); both bare parses, no path in the text.
type ReportDetailInput struct {
	Type string `path:"type" doc:"Report type; only p2h has a detail."`
	ID   string `path:"id" doc:"Operator session id (a positive integer)."`
	id   int64
}

// Resolve checks the type, then the id.
func (in *ReportDetailInput) Resolve(_ huma.Context) []error {
	if in.Type != typeP2H {
		return []error{&huma.ErrorDetail{Message: `expected value to be one of "` + typeP2H + `"`, Value: in.Type}}
	}
	id, errs := zodx.PositiveID(in.ID)
	if errs != nil {
		return errs
	}
	in.id = id
	return nil
}

// ReportDetailOutput is the response of GET /api/reports/p2h/{id}: {"data": ...}.
type ReportDetailOutput struct {
	Body struct {
		Data ReportP2HDetailDTO `json:"data"`
	}
}

// ReportDetail is GET /api/reports/p2h/{id} (access `reports`): the P2H checklist and fit form of one session.
func (h *Handler) ReportDetail(ctx context.Context, in *ReportDetailInput) (*ReportDetailOutput, error) {
	d, err := h.svc.P2HSessionDetail(ctx, in.id)
	if err != nil {
		return nil, err
	}
	out := &ReportDetailOutput{}
	out.Body.Data = d
	return out, nil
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

// Overview is GET /api/reports/overview (access `overview`, `performance` or `reports`).
func (h *Handler) Overview(ctx context.Context, in *HaulPeriodInput) (*OverviewOutput, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	d, err := h.svc.Overview(ctx, p, haulView(in.Haul))
	if err != nil {
		return nil, err
	}
	out := &OverviewOutput{}
	out.Body.Data = d
	return out, nil
}

// Report is GET /api/reports/{type}?format= (access `reports`): the Excel file (`Cache-Control: no-store`) for
// format=xlsx, else the JSON preview `{data: {title, periodLabel, haul, sheets}}`. Both are written here (not as a Huma body):
// the preview rows are objects with the key order of the old literals, and the encoder must not escape HTML ("&").
func (h *Handler) Report(ctx context.Context, in *ReportInput) (*huma.StreamResponse, error) {
	p, err := h.period(ctx, in.PeriodQuery)
	if err != nil {
		return nil, err
	}
	book, err := h.svc.Report(ctx, in.Type, p, haulView(in.Haul))
	if err != nil {
		return nil, err
	}
	if in.Format != formatXLSX && in.Format != formatCSV {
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
	file, name, err := h.svc.Export(ctx, book, in.Format)
	if err != nil {
		return nil, err
	}
	contentType := xlsx.ContentType
	if in.Format == formatCSV {
		contentType = CSVContentType
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		_, w := humago.Unwrap(ctx)
		hd := w.Header()
		hd.Set("Content-Type", contentType)
		hd.Set("Content-Disposition", xlsx.Attachment(name))
		hd.Set("Cache-Control", "no-store")
		_, _ = w.Write(file)
	}}, nil
}
