// Package trail serves GET /api/site/trail (M:site/trail.*): where the haulers drove, as grid cell segments with the
// number of passes. The worker keeps the closed hours in `trail_hourly` (internal/rollup through InsertHour), so a window
// reads the rollup for its whole hours and the raw telemetry only at its edges.
package trail

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/mining"
)

const (
	// Grid is the grid cells per degree: 0,0001 degree, about 11 m at the site latitude (TRAIL_GRID of the old repo).
	Grid = 10_000
	// gap is how far before the window the first point of a segment may lie, so a cut hour keeps its edge segments (GAP_MS).
	gap = 30 * time.Second
	// snapDeg: a point this close to an active road is moved onto it (degrees, about 20 m; SNAP_DEG).
	// shortcut: degrees equal metres only near the equator (site latitude < 2), use geography for a site far from it.
	snapDeg = 0.00018
	// stepDeg is the point spacing when a road piece is split (degrees, about 5,5 m = half a cell; STEP_DEG), so the cells
	// of a piece are always neighbours.
	stepDeg   = 0.00005
	hour      = int64(time.Hour / time.Millisecond)
	queryTime = 60 * time.Second
	// rollupTime bounds one hour of the worker rollup (the first run on a full telemetry table is the heaviest).
	rollupTime = 5 * time.Minute
)

// Row is a segment between two grid cells (whole cells, cell / Grid = degrees), the direction normalised, with the number
// of passes N, the number of units NU, at most 6 units with the most passes (Units, passes in UnitN, same order), the
// fleets of those units and the line ends Pts [lon1, lat1, lon2, lat2] moved onto a road when the cell is near one
// (TrailRow of the old repo).
type Row struct {
	X1, Y1, X2, Y2, N, NU int32
	Units                 []string
	UnitN                 []int32
	Fleets                []string
	Pts                   []float64
}

// Repository is the SQL side of trail.ts. Safe for concurrent use.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository returns a Repository on the pool.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func wrap(what string, err error) error { return fmt.Errorf("trail: %s: %w", what, err) }

// edges is edges(sql, from, to) of trail.ts with the named arguments of part p (`<p>lo`, `<p>hi`, `<p>pre`): segments
// (unit_id, fleet_id, x1, y1, x2, y2) whose second point is in [lo, hi); the first point may be 30 s before lo. A point near
// an active road is moved onto the nearest one; two points in a row on the same road become that piece of road (split
// per cell), otherwise a straight line. The fleet is the assignment active at the second point. Every argument is a
// named pgx argument; p is a constant of this file, never input.
func edges(p string) string {
	return `
    WITH p AS (
      SELECT t.unit_id, t.ts, fa.fleet_id, r.id AS rid, r.f, coalesce(r.g, t.geom) AS g
      FROM telemetry t JOIN unit u ON u.id = t.unit_id
      LEFT JOIN fleet_assignment fa ON fa.unit_id = t.unit_id
        AND t.ts >= fa.started_at AND (fa.ended_at IS NULL OR t.ts < fa.ended_at)
      LEFT JOIN LATERAL (
        SELECT rs.id, ST_LineLocatePoint(rs.geom, t.geom) AS f, ST_ClosestPoint(rs.geom, t.geom) AS g
        FROM road_segment rs WHERE rs.is_active AND ST_DWithin(rs.geom, t.geom, @snap::float8)
        ORDER BY rs.geom <-> t.geom LIMIT 1
      ) r ON true
      WHERE u.class = ANY(@hauler_classes::text[]) AND t.ts >= @` + p + `pre::timestamptz AND t.ts < @` + p + `hi::timestamptz
    ), s AS (
      SELECT unit_id, ts, fleet_id, rid, f, g,
             lag(rid) OVER w AS prid, lag(f) OVER w AS pf, lag(g) OVER w AS pg, ts - lag(ts) OVER w AS gap
      FROM p WINDOW w AS (PARTITION BY unit_id ORDER BY ts)
    ), e AS (
      SELECT s.unit_id, s.fleet_id,
             round(ST_X(ST_StartPoint(v.geom)) * @grid::float8)::int AS px,
             round(ST_Y(ST_StartPoint(v.geom)) * @grid::float8)::int AS py,
             round(ST_X(ST_EndPoint(v.geom)) * @grid::float8)::int AS gx,
             round(ST_Y(ST_EndPoint(v.geom)) * @grid::float8)::int AS gy
      FROM s LEFT JOIN road_segment rs ON rs.id = s.rid AND s.rid = s.prid,
           ST_DumpSegments(ST_RemoveRepeatedPoints(ST_SnapToGrid(CASE WHEN rs.id IS NOT NULL
             THEN ST_Segmentize(ST_LineSubstring(rs.geom, least(s.pf, s.f), greatest(s.pf, s.f)), @step::float8)
             ELSE ST_MakeLine(s.pg, s.g) END, @cellDeg::float8))) v
      WHERE s.ts >= @` + p + `lo::timestamptz AND s.gap <= interval '30 seconds'
    )
    SELECT unit_id, fleet_id,
           CASE WHEN (px, py) < (gx, gy) THEN px ELSE gx END AS x1,
           CASE WHEN (px, py) < (gx, gy) THEN py ELSE gy END AS y1,
           CASE WHEN (px, py) < (gx, gy) THEN gx ELSE px END AS x2,
           CASE WHEN (px, py) < (gx, gy) THEN gy ELSE py END AS y2
    FROM e WHERE (px, py) <> (gx, gy)`
}

