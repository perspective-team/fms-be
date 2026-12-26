-- name: KpiProduction :many
SELECT material_code, count(*)::int AS n, coalesce(sum(payload), 0)::numeric AS volume FROM cycle
WHERE shift_date = @shift_date AND shift_code = @shift_code AND status <> 'suspect'
GROUP BY material_code;

-- name: KpiTargets :many
SELECT material_code, target FROM shift_target WHERE shift_date = @shift_date AND shift_code = @shift_code;

-- name: KpiStatusSeconds :many
SELECT l.status, sum(EXTRACT(EPOCH FROM (LEAST(coalesce(l.ended_at, @now::timestamptz), @now::timestamptz)
                                        - GREATEST(l.started_at, @shift_start::timestamptz))))::float8 AS seconds
FROM unit_state_log l JOIN unit u ON u.id = l.unit_id
WHERE u.class = ANY(@classes::text[])
  AND l.started_at < @now::timestamptz AND (l.ended_at IS NULL OR l.ended_at > @shift_start::timestamptz)
GROUP BY l.status;

-- name: KpiFuelByMaterial :many
WITH unit_mat AS (
  SELECT fa.unit_id, f.material_code FROM fleet_assignment fa JOIN fleet f ON f.id = fa.fleet_id WHERE fa.ended_at IS NULL
  UNION SELECT f.loader_unit_id, f.material_code FROM fleet f WHERE f.is_active AND f.loader_unit_id IS NOT NULL
)
SELECT um.material_code, coalesce(sum(fh.fuel_used_l), 0)::numeric AS liter
FROM fuel_hourly fh JOIN unit_mat um ON um.unit_id = fh.unit_id
WHERE fh.hour_start >= @shift_start::timestamptz AND fh.hour_start < @shift_end::timestamptz
GROUP BY um.material_code;

-- name: KpiOverspeedSince :one
SELECT count(*)::int AS n FROM overspeed_event WHERE started_at >= @since::timestamptz;

-- name: KpiOpenAlerts :one
SELECT count(*)::int AS n FROM alert WHERE status IN ('open', 'acknowledged', 'in_progress');

-- name: KpiWeatherSpans :many
SELECT started_at, ended_at, condition FROM weather_log
WHERE started_at < @until::timestamptz AND (ended_at IS NULL OR ended_at > @since::timestamptz)
ORDER BY started_at;

-- Old text: apps/worker/src/kpi.ts (computeKpi) and packages/db/src/repo/weather.ts (weatherSpans).
-- Only the placeholders changed; the ::numeric on the coalesce(sum()) columns only gives sqlc the type postgres.js
-- read at run time. In internal/kpi/repository.go instead: the ensureShiftTargets INSERT (one row per material) and
-- the rain standby query (one UNION ALL part per rain window), built at run time, and the fleet cycle query, whose
-- percentile_cont/avg columns sqlc types as NOT NULL although they are NULL for a fleet without matching cycles.
-- (File note at the end: sqlc would turn a header comment into the doc of the first query.)
