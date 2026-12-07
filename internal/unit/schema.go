package unit

import (
	"context"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// The inputs are checked in Resolve with the zod texts that httpx renders, not with Huma tags: the old controllers read
// the query with `searchParams.get` (the first value of a repeated key, an empty value is a value) and parsed it with
// zod, and Huma treats an empty value as missing. Each Resolve checks in the order of the old controller.

const (
	msgUnitID = "Kode unit tidak valid"

	maxExportIDs = 100
	// maxSafeInt is Number.MAX_SAFE_INTEGER, the bound of zod's .int().
	maxSafeInt = 1<<53 - 1

	defaultDays   = 7
	maxDays       = 30
	maxOffset     = 30
	defaultHours  = 1
	minTrackHours = 0.25
	maxTrackHours = 24
	locationQuery = "query."
	// Huma words that httpx renders as zod's text (see httpx/validation.go).
	messageNumber  = "expected number" // invalid_type, received number (an infinite value)
	messageInvalid = "invalid number"  // invalid_type, received NaN
	messageInt     = "invalid integer" // invalid_type, expected int
)

// unitIDRe is UNIT_ID_RE (S:domain-enums.ts).
var unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)

func queryOf(ctx huma.Context) url.Values {
	u := ctx.URL()
	return u.Query()
}

func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func detail(loc, msg string, value any) []error {
	return []error{&huma.ErrorDetail{Location: loc, Message: msg, Value: value}}
}

// checkUnitID is `idSchema.parse(rawId)`: a bare parse (no path) with the custom text.
func checkUnitID(ctx context.Context, id string) []error {
	if unitIDRe.MatchString(id) {
		return nil
	}
	return detail("", i18n.Tr(ctx, msgUnitID), nil)
}

// zodText picks the zod text of the request language.
func zodText(ctx context.Context, id, en string) string {
	if i18n.LocaleFrom(ctx) == i18n.LocaleEN {
		return en
	}
	return id
}

// coerce is the number part of `z.coerce.number()`: Number(raw). NaN is zod's "expected number, received NaN" and an
// infinite value "expected number, received number" (zod 4 refuses Infinity). Both are bare parses (no path).
func coerce(raw string) (float64, []error) {
	n := jsstr.ToNumber(raw)
	switch {
	case math.IsNaN(n):
		return 0, detail("", messageInvalid, "not a number") // httpx: received NaN
	case math.IsInf(n, 0):
		return 0, detail("", messageNumber, float64(0)) // httpx: received number
	}
	return n, nil
}

// queryInt is `z.coerce.number().int().min(lo).max(hi).default(def)` over `searchParams.get(name) ?? undefined`,
// a bare parse. The checks run in zod's order: integer, the safe-integer range of .int(), min, max.
func queryInt(ctx context.Context, v url.Values, name string, lo, hi, def int) (int, []error) {
	if !v.Has(name) {
		return def, nil
	}
	n, errs := coerce(v.Get(name))
	switch {
	case errs != nil:
		return 0, errs
	case n != math.Trunc(n):
		return 0, detail("", messageInt, fmtNum(n)) // httpx: expected int, received number
	case n > maxSafeInt:
		return 0, detail("", zodText(ctx, "Terlalu besar: diharapkan int menjadi <="+fmtNum(maxSafeInt), "Too big: expected int to be <="+fmtNum(maxSafeInt)), nil)
	case n < -maxSafeInt:
		return 0, detail("", zodText(ctx, "Terlalu kecil: diharapkan int menjadi >="+fmtNum(-maxSafeInt), "Too small: expected int to be >="+fmtNum(-maxSafeInt)), nil)
	case n < float64(lo):
		return 0, detail("", "expected number >= "+fmtNum(float64(lo)), nil)
	case n > float64(hi):
		return 0, detail("", "expected number <= "+fmtNum(float64(hi)), nil)
	}
	return int(n), nil
}

// queryHours is `z.coerce.number().min(0.25).max(24).default(1)` over `searchParams.get('hours') ?? undefined`.
func queryHours(v url.Values) (float64, []error) {
	if !v.Has("hours") {
		return defaultHours, nil
	}
	n, errs := coerce(v.Get("hours"))
	switch {
	case errs != nil:
		return 0, errs
	case n < minTrackHours:
		return 0, detail("", "expected number >= "+fmtNum(minTrackHours), nil)
	case n > maxTrackHours:
		return 0, detail("", "expected number <= "+fmtNum(maxTrackHours), nil)
	}
	return n, nil
}

