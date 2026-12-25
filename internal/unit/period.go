package unit

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
)

// periodYesterday is the one period of a unit page that the reports do not have: old links still send it, the button
// Kemarin of the page sends a custom range now.
const periodYesterday = "yesterday"

// maxTrack is MAX_TRACK_MS. The GPS track has a point every 5 seconds: 24 hours is 17,280 points, under the LIMIT of
// 20,000 of the track query.
const maxTrack = 24 * time.Hour

// trackPeriods are the presets of `?period=` of the track.
var trackPeriods = []string{report.PresetShift, report.PresetToday, report.PresetCustom}

// Range is UnitRange of the old unit-period.ts: the half-open range [From, To) of a period key and its label.
type Range struct {
	Key      string
	From, To time.Time
	Label    string
}

// ResolveRange is resolveUnitPeriod: the period in production days. Every key but `yesterday` is the report period of
// the same name. Yesterday is the whole production day before the one running now, so it ends at the next day shift
// start.
// shortcut: a schedule with no DS or NS on the date of yesterday (the old productionDayIn threw, a 500) is an error here
// too, where report.ResolvePeriod falls back to the site calendar day for the other keys; only a schedule that does not
// fit its zone does this.
func ResolveRange(ctx context.Context, q report.PeriodQuery, now time.Time, cal shift.Calendar) (Range, error) {
	if q.Period != periodYesterday {
		p := report.ResolvePeriod(ctx, q, now, cal)
		return Range{Key: p.Preset, From: p.From, To: p.To, Label: p.Label}, nil
	}
	now = time.UnixMilli(now.UnixMilli()).UTC() // JS Date has milliseconds
	date := shift.PlusDays(cal.At(now).ShiftDate, -1)
	start, end, err := cal.ProductionDay(date)
	if err != nil {
		return Range{}, fmt.Errorf("unit: yesterday of %s: %w", date, err)
	}
	label := i18n.Tr(ctx, "Kemarin, {0}", format.Date(i18n.LocaleFrom(ctx), cal.Loc, start))
	return Range{Key: periodYesterday, From: start, To: end, Label: label}, nil
}

// trackWindow is trackWindow: the last `hours` hours before now when they are given (0 is not given), else the period.
func trackWindow(ctx context.Context, q report.PeriodQuery, hours float64, now time.Time, cal shift.Calendar) (from, to time.Time) {
	if hours == 0 {
		p := report.ResolvePeriod(ctx, q, now, cal)
		return p.From, p.To
	}
	// new Date(now.getTime() - hours * 3_600_000): a fractional millisecond is cut off
	ms := now.UnixMilli()
	return time.UnixMilli(int64(math.Trunc(float64(ms) - float64(hours*msPerHour)))).UTC(), time.UnixMilli(ms).UTC()
}
