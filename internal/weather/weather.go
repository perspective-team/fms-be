// Package weather holds the shared weather reads of the control-room reports: the weather_log rows of a period and the
// rain time with the standby seconds inside it. Port of weatherSpans and rainTime (DB:weather.ts). The rain formulas
// are in internal/mining; the worker's KPI has its own copy of the standby query (internal/kpi).
package weather

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/mining"
)

// Span is one weather_log row (EndedAt nil: still going).
type Span = mining.WeatherSpan

// StandbyRow is the standby seconds of one unit inside the rain windows: `{ unitId, cls, seconds }` of rainTime.
type StandbyRow struct {
	UnitID  string
	Cls     string
	Seconds float64
}

// RainTime is what rainTime returns: `{ rainS, standby }`. Standby is empty, not nil, when there is no rain.
type RainTime struct {
	RainS   float64
	Standby []StandbyRow
}

// Service reads weather and records it (SetWeather, which tells the worker and the simulator through rdb). Safe for
// concurrent use.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewService returns a Service on the pool and the Redis client.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb}
}

// Spans is weatherSpans: the weather_log rows that touch [from, to), still running ones included, in time order.
func (s *Service) Spans(ctx context.Context, from, to time.Time) ([]Span, error) {
	return spans(ctx, s.pool, from, to)
}

// Rain is rainTime: the rain seconds in [from, to) and the standby seconds per unit that fall inside the rain
// windows, for one unit when unitID is set.
//
// shortcut: the old stateSeconds took whole production days from unit_state_daily and only the rest from
// unit_state_log, using the process-wide shift schedule; this always reads unit_state_log (the same numbers, because
// the daily table is a summary of it, but a long window reads more rows). Take the shift calendar as a parameter and
// port the daily part when a report over many days is too slow.
func (s *Service) Rain(ctx context.Context, from, to time.Time, unitID *string) (RainTime, error) {
	sp, err := spans(ctx, s.pool, from, to)
	if err != nil {
		return RainTime{}, err
	}
	out := RainTime{RainS: mining.RainSeconds(sp, from, to), Standby: []StandbyRow{}}
	windows := mining.RainWindows(sp, from, to)
	if len(windows) == 0 {
		return out, nil
	}
	if out.Standby, err = standby(ctx, s.pool, windows, unitID); err != nil {
		return RainTime{}, err
	}
	return out, nil
}
