package weather

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// stateSecondsRawSQL is the `raw(lo, hi)` fragment of stateSeconds (DB:state-daily.ts:79-90) with lo = $%[1]d and
// hi = $%[2]d (the same text as internal/kpi, which keeps its own copy).
const stateSecondsRawSQL = `
    SELECT unit_id, status, reason_code, operator_id,
           EXTRACT(EPOCH FROM (ended_at - GREATEST(started_at, $%[1]d::timestamptz)))::float8 AS seconds
    FROM unit_state_log WHERE ended_at > $%[1]d AND ended_at <= $%[2]d
    UNION ALL
    SELECT l.unit_id, l.status, l.reason_code, l.operator_id,
           EXTRACT(EPOCH FROM ($%[2]d::timestamptz - GREATEST(l.started_at, $%[1]d::timestamptz)))::float8
    FROM unit u CROSS JOIN LATERAL (
      SELECT unit_id, status, reason_code, operator_id, started_at, ended_at FROM unit_state_log
      WHERE unit_id = u.id AND started_at < $%[2]d ORDER BY started_at DESC LIMIT 1) l
    WHERE l.ended_at IS NULL OR l.ended_at > $%[2]d`

// rainStandbySQL is the standby query of rainTime (DB:weather.ts:30-34); the first %s is the UNION ALL of the window
// fragments, the second is empty or `AND s.unit_id = $n`.
const rainStandbySQL = `
    SELECT s.unit_id, u.class AS cls, sum(s.seconds)::float8 AS seconds
    FROM (%s) s JOIN unit u ON u.id = s.unit_id
    WHERE s.status = 'standby' %s
    GROUP BY 1, 2`

// spans is weatherSpans (DB:weather.ts:11).
func spans(ctx context.Context, pool *pgxpool.Pool, from, to time.Time) ([]mining.WeatherSpan, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(pool).WeatherSpans(ctx, dbgen.WeatherSpansParams{ToTs: to, FromTs: from})
	if err != nil {
		return nil, fmt.Errorf("weather: spans: %w", err)
	}
	out := make([]mining.WeatherSpan, len(rows))
	for i, r := range rows {
		out[i] = mining.WeatherSpan{StartedAt: r.StartedAt, EndedAt: r.EndedAt, Condition: r.Condition}
	}
	return out, nil
}

// standby is the second half of rainTime (DB:weather.ts:30): the standby seconds per unit inside the rain windows, by
// hand because there is one UNION ALL part per window and an optional unit filter. unitID nil or empty means every unit.
func standby(ctx context.Context, pool *pgxpool.Pool, windows []mining.Window, unitID *string) ([]StandbyRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	// stateSeconds takes whole production days from unit_state_daily; here every window is read raw (see Service.Rain)
	parts := make([]string, len(windows))
	args := make([]any, 0, 2*len(windows)+1) //nolint:mnd // from and to per window, then the unit
	for i, w := range windows {
		parts[i] = fmt.Sprintf(stateSecondsRawSQL, len(args)+1, len(args)+2) //nolint:mnd // lo, hi
		args = append(args, w.From, w.To)
	}
	filter := ""
	if unitID != nil && *unitID != "" { // the old `unitId ?` test: an empty id is no filter
		args = append(args, *unitID)
		filter = fmt.Sprintf("AND s.unit_id = $%d", len(args))
	}
	rows, err := pool.Query(ctx, fmt.Sprintf(rainStandbySQL, strings.Join(parts, " UNION ALL "), filter), args...)
	if err != nil {
		return nil, fmt.Errorf("weather: rain standby: %w", err)
	}
	defer rows.Close()
	out := []StandbyRow{}
	for rows.Next() {
		var r StandbyRow
		if err := rows.Scan(&r.UnitID, &r.Cls, &r.Seconds); err != nil {
			return nil, fmt.Errorf("weather: rain standby: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("weather: rain standby: %w", err)
	}
	return out, nil
}
