-- Old text: M:reports/reports.repository.ts (every query is [from, to) on the production-day boundaries of the period).
-- Only the placeholders changed. The queries that embed the stateSeconds fragment or the loaderFleet fragment, unnest
-- two arrays, or return a nullable aggregate cast to float8 (sqlc types every cast as NOT NULL) are hand-written pgx in
-- internal/report/repository.go. `ST_X(geom)` and a count are cast because sqlc cannot type the function result.
-- (File note at the end: sqlc would turn a header comment into the doc of the first query.)

-- name: ReportProductionByMaterial :many
SELECT material_code, count(*)::int AS ritase, coalesce(sum(payload), 0)::numeric AS volume
FROM cycle WHERE dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
  AND (sqlc.narg('haul_group')::text IS NULL OR coalesce((SELECT haul_group FROM fleet WHERE id = cycle.fleet_id),
       (SELECT haul_group FROM unit WHERE id = cycle.unit_id)) = sqlc.narg('haul_group')::text)
GROUP BY material_code ORDER BY material_code;

-- name: ReportProductionHourly :many
SELECT date_trunc('hour', dump_end_at)::timestamptz AS hour, material_code, sum(payload)::numeric AS volume, count(*)::int AS ritase
FROM cycle WHERE dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
  AND (sqlc.narg('haul_group')::text IS NULL OR coalesce((SELECT haul_group FROM fleet WHERE id = cycle.fleet_id),
       (SELECT haul_group FROM unit WHERE id = cycle.unit_id)) = sqlc.narg('haul_group')::text)
GROUP BY 1, 2 ORDER BY 1;

-- name: ReportRitaseHourlyByFleet :many
SELECT date_trunc('hour', dump_end_at)::timestamptz AS hour, fleet_id, count(*)::int AS ritase
FROM cycle WHERE dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect' AND fleet_id IS NOT NULL
GROUP BY 1, 2 ORDER BY 1;

-- name: ReportFuelHourlyUnit :many
SELECT hour_start AS hour, fuel_used_l AS used_l, engine_s, idle_fuel_l FROM fuel_hourly
WHERE unit_id = @unit_id::text AND hour_start >= @from_ts::timestamptz AND hour_start < @to_ts::timestamptz ORDER BY hour_start;

-- name: ReportRefuels :many
SELECT id, unit_id, ts, liters, hm, consumed_since_prev_l, deviation_pct, source, fuelman FROM refuel_event
WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz AND (sqlc.narg('unit_id')::text IS NULL OR unit_id = sqlc.narg('unit_id')::text)
ORDER BY ts DESC LIMIT 500;

-- name: ReportCyclesForUnit :many
SELECT c.id, c.dump_end_at, c.fleet_id, g.name AS front_name, c.payload, c.payload_source, c.queue_load_s, c.load_s,
       c.haul_s, c.dump_s, c.return_s, c.total_s, c.status, c.suspect_reason, c.source
FROM cycle c LEFT JOIN geofence g ON g.id = c.load_geofence_id
WHERE c.unit_id = @unit_id::text AND c.dump_end_at >= @from_ts::timestamptz AND c.dump_end_at < @to_ts::timestamptz
  AND (sqlc.narg('haul_group')::text IS NULL OR coalesce((SELECT haul_group FROM fleet WHERE id = c.fleet_id),
       (SELECT haul_group FROM unit WHERE id = c.unit_id)) = sqlc.narg('haul_group')::text)
ORDER BY c.dump_end_at DESC LIMIT 500;

-- name: ReportSuspects :many
SELECT id, unit_id, dump_end_at, suspect_reason, fleet_id, payload FROM cycle
WHERE dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status = 'suspect'
  AND (sqlc.narg('haul_group')::text IS NULL OR coalesce((SELECT haul_group FROM fleet WHERE id = cycle.fleet_id),
       (SELECT haul_group FROM unit WHERE id = cycle.unit_id)) = sqlc.narg('haul_group')::text)
ORDER BY dump_end_at DESC LIMIT 200;

-- name: ReportHaulUnits :many
-- The haul group now: the open fleet assignment, else the unit's own; '' is no group.
SELECT u.id AS unit_id, u.class AS cls, coalesce(f.haul_group, u.haul_group, '')::text AS haul_group
FROM unit u
LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
LEFT JOIN fleet f ON f.id = fa.fleet_id;

-- name: ReportHaulTrips :many
SELECT c.unit_id, coalesce(f.haul_group, u.haul_group, '')::text AS haul_group, count(*)::int AS ritase,
       sum(c.payload)::float8 AS ton, coalesce(sum(c.distance_loaded_m), 0)::float8 AS distance_m,
       coalesce(sum(c.payload * c.distance_loaded_m) / 1000, 0)::float8 AS ton_km
