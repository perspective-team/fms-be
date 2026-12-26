package unit

import (
	"context"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/shift"
)

const (
	// barMinMs: a span shorter than this is absorbed into its neighbour on the daily bar (5 minutes is about 3 px on a
	// 900 px bar).
	barMinMs = 5 * 60_000
	// eventMinS: a non-operating span of at least this many seconds is listed as an event.
	eventMinS  = 5 * 60
	eventLimit = 150
	// maxDayRows: a range of 92 days (report.MaxCustomDays) can touch 93 calendar days.
	maxDayRows = 93
)

// historyData is what getUnitHistory reads for one window.
type historyData struct {
	islands    []StateIsland
	totals     []TotalRow
	breakdowns []BreakdownRow
	ritase     []RitaseDayRow
	operators  []OperatorWindowRow
}

func (s *Service) loadHistory(ctx context.Context, id string, from, to time.Time, tz string) (d historyData, err error) {
	if d.islands, err = s.repo.StateIslands(ctx, id, from, to); err != nil {
		return d, err
	}
	if d.totals, err = s.repo.StateTotals(ctx, id, from, to); err != nil {
		return d, err
	}
	if d.breakdowns, err = s.repo.BreakdownHistory(ctx, id, from, to); err != nil {
		return d, err
	}
	if d.ritase, err = s.repo.RitasePerDay(ctx, id, from, to, tz); err != nil {
		return d, err
	}
	d.operators, err = s.repo.OperatorsInWindow(ctx, id, from, to)
	return d, err
}

// historyDayStarts is the start (ms) of every calendar day of the site that [from, to) touches: at least one, at most
// maxDayRows (the latest).
func historyDayStarts(from, to time.Time, loc *time.Location) []int64 {
	first := shift.StartOfSiteDay(from, loc).UnixMilli()
	last := shift.StartOfSiteDay(time.UnixMilli(max(from.UnixMilli(), to.UnixMilli()-1)), loc).UnixMilli()
	n := min(int64(jsmath.Round(float64(last-first)/dayMs))+1, maxDayRows)
	out := make([]int64, n)
	for i := range out {
		out[i] = last - (n-1-int64(i))*dayMs
	}
	return out
}

// History is getUnitHistory: the unit over the period [from, to) of the unit page. The totals, events, breakdowns and
// operators are exact for that range; the status bars are per calendar day of the site. 404 for an unknown unit.
func (s *Service) History(ctx context.Context, id string, from, to time.Time) (UnitHistoryDTO, error) {
	found, err := s.repo.Exists(ctx, id)
	if err != nil {
		return UnitHistoryDTO{}, err
	}
	if !found {
		return UnitHistoryDTO{}, notFound(ctx, id)
	}
	cal, err := calendarOf(ctx)
	if err != nil {
		return UnitHistoryDTO{}, err
	}
	d, err := s.loadHistory(ctx, id, from, to, cal.Loc.String())
	if err != nil {
		return UnitHistoryDTO{}, err
	}
	toMs := to.UnixMilli()
	out := UnitHistoryDTO{
		UnitID: id, From: jsjson.Time(from), To: jsjson.Time(to),
		Days:       historyDays(d, from, to, cal.Loc),
		Totals:     make([]UnitTotalDTO, len(d.totals)),
		Events:     historyEvents(d.islands, toMs),
		Breakdowns: make([]UnitBreakdownDTO, len(d.breakdowns)),
		Operators:  make([]UnitWindowOperatorDTO, len(d.operators)),
	}
	for i, t := range d.totals {
		out.Totals[i] = UnitTotalDTO{Status: t.Status, Times: t.Times, Seconds: num(t.Seconds)}
	}
	for i, b := range d.breakdowns {
		out.Breakdowns[i] = breakdownDTO(b, toMs)
	}
	for i, o := range d.operators {
		out.Operators[i] = UnitWindowOperatorDTO{ID: o.ID, Name: o.Name, Sessions: o.Sessions, Seconds: num(o.Seconds), LastLoginAt: jsjson.Time(o.LastLoginAt)}
	}
	return out, nil
}

// historyDays is the days of the window: the daily bar (timelineByDay over the merged runs), the ritase of the day and
// the part [begin, end) of the day that is in the window.
func historyDays(d historyData, from, to time.Time, loc *time.Location) []UnitHistoryDayDTO {
	dayStarts := historyDayStarts(from, to, loc)
	spans := make([]StatusSpan, len(d.islands))
	for i, x := range d.islands {
		spans[i] = StatusSpan{Status: x.Status, From: x.StartedAt.UnixMilli(), To: x.EndedAt.UnixMilli()}
	}
	bars := timelineByDay(spans, dayStarts, barMinMs)
	ritaseByDay := make(map[string]int32, len(d.ritase))
	for _, r := range d.ritase {
		ritaseByDay[string(r.Day)] = r.Ritase
	}
	days := make([]UnitHistoryDayDTO, len(dayStarts))
	for i, start := range dayStarts {
		date := shift.SiteDate(time.UnixMilli(start), loc)
		segments := make([]UnitSegmentDTO, len(bars[i]))
		for j, seg := range bars[i] {
			segments[j] = UnitSegmentDTO{Status: seg.Status, From: jsjson.TimeMs(seg.From), To: jsjson.TimeMs(seg.To)}
		}
		days[i] = UnitHistoryDayDTO{
			Date: date, Start: jsjson.TimeMs(start),
			Begin: jsjson.TimeMs(max(start, from.UnixMilli())), End: jsjson.TimeMs(min(start+dayMs, to.UnixMilli())),
			Ritase: ritaseByDay[date], Segments: segments,
		}
	}
	return days
}

// historyEvents are the non-operating runs of 5 minutes or more, newest first, at most 150.
func historyEvents(islands []StateIsland, toMs int64) []UnitEventDTO {
	events := []UnitEventDTO{}
	for _, x := range slices.Backward(islands) {
		startMs, endMs := x.StartedAt.UnixMilli(), x.EndedAt.UnixMilli()
		if x.Status == "operating" || float64(endMs-startMs)/msPerSecond < eventMinS {
			continue
		}
		if len(events) == eventLimit {
			break
		}
		events = append(events, UnitEventDTO{
			Status: x.Status, ReasonCode: x.ReasonCode, ReasonName: x.ReasonName, OperatorName: x.OperatorName,
			StartedAt: jsjson.Time(x.StartedAt), EndedAt: jsjson.Time(x.EndedAt), Seconds: seconds(startMs, endMs), Ongoing: endMs >= toMs,
		})
	}
	return events
}