// edgeArgs are the arguments every edges part needs.
func edgeArgs() pgx.NamedArgs {
	return pgx.NamedArgs{
		"snap": snapDeg, "step": stepDeg, "grid": float64(Grid), "cellDeg": 1.0 / Grid, "hauler_classes": mining.HaulerClasses,
	}
}

// window sets the arguments of edges part p for [lo, hi).
func window(args pgx.NamedArgs, p string, lo, hi time.Time) {
	args[p+"lo"], args[p+"hi"], args[p+"pre"] = lo, hi, lo.Add(-gap)
}

// noJit runs fn in a transaction with `SET LOCAL jit = off` (noJit of trail.ts): the cost estimate of the road snap is
// high, and Postgres JIT then spent 2 to 4,5 s compiling a query that itself takes < 0,5 s.
func (r *Repository) noJit(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL jit = off"); err != nil {
			return wrap("jit off", err)
		}
		return fn(tx)
	})
}

const insertHourSQL = `
INSERT INTO trail_hourly (hour_start, unit_id, fleet_id, x1, y1, x2, y2, n)
SELECT @hour::timestamptz, unit_id, fleet_id, x1, y1, x2, y2, count(*)::int
FROM (`

// InsertHour sums the segments of one closed hour per unit and fleet into trail_hourly (refreshTrailHourly), without JIT.
func (r *Repository) InsertHour(ctx context.Context, h time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, rollupTime)
	defer cancel()
	args := edgeArgs()
	args["hour"] = h
	window(args, "a", h, h.Add(time.Hour))
	return r.noJit(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insertHourSQL+edges("a")+`) e
GROUP BY 2, 3, 4, 5, 6, 7
ON CONFLICT DO NOTHING`, args); err != nil {
			return wrap("insert hour "+h.Format(time.RFC3339), err)
		}
		return nil
	})
}

// ceilDiv and floorDiv are Math.ceil(a / b) and Math.floor(a / b) of two positive integers.
func ceilDiv(a, b int64) int64  { return (a + b - 1) / b }
func floorDiv(a, b int64) int64 { return a / b }

const spanSQL = `SELECT min(hour_start), max(hour_start) FROM trail_hourly WHERE hour_start >= $1 AND hour_start < $2`

// rawPart is the `raw` part of trailIn: one pass per segment.
func rawPart(p string) string {
	return `SELECT unit_id, fleet_id, x1, y1, x2, y2, 1 AS n FROM (` + edges(p) + `) r`
}

const rollupPart = `
      SELECT unit_id, fleet_id, x1, y1, x2, y2, n FROM trail_hourly
      WHERE hour_start >= @cs::timestamptz AND hour_start < @ce::timestamptz`