// queryPeriod is `unitPeriodQuery.parse({ period: searchParams.get('period') ?? undefined })`: the enum of
// UNIT_PERIODS, default shift. An empty value is not a missing one.
func queryPeriod(v url.Values) (string, []error) {
	if !v.Has("period") {
		return periodShift, nil
	}
	p := v.Get("period")
	if !slices.Contains(unitPeriods, p) {
		return "", detail(locationQuery+"period", `expected value to be one of "`+strings.Join(unitPeriods, ", ")+`"`, p)
	}
	return p, nil
}

// queryExportIDs is `exportIdsSchema.parse(searchParams.get('ids') ?? ”)`: the text split at commas, 1 to 100 valid
// unit codes. The first bad code is reported with its index as the path (`(0)`); more than 100 codes with no path.
func queryExportIDs(ctx context.Context, v url.Values) ([]string, []error) {
	ids := strings.Split(v.Get("ids"), ",")
	for i, id := range ids {
		if !unitIDRe.MatchString(id) {
			return nil, detail(locationQuery+strconv.Itoa(i), i18n.Tr(ctx, msgUnitID), nil)
		}
	}
	if len(ids) > maxExportIDs {
		return nil, detail("", "expected array length <= "+strconv.Itoa(maxExportIDs), nil)
	}
	return ids, nil
}

// StatsInput is GET /api/units/{id}.
type StatsInput struct {
	ID string `path:"id" doc:"Unit code, for example DT-101."`
}

// Resolve is `idSchema.parse(rawId)`.
func (in *StatsInput) Resolve(ctx huma.Context) []error { return checkUnitID(ctx.Context(), in.ID) }

// ExportInput is GET /api/units/export?ids=DT-101,DT-102.
type ExportInput struct {
	IDs string `query:"ids" doc:"Unit codes separated by commas (1 to 100), in the order of the table."`
	ids []string
}

// Resolve is `exportIdsSchema.parse(searchParams.get('ids') ?? ”)`.
func (in *ExportInput) Resolve(ctx huma.Context) []error {
	ids, errs := queryExportIDs(ctx.Context(), queryOf(ctx))
	in.ids = ids
	return errs
}

// TabInput is GET /api/units/{id}/{performance,fuel,safety,maintenance}?period=: the unit is checked before the period.
type TabInput struct {
	ID     string `path:"id" doc:"Unit code, for example DT-101."`
	Period string `query:"period" doc:"One of shift, today, yesterday, 7d, 30d. Default shift."`
	period string
}

// Resolve is `idSchema.parse(rawId)`, then `unitPeriodQuery.parse(...)`.
func (in *TabInput) Resolve(ctx huma.Context) []error {
	if errs := checkUnitID(ctx.Context(), in.ID); errs != nil {
		return errs
	}
	p, errs := queryPeriod(queryOf(ctx))
	in.period = p
	return errs
}

// HistoryInput is GET /api/units/{id}/history?days=&offset=.
type HistoryInput struct {
	ID     string `path:"id" doc:"Unit code, for example DT-101."`
	Days   string `query:"days" doc:"Calendar days of the site, 1 to 30. Default 7."`
	Offset string `query:"offset" doc:"Days back from today, 0 to 30 (yesterday is 1). Default 0."`
	days   int
	offset int
}

// Resolve is `idSchema.parse(rawId)`, then days, then offset.
func (in *HistoryInput) Resolve(ctx huma.Context) []error {
	if errs := checkUnitID(ctx.Context(), in.ID); errs != nil {
		return errs
	}
	v := queryOf(ctx)
	var errs []error
	if in.days, errs = queryInt(ctx.Context(), v, "days", 1, maxDays, defaultDays); errs != nil {
		return errs
	}
	in.offset, errs = queryInt(ctx.Context(), v, "offset", 0, maxOffset, 0)
	return errs
}

// TrackInput is GET /api/units/{id}/track?hours=.
type TrackInput struct {
	ID    string `path:"id" doc:"Unit code, for example DT-101."`
	Hours string `query:"hours" doc:"Hours back from the site clock, 0.25 to 24. Default 1."`
	hours float64
}

// Resolve is `idSchema.parse(rawId)`, then the hours.
func (in *TrackInput) Resolve(ctx huma.Context) []error {
	if errs := checkUnitID(ctx.Context(), in.ID); errs != nil {
		return errs
	}
	var errs []error
	in.hours, errs = queryHours(queryOf(ctx))
	return errs
}
