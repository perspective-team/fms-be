// Package report holds what every report and export of the api shares. period.go ports
// M:reports/period.ts: the period query and its resolution to production-day boundaries.
package report

import (
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// PeriodPreset is the `period` query value (old PERIOD_PRESETS).
type PeriodPreset = string

// Period presets.
const (
	PresetShift  PeriodPreset = "shift"
	PresetToday  PeriodPreset = "today"
	Preset7d     PeriodPreset = "7d"
	Preset30d    PeriodPreset = "30d"
	PresetMTD    PeriodPreset = "mtd"
	PresetCustom PeriodPreset = "custom"
)

// MaxCustomDays is the exclusive limit of days between from and to (so at most 91 days apart, 92 dates). A longer range
// means thousands of shifts computed in one request. The error text keeps the old "92 hari".
const MaxCustomDays = 92

const (
	secondsPerDay  = 86_400
	lastDaysShort  = 6               // 7d starts 6 production days before today
	lastDaysLong   = 29              // 30d starts 29 production days before today
	monthPrefixLen = len("2006-01-") // "YYYY-MM-" of a shift date, then "01"
	msgCustomRange = "Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"
	msgAtRange     = "Waktu akhir harus setelah waktu awal, maksimal 92 hari"
)

// Presets is PERIOD_PRESETS, in the order the enum issue lists them.
var Presets = []PeriodPreset{PresetShift, PresetToday, Preset7d, Preset30d, PresetMTD, PresetCustom}

// isoDateTime is zod 4.6.7 `z.iso.datetime({ offset: true })` (same regex as internal/breakdown).
var isoDateTime = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|` +
	`\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))` +
	`T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)

// PeriodQuery is periodQuery (periodFields plus limitCustomRange): `period` (default today), `from` and `to` as
// YYYY-MM-DD dates, `fromAt` and `toAt` as ISO datetimes with an offset. For a custom period `to` needs `from`, must not
// be before it, and may be at most MaxCustomDays apart; fromAt and toAt go together on every period, end after start.
// Resolve reads the raw query like `Object.fromEntries(searchParams)` (a repeated key counts once, the last value wins,
// an empty value is a value) and checks in zod's order: period, from, to, fromAt, toAt, then the two ranges. It sets
// Period to its default. There are no Huma enum or format tags, because Huma treats an empty value as missing and checks
// only the first of a repeated key.
// shortcut: a query string Go's url.ParseQuery cannot read (a bad %-escape, a ";") loses that pair where
// URLSearchParams keeps it as text; upgrade if a client ever sends one.
type PeriodQuery struct {
	Period string `query:"period" doc:"One of shift, today, 7d, 30d, mtd, custom. Default today."`
	From   string `query:"from" doc:"Start date YYYY-MM-DD (production day), used by period=custom. Default the site date of now."`
	To     string `query:"to" doc:"End date YYYY-MM-DD, used by period=custom, needs from, not before from and at most 91 days after it (MaxCustomDays is the exclusive limit). Default from."`
	FromAt string `query:"fromAt" doc:"Start of a free range, ISO datetime with offset, used by period=custom instead of from and to. Needs toAt."`
	ToAt   string `query:"toAt" doc:"End of the free range, ISO datetime with offset, after fromAt and at most 92 days later; cut to now. Needs fromAt."`
}

// Resolve validates the query like the old zod schema, with the zod texts that httpx renders, and fills in the defaults.
func (q *PeriodQuery) Resolve(ctx huma.Context) []error {
	c, u := ctx.Context(), ctx.URL()
	parsed, errs := ParsePeriodFields(c, u.Query(), Presets)
	if errs == nil {
		errs = parsed.CheckRange(c, zodx.Query)
	}
	if errs == nil {
		*q = parsed
	}
	return errs
}

// lastValue is the value Object.fromEntries keeps: the last of a repeated key.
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

// IsDateTime is the format check of `z.iso.datetime({ offset: true })`.
func IsDateTime(s string) bool { return isoDateTime.MatchString(s) }

// instant is Date.parse of a text IsDateTime accepts: milliseconds, further digits are cut.
func instant(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return time.UnixMilli(t.UnixMilli()).UTC()
}

// ParsePeriodFields is periodFields.safeParse over the query: the parsed fields, or the first issue. allowed are the
// values of `period` (default today). The ranges are CheckRange, because a schema that extends periodFields checks its
// own fields in between.
func ParsePeriodFields(ctx context.Context, v url.Values, allowed []PeriodPreset) (PeriodQuery, []error) {
	q := PeriodQuery{Period: PresetToday}
	if p, ok := lastValue(v, "period"); ok {
		if !slices.Contains(allowed, p) {
			return q, zodx.Enum(allowed).At(ctx, zodx.Query, "period")
		}
		q.Period = p
	}
	for _, f := range []struct {
		key   string
		dst   *string
		valid func(string) bool
		issue zodx.Issue
	}{
		{"from", &q.From, isDate, zodx.ISODate},
		{"to", &q.To, isDate, zodx.ISODate},
		{"fromAt", &q.FromAt, IsDateTime, zodx.ISODateTime},
		{"toAt", &q.ToAt, IsDateTime, zodx.ISODateTime},
	} {
		s, ok := lastValue(v, f.key)
		if !ok {
			continue
		}
		if !f.valid(s) {
			return q, f.issue.At(ctx, zodx.Query, f.key)
		}
		*f.dst = s
	}
	return q, nil
}

