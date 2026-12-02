// Package rollup is the worker's periodic summaries and cleanup: unit_state_daily and trail_hourly (every 5 minutes)
// and the telemetry and login-log retention (hourly). Same logic as the old packages/db/src/repo/state-daily.ts,
// trail.ts and the `retention` timer of apps/worker/src/main.ts. The caller keeps two rollups from running at once
// (the old `rolling` flag): two DELETE + INSERT together can collide on the unique index.
package rollup

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/shift"
)

const (
	// stateGrace: a production day is summarised one hour after it closes, so late data can still arrive.
	stateGrace = time.Hour
	// trailGrace: an hour is summarised 5 minutes after it closes (late telemetry).
	trailGrace = 5 * time.Minute
	// trailKeep is how far back the hourly trail is kept (the longest trail window is 24 hours).
	trailKeep = 26 * time.Hour
	// trailGap is the longest gap between two points that still make a segment.
	trailGap = 30 * time.Second
	// trailGrid is grid cells per degree: 0.0001 degree, about 11 m at the site latitude.
	trailGrid = 10_000

	// AuthLogRetentionDays is how long login, logout and failed-login audit rows are kept (wall-clock days).
	AuthLogRetentionDays = 90

	day = 24 * time.Hour
)

// haulerClasses are the unit classes whose trail is summarised (old HAULER_CLASSES, packages/shared domain-enums.ts).
var haulerClasses = []string{"dump_truck", "adt"}

// Retained is the number of rows one Retention run deleted.
type Retained struct {
	Telemetry, AuthLog int64
}

// RefreshStateDaily fills unit_state_daily for every closed production day that has no rows yet and recomputes the
// last 2 closed days (late data, stream backlog after a restart). Safe to repeat. It returns the number of days
// written. The DELETE of the range and the INSERT run in one transaction.
func RefreshStateDaily(ctx context.Context, pool *pgxpool.Pool, cal shift.Calendar, now time.Time) (int, error) {
	r := repository{pool}
	untilDay, _, err := cal.ProductionDay(cal.At(now.Add(-stateGrace)).ShiftDate)
	if err != nil {
		return 0, fmt.Errorf("rollup: end of the closed days: %w", err)
	}
	last, first, err := r.stateDailyBounds(ctx)
	if err != nil {
		return 0, err
	}
	if first == nil {
		return 0, nil
	}
	startDate := cal.At(*first).ShiftDate
	if last != nil {
		startDate = shift.PlusDays(cal.At(*last).ShiftDate, -1)
	}
	start, _, err := cal.ProductionDay(startDate)
	if err != nil {
		return 0, fmt.Errorf("rollup: start of the days to write: %w", err)
	}
	days, err := cal.ProductionDaysBetween(start, untilDay)
	if err != nil {
		return 0, fmt.Errorf("rollup: production days: %w", err)
	}
	if len(days) == 0 {
		return 0, nil
	}
	if err := r.replaceStateDaily(ctx, start, untilDay, days); err != nil {
		return 0, err
	}
	return len(days), nil
}

// RefreshTrailHourly fills trail_hourly for every closed hour of the last 26 that has no rows yet and deletes older
// hours. An hour without telemetry has no rows, so it is checked again every run (cheap: no telemetry in range).
// It returns the number of hours computed.
func RefreshTrailHourly(ctx context.Context, pool *pgxpool.Pool, now time.Time) (int, error) {
	r := repository{pool}
	last := now.Add(-trailGrace).Truncate(time.Hour)
	first := last.Add(-trailKeep)
	done, err := r.trailHoursDone(ctx, first, last)
	if err != nil {
		return 0, err
	}
	n := 0
	for h := first; h.Before(last); h = h.Add(time.Hour) {
		if _, ok := done[h.UnixMilli()]; ok {
			continue
		}
		if err := r.insertTrailHour(ctx, h); err != nil {
			return n, err
		}
		n++
	}
	return n, r.deleteTrailBefore(ctx, first)
}

// Retention deletes telemetry older than telemetryDays before simNow (the simulation clock), then login-log audit rows
// older than AuthLogRetentionDays by the wall clock, then runs ANALYZE (planner statistics are lost when the database
// stops uncleanly, and autoanalyze only runs again after many changes). The hourly DELETE stays on the telemetry
// hypertable. On an error the counts of what was already deleted are still returned.
func Retention(ctx context.Context, pool *pgxpool.Pool, simNow time.Time, telemetryDays int) (Retained, error) {
	r := repository{pool}
	var out Retained
	var err error
	cutoff := simNow.Add(-time.Duration(telemetryDays) * day).Truncate(time.Millisecond)
	if out.Telemetry, err = r.deleteTelemetryBefore(ctx, cutoff); err != nil {
		return out, err
	}
	if out.AuthLog, err = r.deleteAuthLog(ctx); err != nil {
		return out, err
	}
	return out, r.analyze(ctx)
}
