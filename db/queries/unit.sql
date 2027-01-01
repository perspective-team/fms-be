-- Old text: M:units/units.repository.ts. Only the placeholders changed; `ST_X(geom)`, greatest/least and the literal
-- columns are cast because sqlc cannot type them. The queries that return a nullable aggregate or a jsonb scalar
-- (listUnits and the cycle aggregate of unitShiftStats) are hand-written pgx in internal/unit/repository.go.

-- name: UnitExists :one
SELECT id FROM unit WHERE id = @id::text;

-- name: UnitClass :one
SELECT class AS cls FROM unit WHERE id = @id::text;

-- name: UnitShiftFuel :one
SELECT coalesce(sum(fuel_used_l), 0)::float8 AS liter FROM fuel_hourly
WHERE unit_id = @unit_id::text AND hour_start >= @from_ts::timestamptz AND hour_start < @to_ts::timestamptz;

-- name: UnitShiftOverspeed :one
SELECT count(*)::int AS n FROM overspeed_event
WHERE unit_id = @unit_id::text AND started_at >= @from_ts::timestamptz AND started_at < @to_ts::timestamptz;

-- name: UnitLastHm :many
SELECT u.id AS unit_id, coalesce(t.hm, u.hm_start)::float8 AS hm
FROM unit u
LEFT JOIN LATERAL (
  SELECT hm FROM telemetry WHERE unit_id = u.id AND hm IS NOT NULL ORDER BY ts DESC LIMIT 1
) t ON true
WHERE u.is_active AND (sqlc.narg('unit_id')::text IS NULL OR u.id = sqlc.narg('unit_id')::text)
ORDER BY u.id;

-- name: UnitLastBreakdownHm :one
SELECT hm_at_report::float8 AS hm, reported_at, engine_seconds FROM breakdown
WHERE unit_id = @unit_id::text AND hm_at_report IS NOT NULL
ORDER BY reported_at DESC LIMIT 1;

-- name: UnitOpenLoginAt :one
SELECT login_at FROM operator_session WHERE unit_id = @unit_id::text AND logout_at IS NULL
ORDER BY login_at DESC LIMIT 1;

-- name: UnitTrackPoints :many
SELECT ts, ST_X(geom)::float8 AS lon, ST_Y(geom)::float8 AS lat, speed_kmh, heading_deg FROM telemetry
WHERE unit_id = @unit_id::text AND ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz ORDER BY ts LIMIT 20000;

-- name: UnitTrackActivity :many
SELECT greatest(l.started_at, @from_ts::timestamptz)::timestamptz AS a,
       least(coalesce(l.ended_at, @to_ts::timestamptz), @to_ts::timestamptz)::timestamptz AS b,
       l.status, l.activity, l.reason_code, d.name AS reason_name
FROM unit_state_log l
LEFT JOIN delay_code d ON d.code = l.reason_code
WHERE l.unit_id = @unit_id::text AND l.started_at < @to_ts::timestamptz AND coalesce(l.ended_at, @to_ts::timestamptz) > @from_ts::timestamptz
  AND coalesce(l.ended_at, @to_ts::timestamptz) > l.started_at -- interval 0 detik jangan menghabiskan LIMIT
ORDER BY l.started_at LIMIT 20000;

-- name: UnitTrackEvents :many
SELECT started_at AS ts, 'overspeed'::text AS kind, concat('Overspeed ', round(max_speed_kmh), ' km/jam')::text AS label
  FROM overspeed_event WHERE unit_id = @unit_id::text AND started_at >= @from_ts::timestamptz AND started_at < @to_ts::timestamptz
UNION ALL
SELECT reported_at, 'breakdown', 'Breakdown' FROM breakdown WHERE unit_id = @unit_id::text AND reported_at >= @from_ts::timestamptz AND reported_at < @to_ts::timestamptz
UNION ALL
SELECT dump_end_at, 'cycle', 'Ritase selesai' FROM cycle WHERE unit_id = @unit_id::text AND dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
ORDER BY 1;
