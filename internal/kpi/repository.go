package kpi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

// queryTimeout bounds one Compute's reads (eight statements) or the target insert.
const queryTimeout = 10 * time.Second

// fleetCyclesSQL is the fleet query of W:kpi.ts:83-92, by hand because sqlc types its percentile_cont and avg
// columns as NOT NULL. $1 shift date, $2 shift code.
const fleetCyclesSQL = `
      SELECT fleet_id, count(*)::int AS n, coalesce(sum(payload), 0) AS volume,
             percentile_cont(0.5) WITHIN GROUP (ORDER BY load_s) AS load_s,
             percentile_cont(0.5) WITHIN GROUP (ORDER BY total_s - coalesce(queue_load_s, 0)) FILTER (WHERE total_s IS NOT NULL) AS ct_s,
             avg(queue_load_s) FILTER (WHERE total_s IS NOT NULL) AS queue_s,
             count(total_s)::int AS closed
      FROM cycle WHERE shift_date = $1 AND shift_code = $2 AND status <> 'suspect'
        AND fleet_id IS NOT NULL
      GROUP BY fleet_id`

// stateSecondsRawSQL is the `raw(lo, hi)` fragment of stateSeconds (DB:state-daily.ts:79-90) with lo = $%[1]d and
// hi = $%[2]d.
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

// rainStandbySQL is the standby query of rainTime (DB:weather.ts:30-34) without a unit filter; %s is the UNION ALL
// of the window fragments.
const rainStandbySQL = `
    SELECT s.unit_id, u.class AS cls, sum(s.seconds)::float8 AS seconds
    FROM (%s) s JOIN unit u ON u.id = s.unit_id
    WHERE s.status = 'standby'
    GROUP BY 1, 2`

type fleetCycle struct {
	fleetID            string
	n                  int32
	volume             float64
	loadS, ctS, queueS *float64
	closed             int32
}

type standbyRow struct {
	UnitID  string
	Cls     string
	Seconds float64
}

type rain struct {
	rainS   float64
	standby []standbyRow
}

// matValue is one row per material: cycles and volume, target, or fuel liters (n is 0 for the last two).
type matValue struct {
	code  string
	n     int32
	value float64
}

// rows is everything Compute reads (the Promise.all of W:kpi.ts:53), in query row order.
type rows struct {
	prod      []matValue
	targets   []matValue
	secs      mining.StatusSeconds
	fuel      []matValue
	overspeed int32
	alerts    int32
	fleets    []fleetCycle
	rain      rain
}

// Compute is computeKpi (W:kpi.ts:38). units is proc.units in processor order. The shift targets are ensured
// once per shift: an error there leaves the shift unmarked, so the next call tries again.
func (c *Computer) Compute(ctx context.Context, db dbgen.DBTX, sc *sitectx.Ctx, cal shift.Calendar,
	units []sitectx.UnitStatusView, now time.Time,
) (Shift, error) {
	now = time.UnixMilli(now.UnixMilli()).UTC() // the old code worked on epoch ms
	sh := cal.At(now)
	if key := sh.ShiftDate + "-" + string(sh.Code); key != c.targetShift {
		if err := ensureShiftTargets(ctx, db, sh.ShiftDate, string(sh.Code), targetsToEnsure(sc)); err != nil {
			return Shift{}, err
		}
		c.targetShift = key
	}
	r, err := load(ctx, db, sh, now, shift.StartOfSiteDay(now, cal.Loc))
	if err != nil {
		return Shift{}, err
	}
	return build(sc, c.Log, sh, now, units, r), nil
}

// ensureShiftTargets is DB:settings.ts:46: one row per material, existing targets are kept.
func ensureShiftTargets(ctx context.Context, db dbgen.DBTX, shiftDate, shiftCode string, perShift []mining.Target) error {
	if len(perShift) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	vals := make([]string, len(perShift))
	args := []any{pgnum.Date(shiftDate), shiftCode}
	for i, t := range perShift {
		vals[i] = fmt.Sprintf("($1, $2, $%d, $%d)", len(args)+1, len(args)+2) //nolint:mnd // code, then target
		args = append(args, t.Code, t.Value)
	}
	q := "INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES " +
		strings.Join(vals, ", ") + " ON CONFLICT DO NOTHING"
	if _, err := db.Exec(ctx, q, args...); err != nil {
		return fmt.Errorf("kpi: ensure shift targets %s %s: %w", shiftDate, shiftCode, err)
	}
	return nil
}

