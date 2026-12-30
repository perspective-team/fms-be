package rollup

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/shift"
)

// queryTimeout bounds each statement (or transaction). The heaviest are the first trail run on a full telemetry
// table and ANALYZE, so it is generous.
const queryTimeout = 5 * time.Minute

// insertStateDaily is the old INSERT of refreshStateDaily (state-daily.ts:48-58). It is not in db/queries because
// sqlc cannot parse unnest() with two arrays. $1 day starts, $2 day ends, $3 until, $4 start, $5 unit (NULL: every unit).
const insertStateDaily = `
INSERT INTO unit_state_daily (day_start, unit_id, status, reason_code, operator_id, seconds)
SELECT d.day_start, l.unit_id, l.status, l.reason_code, l.operator_id,
       sum(EXTRACT(EPOCH FROM (LEAST(coalesce(l.ended_at, d.day_end), d.day_end)
                               - GREATEST(l.started_at, d.day_start))))::float8
FROM unit_state_log l
JOIN unnest($1::timestamptz[], $2::timestamptz[]) AS d(day_start, day_end)
  ON l.started_at < d.day_end AND (l.ended_at IS NULL OR l.ended_at > d.day_start)
WHERE l.started_at < $3 AND (l.ended_at IS NULL OR l.ended_at > $4)
  AND ($5::text IS NULL OR l.unit_id = $5)
GROUP BY 1, 2, 3, 4, 5`

type repository struct{ pool *pgxpool.Pool }

// stateDailyBounds is the newest day already summarised, and where to start: that day, or the oldest log interval
// when nothing is summarised yet. nil means there is none.
func (r repository) stateDailyBounds(ctx context.Context) (last, first *time.Time, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	row, err := dbgen.New(r.pool).StateDailyBounds(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("rollup: state daily bounds: %w", err)
	}
	// max() and min() come back as interface{}: a time.Time or nil (NULL)
	if t, ok := row.Last.(time.Time); ok {
		last = &t
	}
	if t, ok := row.First.(time.Time); ok {
		first = &t
	}
	return last, first, nil
}

func (r repository) replaceStateDaily(ctx context.Context, start, until time.Time, days []shift.Day) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	starts := make([]time.Time, len(days))
	ends := make([]time.Time, len(days))
	for i, d := range days {
		starts[i], ends[i] = d.Start, d.End
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("rollup: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // no-op after Commit
	if err := dbgen.New(tx).DeleteStateDaily(ctx, dbgen.DeleteStateDailyParams{FromStart: start, Until: until}); err != nil {
		return fmt.Errorf("rollup: delete state daily: %w", err)
	}
	if _, err := tx.Exec(ctx, insertStateDaily, starts, ends, until, start, nil); err != nil {
		return fmt.Errorf("rollup: insert state daily: %w", err)
	}
	return tx.Commit(ctx)
}

// RebuildStateDay summarises one unit on one production day again after its status history was corrected
// (rebuildStateDay of state-daily.ts). Run it in the transaction of the correction. A day without any rows is not
// summarised yet and is read from the log, so it stays empty: no half made summary.
func RebuildStateDay(ctx context.Context, tx dbgen.DBTX, cal shift.Calendar, unitID, date string) error {
	start, end, err := cal.ProductionDay(date)
	if err != nil {
		return fmt.Errorf("rollup: production day %s: %w", date, err)
	}
	q := dbgen.New(tx)
	has, err := q.StateDailyHasDay(ctx, start)
	if err != nil {
		return fmt.Errorf("rollup: state day: %w", err)
	}
	if !has {
		return nil
	}
	if err := q.DeleteStateDayOfUnit(ctx, dbgen.DeleteStateDayOfUnitParams{DayStart: start, UnitID: unitID}); err != nil {
		return fmt.Errorf("rollup: delete state day of %s: %w", unitID, err)
	}
	if _, err := tx.Exec(ctx, insertStateDaily, []time.Time{start}, []time.Time{end}, end, start, unitID); err != nil {
		return fmt.Errorf("rollup: insert state day of %s: %w", unitID, err)
	}
	return nil
}

// trailHoursDone is the hours in [first, last) that already have rows, as epoch ms.
func (r repository) trailHoursDone(ctx context.Context, first, last time.Time) (map[int64]struct{}, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	hours, err := dbgen.New(r.pool).TrailHoursDone(ctx, dbgen.TrailHoursDoneParams{First: first, Last: last})
	if err != nil {
		return nil, fmt.Errorf("rollup: trail hours done: %w", err)
	}
	out := make(map[int64]struct{}, len(hours))
	for _, h := range hours {
		out[h.UnixMilli()] = struct{}{}
	}
	return out, nil
}

func (r repository) deleteTrailBefore(ctx context.Context, first time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(r.pool).DeleteTrailBefore(ctx, first); err != nil {
		return fmt.Errorf("rollup: delete old trail hours: %w", err)
	}
	return nil
}

func (r repository) deleteTelemetryBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(r.pool).DeleteTelemetryBefore(ctx, cutoff)
	if err != nil {
		return 0, fmt.Errorf("rollup: telemetry retention: %w", err)
	}
	return n, nil
}

func (r repository) deleteAuthLog(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(r.pool).DeleteAuthLogOlderThan(ctx, AuthLogRetentionDays)
	if err != nil {
		return 0, fmt.Errorf("rollup: login log retention: %w", err)
	}
	return n, nil
}

// purgeCoreAuthLog deletes the old login rows of core through its function: a site account has no right on core.audit_log.
func (r repository) purgeCoreAuthLog(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(r.pool).PurgeCoreAuthLog(ctx)
	if err != nil {
		return 0, fmt.Errorf("rollup: core login log retention: %w", err)
	}
	return n, nil
}

func (r repository) analyze(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(r.pool).AnalyzeAll(ctx); err != nil {
		return fmt.Errorf("rollup: analyze: %w", err)
	}
	return nil
}