// finalSQL is the last query of trailIn over the parts: cells merged `cell` x `cell` (a segment inside one merged cell is
// dropped), passes per unit, then per segment with the 6 units with the most passes, the fleets, and the line ends moved
// onto the nearest active road within one merged cell.
const finalSQL = `
    WITH c AS (
      SELECT unit_id, fleet_id, n,
             floor(x1::float8 / @cell::float8)::int * @cell::int AS a, floor(y1::float8 / @cell::float8)::int * @cell::int AS b,
             floor(x2::float8 / @cell::float8)::int * @cell::int AS c, floor(y2::float8 / @cell::float8)::int * @cell::int AS d
      FROM (%s) e
      WHERE (@fleet_id::text IS NULL OR fleet_id = @fleet_id::text)
    ), s AS (
      SELECT unit_id, fleet_id, n,
             CASE WHEN (a, b) <= (c, d) THEN a ELSE c END AS x1, CASE WHEN (a, b) <= (c, d) THEN b ELSE d END AS y1,
             CASE WHEN (a, b) <= (c, d) THEN c ELSE a END AS x2, CASE WHEN (a, b) <= (c, d) THEN d ELSE b END AS y2
      FROM c WHERE (a, b) <> (c, d)
    ), u AS (
      SELECT x1, y1, x2, y2, unit_id, min(fleet_id) AS fleet_id, sum(n) AS n
      FROM s GROUP BY x1, y1, x2, y2, unit_id
    ), f AS (
      SELECT x1, y1, x2, y2, sum(n)::int AS n, count(*)::int AS nu,
             (array_agg(unit_id ORDER BY n DESC, unit_id))[1:6] AS units,
             (array_agg(n::int ORDER BY n DESC, unit_id))[1:6] AS unit_n,
             coalesce(array_agg(DISTINCT fleet_id) FILTER (WHERE fleet_id IS NOT NULL), '{}') AS fleets
      FROM u GROUP BY x1, y1, x2, y2
    ), k AS (
      SELECT DISTINCT v.x, v.y, ST_SetSRID(ST_MakePoint(v.x::float8 / @grid::float8, v.y::float8 / @grid::float8), 4326) AS g
      FROM f, LATERAL (VALUES (x1, y1), (x2, y2)) v(x, y)
    ), p AS (
      SELECT k.x, k.y, coalesce(r.g, k.g) AS g FROM k LEFT JOIN LATERAL (
        SELECT ST_ClosestPoint(rs.geom, k.g) AS g FROM road_segment rs
        WHERE rs.is_active AND ST_DWithin(rs.geom, k.g, @near::float8)
        ORDER BY rs.geom <-> k.g LIMIT 1
      ) r ON true
    )
    SELECT f.x1, f.y1, f.x2, f.y2, f.n, f.nu, f.units, f.unit_n, f.fleets,
           ARRAY[ST_X(p1.g), ST_Y(p1.g), ST_X(p2.g), ST_Y(p2.g)] AS pts
    FROM f JOIN p p1 ON p1.x = f.x1 AND p1.y = f.y1 JOIN p p2 ON p2.x = f.x2 AND p2.y = f.y2
    ORDER BY x1, y1, x2, y2`

// Segments is trailSegments: the trail of [from, to), optionally one fleet, with cells merged cell x cell: whole hours
// that were summarised from the rollup, the rest from the telemetry, in one transaction without JIT.
func (r *Repository) Segments(ctx context.Context, from, to time.Time, fleetID *string, cell int) ([]Row, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTime)
	defer cancel()
	var out []Row
	err := r.noJit(ctx, func(tx pgx.Tx) error {
		args := edgeArgs()
		args["cell"], args["fleet_id"], args["near"] = cell, fleetID, float64(cell)/Grid
		h0 := ceilDiv(from.UnixMilli(), hour) * hour
		h1 := floorDiv(to.UnixMilli(), hour) * hour
		var cs, cm *time.Time
		if h1 > h0 {
			if err := tx.QueryRow(ctx, spanSQL, time.UnixMilli(h0).UTC(), time.UnixMilli(h1).UTC()).Scan(&cs, &cm); err != nil {
				return wrap("rollup span", err)
			}
		}
		all := rawPart("a")
		window(args, "a", from, to)
		if cs != nil && cm != nil {
			ce := cm.Add(time.Hour)
			args["cs"], args["ce"] = *cs, ce
			all = rollupPart
			if from.UnixMilli() < cs.UnixMilli() {
				all += " UNION ALL " + rawPart("a")
				window(args, "a", from, *cs)
			}
			if ce.UnixMilli() < to.UnixMilli() {
				all += " UNION ALL " + rawPart("b")
				window(args, "b", ce, to)
			}
		}
		rows, err := tx.Query(ctx, fmt.Sprintf(finalSQL, all), args)
		if err != nil {
			return wrap("segments", err)
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Row, error) {
			var s Row
			err := row.Scan(&s.X1, &s.Y1, &s.X2, &s.Y2, &s.N, &s.NU, &s.Units, &s.UnitN, &s.Fleets, &s.Pts)
			return s, err
		})
		if err != nil {
			return wrap("segments rows", err)
		}
		return nil
	})
	return out, err
}