func load(ctx context.Context, db dbgen.DBTX, sh shift.Info, now, dayStart time.Time) (rows, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	r := rows{secs: mining.StatusSeconds{}}
	date := pgnum.Date(sh.ShiftDate)
	code := string(sh.Code)
	prod, err := q.KpiProduction(ctx, dbgen.KpiProductionParams{ShiftDate: date, ShiftCode: code})
	if err != nil {
		return r, fmt.Errorf("kpi: production: %w", err)
	}
	for _, x := range prod {
		r.prod = append(r.prod, matValue{x.MaterialCode, x.N, x.Volume})
	}
	targets, err := q.KpiTargets(ctx, dbgen.KpiTargetsParams{ShiftDate: date, ShiftCode: code})
	if err != nil {
		return r, fmt.Errorf("kpi: targets: %w", err)
	}
	for _, x := range targets {
		r.targets = append(r.targets, matValue{code: x.MaterialCode, value: x.Target})
	}
	tm, err := q.KpiStatusSeconds(ctx, dbgen.KpiStatusSecondsParams{Now: now, ShiftStart: sh.Start, Classes: productionClasses})
	if err != nil {
		return r, fmt.Errorf("kpi: status seconds: %w", err)
	}
	for _, x := range tm {
		r.secs[mining.UnitStatus(x.Status)] = x.Seconds
	}
	fuel, err := q.KpiFuelByMaterial(ctx, dbgen.KpiFuelByMaterialParams{ShiftStart: sh.Start, ShiftEnd: sh.End})
	if err != nil {
		return r, fmt.Errorf("kpi: fuel: %w", err)
	}
	for _, x := range fuel {
		r.fuel = append(r.fuel, matValue{code: x.MaterialCode, value: x.Liter})
	}
	if r.overspeed, err = q.KpiOverspeedSince(ctx, dayStart); err != nil {
		return r, fmt.Errorf("kpi: overspeed: %w", err)
	}
	if r.alerts, err = q.KpiOpenAlerts(ctx); err != nil {
		return r, fmt.Errorf("kpi: open alerts: %w", err)
	}
	if r.fleets, err = fleetCycles(ctx, db, date, code); err != nil {
		return r, err
	}
	if r.rain, err = rainTime(ctx, db, sh.Start, now); err != nil {
		return r, err
	}
	return r, nil
}

func fleetCycles(ctx context.Context, db dbgen.DBTX, date pgnum.Date, code string) ([]fleetCycle, error) {
	rs, err := db.Query(ctx, fleetCyclesSQL, date, code)
	if err != nil {
		return nil, fmt.Errorf("kpi: fleet cycles: %w", err)
	}
	defer rs.Close()
	var out []fleetCycle
	for rs.Next() {
		var c fleetCycle
		if err := rs.Scan(&c.fleetID, &c.n, &c.volume, &c.loadS, &c.ctS, &c.queueS, &c.closed); err != nil {
			return nil, fmt.Errorf("kpi: fleet cycles: %w", err)
		}
		out = append(out, c)
	}
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("kpi: fleet cycles: %w", err)
	}
	return out, nil
}

// rainTime is DB:weather.ts:22 without a unit: the rain seconds in [from, to) and the standby seconds per unit
// inside the rain windows.
func rainTime(ctx context.Context, db dbgen.DBTX, from, to time.Time) (rain, error) {
	rs, err := dbgen.New(db).KpiWeatherSpans(ctx, dbgen.KpiWeatherSpansParams{Until: to, Since: from})
	if err != nil {
		return rain{}, fmt.Errorf("kpi: weather spans: %w", err)
	}
	spans := make([]mining.WeatherSpan, len(rs))
	for i, s := range rs {
		spans[i] = mining.WeatherSpan{StartedAt: s.StartedAt, EndedAt: s.EndedAt, Condition: s.Condition}
	}
	out := rain{rainS: mining.RainSeconds(spans, from, to), standby: []standbyRow{}}
	windows := mining.RainWindows(spans, from, to)
	if len(windows) == 0 {
		return out, nil
	}
	// stateSeconds takes whole production days from unit_state_daily, but a rain window lies inside the running
	// shift, which never holds a whole production day (days start at a DS shift start), so every window is raw.
	parts := make([]string, len(windows))
	args := make([]any, 0, 2*len(windows)) //nolint:mnd // from and to per window
	for i, w := range windows {
		parts[i] = fmt.Sprintf(stateSecondsRawSQL, len(args)+1, len(args)+2) //nolint:mnd // lo, hi
		args = append(args, w.From, w.To)
	}
	sb, err := db.Query(ctx, fmt.Sprintf(rainStandbySQL, strings.Join(parts, " UNION ALL ")), args...)
	if err != nil {
		return rain{}, fmt.Errorf("kpi: rain standby: %w", err)
	}
	defer sb.Close()
	for sb.Next() {
		var x standbyRow
		if err := sb.Scan(&x.UnitID, &x.Cls, &x.Seconds); err != nil {
			return rain{}, fmt.Errorf("kpi: rain standby: %w", err)
		}
		out.standby = append(out.standby, x)
	}
	if err := sb.Err(); err != nil {
		return rain{}, fmt.Errorf("kpi: rain standby: %w", err)
	}
	return out, nil
}
