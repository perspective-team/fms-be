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
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// The inputs are checked in Resolve with the zod texts, not with Huma tags: the old controllers parsed the raw query with
// zod (an empty value is a value), and Huma treats an empty value as missing. Each Resolve checks in the order of the
// old controller.

const (
	msgUnitID     = "Kode unit tidak valid"
	msgTrackRange = "Rentang playback harus diisi, akhir setelah awal, maksimal 24 jam"

	maxExportIDs  = 100
	minTrackHours = 0.25
	maxTrackHours = 24
	locationQuery = "query."
)

// invalidInput is invalid_union: a period no member of unitPeriodQuery knows.
var invalidInput = zodx.Issue{ID: "Input tidak valid", EN: "Invalid input"}

// unitIDRe is UNIT_ID_RE (S:domain-enums.ts).
var unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)

func queryOf(ctx huma.Context) url.Values {
	u := ctx.URL()
	return u.Query()
}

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

// parseHours is `z.coerce.number().min(0.25).max(24)`: Number(raw), then the bounds. Zod 4 refuses NaN and Infinity.
func parseHours(raw string) (float64, *zodx.Issue) {
	var is zodx.Issue
	switch n := jsstr.ToNumber(raw); {
	case math.IsNaN(n):
		is = zodx.InvalidType(zodx.TypeNumber, "NaN")
	case math.IsInf(n, 0):
		is = zodx.InvalidType(zodx.TypeNumber, zodx.TypeNumber)
	case n < minTrackHours:
		is = zodx.NumBound(zodx.TypeNumber, ">=", "0.25")
	case n > maxTrackHours:
		is = zodx.NumBound(zodx.TypeNumber, "<=", "24")
	default:
		return n, nil
	}
	return 0, &is
}

// parsePeriod is parseUnitPeriod: the report period (`{ ...Object.fromEntries(sp), period: sp.get('period') ?? 'shift' }`,
// so the first `period` counts and the last value of the other keys) or yesterday, where the other keys are not read.
func parsePeriod(ctx context.Context, v url.Values) (report.PeriodQuery, []error) {
	period := report.PresetShift
	if v.Has("period") {
		period = v.Get("period")
	}
	if period == periodYesterday {
		return report.PeriodQuery{Period: period}, nil
	}
	if !slices.Contains(report.Presets, period) {
		return report.PeriodQuery{}, invalidInput.At(ctx, zodx.Query, "")
	}
	v.Set("period", period)
	q, errs := report.ParsePeriodFields(ctx, v, report.Presets)
	if errs == nil {
		errs = q.CheckRange(ctx, zodx.Query)
	}
	return q, errs
}

// parseTrack is trackQuery: period, from, to, fromAt, toAt, hours (0 when not given), then the range of a custom period
// without hours. A repeated key counts once, the last value wins.
func parseTrack(ctx context.Context, v url.Values) (q report.PeriodQuery, hours float64, errs []error) {
	if q, errs = report.ParsePeriodFields(ctx, v, trackPeriods); errs != nil {
		return q, 0, errs
	}
	if vals := v["hours"]; len(vals) > 0 {
		var is *zodx.Issue
		if hours, is = parseHours(vals[len(vals)-1]); is != nil {
			return q, 0, is.At(ctx, zodx.Query, "hours")
		}
	}
	if hours == 0 && q.Period == report.PresetCustom && !q.AtRangeOK(maxTrack) {
		return q, 0, zodx.Custom(ctx, msgTrackRange).At(ctx, zodx.Query, "toAt")
	}
	return q, hours, nil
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

// PeriodInput is GET /api/units/{id}/{performance,fuel,safety,maintenance,history}?period=: the unit is checked before
// the period.
type PeriodInput struct {
	ID     string `path:"id" doc:"Unit code, for example DT-101."`
	Period string `query:"period" doc:"One of shift, today, 7d, 30d, mtd, custom, or yesterday (old links). Default shift."`
	From   string `query:"from" doc:"Start date YYYY-MM-DD (production day), used by period=custom."`
	To     string `query:"to" doc:"End date YYYY-MM-DD, used by period=custom, needs from, at most 91 days after it."`
	FromAt string `query:"fromAt" doc:"Start of a free range, ISO datetime with offset, used by period=custom instead of from and to. Needs toAt."`
	ToAt   string `query:"toAt" doc:"End of the free range, ISO datetime with offset, after fromAt and at most 92 days later; cut to now."`
	q      report.PeriodQuery
}

// Resolve is `idSchema.parse(rawId)`, then parseUnitPeriod.
func (in *PeriodInput) Resolve(ctx huma.Context) []error {
	errs := checkUnitID(ctx.Context(), in.ID)
	if errs == nil {
		in.q, errs = parsePeriod(ctx.Context(), queryOf(ctx))
	}
	return errs
}

// TrackInput is GET /api/units/{id}/track.
type TrackInput struct {
	ID     string `path:"id" doc:"Unit code, for example DT-101."`
	Period string `query:"period" doc:"One of shift, today, custom. Default today. Not used with hours."`
	FromAt string `query:"fromAt" doc:"Start of period=custom, ISO datetime with offset."`
	ToAt   string `query:"toAt" doc:"End of period=custom, ISO datetime with offset, after fromAt and at most 24 hours later; cut to now."`
	Hours  string `query:"hours" doc:"Hours back from the site clock, 0.25 to 24, instead of the period (older clients)."`
	q      report.PeriodQuery
	hours  float64
}

// Resolve is `idSchema.parse(rawId)`, then trackQuery.
func (in *TrackInput) Resolve(ctx huma.Context) []error {
	errs := checkUnitID(ctx.Context(), in.ID)
	if errs == nil {
		in.q, in.hours, errs = parseTrack(ctx.Context(), queryOf(ctx))
	}
	return errs
}