// CheckRange is the two refines of limitCustomRange over valid fields: first `to` of a custom period, then `toAt`, which
// is checked on every period. src is zodx.Query or zodx.Body.
func (q PeriodQuery) CheckRange(ctx context.Context, src string) []error {
	switch {
	case !customRangeOK(q):
		return zodx.Custom(ctx, msgCustomRange).At(ctx, src, "to")
	case (q.FromAt != "" || q.ToAt != "") && !q.AtRangeOK(MaxCustomDays*secondsPerDay*time.Second):
		return zodx.Custom(ctx, msgAtRange).At(ctx, src, "toAt")
	}
	return nil
}

// AtRangeOK tells whether fromAt and toAt are both given, toAt after fromAt and at most limit later.
func (q PeriodQuery) AtRangeOK(limit time.Duration) bool {
	if q.FromAt == "" || q.ToAt == "" {
		return false
	}
	ms := instant(q.ToAt).UnixMilli() - instant(q.FromAt).UnixMilli()
	return ms > 0 && ms <= limit.Milliseconds()
}

// customRangeOK is the first refine of limitCustomRange: only a custom period with a `to` is checked.
func customRangeOK(q PeriodQuery) bool {
	if q.Period != PresetCustom || q.To == "" {
		return true
	}
	if q.From == "" {
		return false
	}
	from, errFrom := time.Parse(time.DateOnly, q.From)
	to, errTo := time.Parse(time.DateOnly, q.To)
	if errFrom != nil || errTo != nil {
		return false
	}
	days := (to.Unix() - from.Unix()) / secondsPerDay // both are UTC midnights, so an exact number of days
	return days >= 0 && days < MaxCustomDays
}

// Period is a resolved report period: the half-open range [From, To) and its label.
type Period struct {
	Preset   string
	From, To time.Time
	Label    string
}

// day is the production day of a date. A date that has no DS or NS in the schedule (the old productionDayIn threw, so
// the request ended in a 500) falls back to the site calendar day, and logs it: a report never crashes on a bad schedule.
func day(ctx context.Context, cal shift.Calendar, date string) (start, end time.Time) {
	start, end, err := cal.ProductionDay(date)
	if err != nil {
		slog.WarnContext(ctx, "report period: no DS or NS in the shift schedule, using the site calendar day", "date", date, "err", err)
		return siteMidnight(cal, date), siteMidnight(cal, shift.PlusDays(date, 1))
	}
	return start, end
}

// dsStart is shiftByDateIn(date, 'DS').start, with the same fallback as day.
func dsStart(ctx context.Context, cal shift.Calendar, date string) time.Time {
	info, err := cal.ByDate(date, shift.DS)
	if err != nil {
		slog.WarnContext(ctx, "report period: no DS in the shift schedule, using the site midnight", "date", date, "err", err)
		return siteMidnight(cal, date)
	}
	return info.Start
}

func siteMidnight(cal shift.Calendar, date string) time.Time {
	t, _ := time.ParseInLocation(time.DateOnly, date, cal.Loc) // date is a valid YYYY-MM-DD here
	return t.UTC()
}

// ResolvePeriod is resolvePeriod: the period in mining production days (DS start to the next DS start by the shift
// schedule, 23 or 25 hours on a change day), or for a custom period with fromAt and toAt that exact range, both ends cut
// to now (a start in the future gives an empty range). Every report query uses [From, To) on the same boundaries. Times
// in the label are in the site zone of cal. cal needs a zone (shift.NewCalendar checks it).
func ResolvePeriod(ctx context.Context, q PeriodQuery, now time.Time, cal shift.Calendar) Period {
	now = time.UnixMilli(now.UnixMilli()).UTC() // JS Date has milliseconds
	l := i18n.LocaleFrom(ctx)
	fmtDate := func(t time.Time) string { return format.Date(l, cal.Loc, t) }
	cur := cal.At(now)
	prodDate := cur.ShiftDate // a night shift counts for the date it started
	dayStart, _ := day(ctx, cal, prodDate)
	switch q.Period {
	case PresetShift:
		return Period{PresetShift, cur.Start, now, i18n.TrData(ctx, cur.Name) + ", " + fmtDate(cur.Start)}
	case Preset7d:
		from, _ := day(ctx, cal, shift.PlusDays(prodDate, -lastDaysShort))
		return Period{Preset7d, from, now, i18n.Tr(ctx, "7 hari terakhir")}
	case Preset30d:
		from, _ := day(ctx, cal, shift.PlusDays(prodDate, -lastDaysLong))
		return Period{Preset30d, from, now, i18n.Tr(ctx, "30 hari terakhir")}
	case PresetMTD:
		return Period{PresetMTD, dsStart(ctx, cal, prodDate[:monthPrefixLen]+"01"), now, i18n.Tr(ctx, "Bulan ini (MTD)")}
	case PresetCustom:
		if q.FromAt != "" && q.ToAt != "" {
			to := minTime(instant(q.ToAt), now)
			from := minTime(instant(q.FromAt), to)
			dt := func(t time.Time) string { return fmtDate(t) + " " + format.Time(l, cal.Loc, t) } // fmtDateTime
			return Period{PresetCustom, from, to, i18n.Tr(ctx, "{0} sampai {1}", dt(from), dt(to))}
		}
		from := q.From
		if from == "" {
			from = shift.SiteDate(now, cal.Loc)
		}
		to := q.To
		if to == "" {
			to = from
		}
		start, _ := day(ctx, cal, from)
		lastStart, lastEnd := day(ctx, cal, to)
		label := i18n.Tr(ctx, "{0} sampai {1}", fmtDate(start), fmtDate(lastStart))
		if from == to {
			label = fmtDate(start)
		}
		return Period{PresetCustom, start, minTime(now, lastEnd), label}
	}
	// today, and a preset nobody validated
	return Period{PresetToday, dayStart, now, i18n.Tr(ctx, "Hari ini, {0}", fmtDate(dayStart))}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
