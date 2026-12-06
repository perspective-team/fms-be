package attendance

import (
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/shift"
)

// Zod texts of M:attendance/attendance.schema.ts.
const (
	msgBadDate     = "Tanggal tidak valid. Pilih tanggal dari kalender."
	msgBothOrNone  = "Pilih tanggal dan shift sekaligus."
	msgBadOperator = "Kode operator tidak valid"
	enumShifts     = "DS, NS" // how huma lists enum values, which httpx turns into the zod text
)

var operatorIDRe = regexp.MustCompile(`^[A-Z]{3}-W?\d{2,4}$`)

// lastValue is the value Object.fromEntries keeps: the last of a repeated key. An empty value is a value.
// shortcut: a query string Go's url.ParseQuery cannot read (a bad %-escape, a ";") loses that pair where URLSearchParams
// keeps it as text; upgrade if a client ever sends one.
func lastValue(v url.Values, key string) (string, bool) {
	vals := v[key]
	if len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

func isDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// dateDetail is the zod issue of a bad date with the custom message (also for a missing date in the export).
func dateDetail(ctx huma.Context, value string) *huma.ErrorDetail {
	return &huma.ErrorDetail{Location: "query.date", Message: i18n.Tr(ctx.Context(), msgBadDate), Value: value}
}

// Query is attendanceQuery: date and shift come together or not at all (neither: the running shift). Resolve reads the
// raw query like `Object.fromEntries(searchParams)` and reports the first problem in zod order: date, shift, then the
// pair. Date and Shift hold the checked values.
type Query struct {
	Date  string `query:"date" doc:"Shift date YYYY-MM-DD. Send it together with shift, or neither (the running shift)."`
	Shift string `query:"shift" doc:"DS or NS. Send it together with date, or neither."`
}

// Resolve validates the query.
func (q *Query) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	v := u.Query()
	date, hasDate := lastValue(v, "date")
	sh, hasShift := lastValue(v, "shift")
	q.Date, q.Shift = "", ""
	switch {
	case hasDate && !isDate(date):
		return []error{dateDetail(ctx, date)}
	case hasShift && !slices.Contains([]string{string(shift.DS), string(shift.NS)}, sh):
		return []error{&huma.ErrorDetail{Location: "query.shift", Message: `expected value to be one of "` + enumShifts + `"`, Value: sh}}
	case hasDate != hasShift:
		return []error{&huma.ErrorDetail{Location: "query", Message: i18n.Tr(ctx.Context(), msgBothOrNone)}}
	}
	q.Date, q.Shift = date, sh
	return nil
}

// set is true when a date and shift were sent.
func (q *Query) set() bool { return q.Date != "" }

// ExportInput is exportQuery: the date is required.
type ExportInput struct {
	Date string `query:"date" doc:"Required. Date YYYY-MM-DD: the Excel has the day shift and the night shift of that date."`
}

// Resolve checks the date; a missing date gets the same text as a bad one.
func (in *ExportInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	date, ok := lastValue(u.Query(), "date")
	if !ok || !isDate(date) {
		return []error{dateDetail(ctx, date)}
	}
	in.Date = date
	return nil
}

// DetailInput is GET /api/attendance/operator/{id}: the operator code is parsed first, then the query.
type DetailInput struct {
	ID string `path:"id" doc:"Operator id, for example OPR-1001."`
	Query
}

// Resolve checks the operator code, then the query. (Without this method Huma would run only the embedded Resolve.)
func (in *DetailInput) Resolve(ctx huma.Context) []error {
	if !operatorIDRe.MatchString(in.ID) {
		return []error{&huma.ErrorDetail{Message: i18n.Tr(ctx.Context(), msgBadOperator)}}
	}
	return in.Query.Resolve(ctx)
}
