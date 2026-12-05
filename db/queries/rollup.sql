-- Old text: packages/db/src/repo/state-daily.ts (refreshStateDaily), packages/db/src/repo/trail.ts (edges, refreshTrailHourly)
-- and apps/worker/src/main.ts (retention). Only the placeholders changed; the casts only give sqlc the type
-- postgres.js inferred at run time. The INSERT of unit_state_daily is in repository.go (sqlc cannot parse unnest
-- with two arrays); InsertTrailHour has its WITH moved to the top (sqlc cannot see a WITH inside a subquery).

-- name: StateDailyBounds :one
SELECT d.last, CASE WHEN d.last IS NULL THEN (SELECT min(started_at) FROM unit_state_log) ELSE d.last END AS first
FROM (SELECT max(day_start) AS last FROM unit_state_daily) d;

-- name: DeleteStateDaily :exec
DELETE FROM unit_state_daily WHERE day_start >= @from_start::timestamptz AND day_start < @until::timestamptz;

-- name: TrailHoursDone :many
SELECT DISTINCT hour_start AS h FROM trail_hourly
WHERE hour_start >= @first::timestamptz AND hour_start < @last::timestamptz;

-- name: InsertTrailHour :exec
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
  FROM s WHERE ts >= @hour_start::timestamptz AND gap <= interval '30 seconds' AND (px, py) <> (gx, gy)
)
INSERT INTO trail_hourly (hour_start, fleet_id, x1, y1, x2, y2, n)
SELECT @hour_start::timestamptz, fleet_id, x1, y1, x2, y2, count(*)::int
FROM e
GROUP BY 2, 3, 4, 5, 6
ON CONFLICT DO NOTHING;

-- name: DeleteTrailBefore :exec
DELETE FROM trail_hourly WHERE hour_start < @first::timestamptz;

-- name: DeleteTelemetryBefore :execrows
DELETE FROM telemetry WHERE ts < @cutoff::timestamptz;

-- name: DeleteAuthLogOlderThan :execrows
DELETE FROM audit_log
WHERE action IN ('login', 'logout', 'login_failed') AND ts < now() - make_interval(days => @days::int);

-- name: AnalyzeAll :exec
ANALYZE;
