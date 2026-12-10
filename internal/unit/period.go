package unit

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Periods of a unit page (UNIT_PERIODS of A:lib/units.ts), the values of `?period=`. The default is shift.
const (
	periodShift     = "shift"
	periodToday     = "today"
	periodYesterday = "yesterday"
	period7d        = "7d"
	period30d       = "30d"
)

var unitPeriods = []string{periodShift, periodToday, periodYesterday, period7d, period30d}

// Range is UnitRange of the old unit-period.ts: the half-open range [From, To) of a period key and its label.
type Range struct {
	Key      string
	From, To time.Time
	Label    string
}

// ResolveRange is resolveUnitPeriod: the period in production days. Every key but `yesterday` is the report period of
// the same name (shift, today, 7d, 30d). Yesterday is the whole production day before the one running now, so it ends at
// the next day shift start.
// shortcut: a schedule with no DS or NS on the date of yesterday (the old productionDayIn threw, a 500) is an error here
// too, where report.ResolvePeriod falls back to the site calendar day for the other keys; only a schedule that does not
// fit its zone does this.
func ResolveRange(ctx context.Context, key string, now time.Time, cal shift.Calendar) (Range, error) {
	if key != periodYesterday {
		p := report.ResolvePeriod(ctx, report.PeriodQuery{Period: key}, now, cal)
		return Range{Key: key, From: p.From, To: p.To, Label: p.Label}, nil
	}
	now = time.UnixMilli(now.UnixMilli()).UTC() // JS Date has milliseconds
	date := shift.PlusDays(cal.At(now).ShiftDate, -1)
	start, end, err := cal.ProductionDay(date)
	if err != nil {
		return Range{}, fmt.Errorf("unit: yesterday of %s: %w", date, err)
	}
	display := sitestate.DisplayLocation(ctx, cal.Loc)
	label := i18n.Tr(ctx, "Kemarin, {0}", format.Date(i18n.LocaleFrom(ctx), display, start))
	return Range{Key: key, From: start, To: end, Label: label}, nil
}