FROM cycle c JOIN unit u ON u.id = c.unit_id LEFT JOIN fleet f ON f.id = c.fleet_id
WHERE c.dump_end_at >= @from_ts::timestamptz AND c.dump_end_at < @to_ts::timestamptz AND c.status <> 'suspect'
GROUP BY 1, 2;

-- name: ReportFleetTrips :many
SELECT unit_id, coalesce(fleet_id, '')::text AS fleet_id, coalesce(sum(distance_loaded_m), 0)::float8 AS distance_m,
       coalesce(sum(payload * distance_loaded_m) / 1000, 0)::float8 AS ton_km
FROM cycle WHERE dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
GROUP BY 1, 2;

-- name: ReportFleetGroups :many
SELECT id AS fleet_id, coalesce(haul_group, '')::text AS haul_group FROM fleet;

-- name: ReportOverspeeds :many
SELECT e.id, e.unit_id, e.operator_id, o.full_name AS operator_name, e.started_at, e.duration_s, e.max_speed_kmh, e.speed_limit_kmh,
       e.severity, e.location_label, ST_X(e.geom)::float8 AS lon, ST_Y(e.geom)::float8 AS lat, e.status, e.notes, e.handled_by
FROM overspeed_event e LEFT JOIN operator o ON o.id = e.operator_id
WHERE e.started_at >= @from_ts::timestamptz AND e.started_at < @to_ts::timestamptz
  AND (sqlc.narg('unit_id')::text IS NULL OR e.unit_id = sqlc.narg('unit_id')::text)
ORDER BY e.started_at DESC LIMIT 500;

-- name: ReportZoneViolations :many
SELECT id, unit_id, title, location_label, created_at, status FROM alert
WHERE type = 'geofence_violation' AND created_at >= @from_ts::timestamptz AND created_at < @to_ts::timestamptz
ORDER BY created_at DESC LIMIT 100;

-- name: ReportFatigueEvents :many
SELECT a.id, a.unit_id, o.full_name AS operator_name, a.severity, a.location_label, a.created_at, a.status
FROM alert a LEFT JOIN operator o ON o.id = a.payload->>'operatorId'
WHERE a.type = 'fatigue' AND a.created_at >= @from_ts::timestamptz AND a.created_at < @to_ts::timestamptz
  AND (sqlc.narg('unit_id')::text IS NULL OR a.unit_id = sqlc.narg('unit_id')::text)
ORDER BY a.created_at DESC LIMIT 200;

-- name: ReportBreakdownHoursOfCategory :one
SELECT coalesce(sum(EXTRACT(EPOCH FROM (LEAST(coalesce(resolved_at, @to_ts::timestamptz), @to_ts::timestamptz) - GREATEST(reported_at, @from_ts::timestamptz)))) / 3600, 0)::float8 AS hours
FROM breakdown WHERE category_code = @code::text AND reported_at < @to_ts::timestamptz AND coalesce(resolved_at, @to_ts::timestamptz) > @from_ts::timestamptz;

-- name: ReportBreakdownCategoryName :one
SELECT name FROM breakdown_category WHERE code = @code::text;

-- name: ReportDelayCodeName :one
SELECT name FROM delay_code WHERE code = @code::text AND code <> ALL(@not_a_problem::text[]);

-- name: ReportBreakdownCategoryStats :many
SELECT c.code, c.name, count(*)::int AS count,
       (sum(EXTRACT(EPOCH FROM (coalesce(b.resolved_at, @to_ts::timestamptz) - b.reported_at))) / 3600)::float8 AS hours
FROM breakdown b JOIN breakdown_category c ON c.code = b.category_code
WHERE b.reported_at >= @from_ts::timestamptz AND b.reported_at < @to_ts::timestamptz
  AND (sqlc.narg('unit_ids')::text[] IS NULL OR b.unit_id = ANY(sqlc.narg('unit_ids')::text[]))
GROUP BY 1, 2 ORDER BY count DESC;

-- name: ReportUpdateOverspeed :one
UPDATE overspeed_event SET status = @status::text, notes = coalesce(sqlc.narg('notes')::text, notes), handled_by = @user_id::text, handled_at = @at::timestamptz
WHERE id = @id::bigint RETURNING id;

-- name: ReportResolveOverspeedAlert :one
UPDATE alert SET status = 'resolved', resolved_at = @at::timestamptz, resolved_by = @user_id::text
WHERE ref_table = 'overspeed_event' AND ref_id = @id::bigint AND status IN ('open', 'acknowledged', 'in_progress') RETURNING id;

-- name: ReportInsertAlertResolved :exec
INSERT INTO alert_activity (alert_id, ts, actor, action, note) VALUES (@alert_id::bigint, @at::timestamptz, @user_id::text, 'resolved', sqlc.narg('note')::text);

-- File note: the queries above are the static part of the report repository.
