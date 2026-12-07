-- Old text: packages/db/src/repo/trail.ts (edges, trailSegments). The old query joined three sources with UNION ALL and
-- grouped once; here each source is grouped and filtered by fleet on its own and internal/trail sums the rows by
-- segment and sorts them (same numbers, no SQL built at run time). The span of the hourly rollup is hand-written pgx
-- in internal/trail/repository.go (nullable aggregates).

-- name: TrailRaw :many
WITH p AS (
  SELECT t.unit_id, t.ts, fa.fleet_id,
         round(ST_X(t.geom) * @grid::float8)::int AS gx, round(ST_Y(t.geom) * @grid::float8)::int AS gy
  FROM telemetry t JOIN unit u ON u.id = t.unit_id
  LEFT JOIN fleet_assignment fa ON fa.unit_id = t.unit_id
    AND t.ts >= fa.started_at AND (fa.ended_at IS NULL OR t.ts < fa.ended_at)
  WHERE u.class = ANY(@hauler_classes::text[]) AND t.ts >= @window_from::timestamptz AND t.ts < @window_to::timestamptz
), s AS (
  SELECT ts, fleet_id, gx, gy, lag(gx) OVER w AS px, lag(gy) OVER w AS py, ts - lag(ts) OVER w AS gap
  FROM p WINDOW w AS (PARTITION BY unit_id ORDER BY ts)
), e AS (
  SELECT fleet_id,
         CASE WHEN (px, py) < (gx, gy) THEN px ELSE gx END AS x1,
         CASE WHEN (px, py) < (gx, gy) THEN py ELSE gy END AS y1,
         CASE WHEN (px, py) < (gx, gy) THEN gx ELSE px END AS x2,
         CASE WHEN (px, py) < (gx, gy) THEN gy ELSE py END AS y2
  FROM s WHERE ts >= @lo::timestamptz AND gap <= interval '30 seconds' AND (px, py) <> (gx, gy)
)
SELECT x1::int AS x1, y1::int AS y1, x2::int AS x2, y2::int AS y2, count(*)::int AS n
FROM e WHERE (sqlc.narg('fleet_id')::text IS NULL OR fleet_id = sqlc.narg('fleet_id')::text)
GROUP BY x1, y1, x2, y2;

-- name: TrailRollup :many
SELECT x1::int AS x1, y1::int AS y1, x2::int AS x2, y2::int AS y2, sum(n)::int AS n
FROM trail_hourly WHERE hour_start >= @from_hour::timestamptz AND hour_start < @to_hour::timestamptz
  AND (sqlc.narg('fleet_id')::text IS NULL OR fleet_id = sqlc.narg('fleet_id')::text)
GROUP BY x1, y1, x2, y2;
