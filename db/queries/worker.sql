-- Old text: apps/worker/src/processor.ts (handleZones :596, cycle-close :485, handleCycle :673, handleOverspeed :713,
-- addBreakdownEngine :1061, loadRitase :1251). Only the placeholders changed, plus: real columns take the JS number text
-- (`CAST(... ::text AS real)`) the old driver sent, so Postgres rounds the same decimal text to float4 (a float64 sent as float4
-- would round twice), and the nullable path goes through the strict ST_GeomFromText instead of a JS-chosen fragment.

-- name: WorkerInsertGeofenceEvent :exec
INSERT INTO geofence_event (unit_id, geofence_id, entered_at, exited_at, dwell_s, max_speed_kmh)
VALUES (@unit_id, @geofence_id, @entered_at, @exited_at, @dwell_s, CAST(sqlc.arg('max_speed_kmh')::text AS real))
ON CONFLICT (unit_id, geofence_id, entered_at) DO NOTHING;

-- name: WorkerCloseCycle :exec
UPDATE cycle SET cycle_end_at = @cycle_end_at::timestamptz, return_s = @return_s::integer, total_s = @total_s::integer,
                 distance_empty_m = @distance_empty_m::integer
WHERE id = @id AND cycle_end_at IS NULL;

-- name: WorkerInsertCycle :one
INSERT INTO cycle (unit_id, operator_id, loader_unit_id, fleet_id, material_code, load_geofence_id, dump_geofence_id,
                   shift_date, shift_code, queue_load_at, load_start_at, load_end_at, dump_arrive_at, dump_start_at,
                   dump_end_at, queue_load_s, load_s, haul_s, queue_dump_s, dump_s, payload, payload_source,
                   distance_loaded_m, status, suspect_reason, source)
VALUES (@unit_id, @operator_id, @loader_unit_id, @fleet_id, @material_code, @load_geofence_id, @dump_geofence_id,
        @shift_date, @shift_code, @queue_load_at, @load_start_at, @load_end_at, @dump_arrive_at, @dump_start_at,
        @dump_end_at, @queue_load_s, @load_s, @haul_s, @queue_dump_s, @dump_s, @payload, @payload_source,
        @distance_loaded_m, @status, @suspect_reason, 'geofence')
ON CONFLICT (unit_id, dump_end_at) DO NOTHING
RETURNING id;

-- name: WorkerInsertOverspeed :one
INSERT INTO overspeed_event (unit_id, operator_id, started_at, ended_at, duration_s, max_speed_kmh, avg_speed_kmh,
                             speed_limit_kmh, severity, zone_ref, location_label, geom, path)
VALUES (@unit_id, @operator_id, @started_at, @ended_at, @duration_s, CAST(sqlc.arg('max_speed_kmh')::text AS real),
        CAST(sqlc.arg('avg_speed_kmh')::text AS real), @speed_limit_kmh, @severity, @zone_ref, @location_label,
        ST_SetSRID(ST_MakePoint(@lon::float8, @lat::float8), 4326), ST_GeomFromText(sqlc.narg('path')::text, 4326))
ON CONFLICT (unit_id, started_at) DO NOTHING
RETURNING id;

-- name: WorkerBreakdownEngine :exec
UPDATE breakdown SET engine_seconds = @engine_seconds::integer
WHERE unit_id = @unit_id AND status <> 'resolved';

-- Ops path (Task 17). Old text: processor.ts (breakdown-stage :786, weather :878, onBreakdown :1080, onRefuel :1130).
-- numeric columns take the JS number text too; the nullable point is built in SQL like InsertBreakdown.

-- name: WorkerBreakdownStage :exec
UPDATE breakdown SET status = @status::text,
       mechanic_arrived_at = CASE WHEN @status::text = 'in_repair' THEN coalesce(mechanic_arrived_at, @at::timestamptz) ELSE mechanic_arrived_at END,
       acknowledged_at = coalesce(acknowledged_at, @at::timestamptz)
WHERE id = @id AND status <> 'resolved';

-- name: WorkerBreakdownCategory :one
SELECT name, safety_alert FROM breakdown_category WHERE code = @code;

-- name: WorkerEndWeather :exec
UPDATE weather_log SET ended_at = @at::timestamptz WHERE ended_at IS NULL;

-- name: WorkerInsertWeather :exec
INSERT INTO weather_log (started_at, condition) VALUES (@started_at::timestamptz, @condition::text);

-- name: WorkerInsertRefuel :one
INSERT INTO refuel_event (unit_id, ts, liters, source, hm, fuelman, geom, consumed_since_prev_l, deviation_pct)
VALUES (@unit_id::text, @ts::timestamptz, CAST(sqlc.arg('liters')::text AS numeric), @source::text,
        CAST(sqlc.narg('hm')::text AS numeric), sqlc.narg('fuelman')::text,
        CASE WHEN sqlc.narg('lon')::float8 IS NOT NULL AND sqlc.narg('lat')::float8 IS NOT NULL
             THEN ST_SetSRID(ST_MakePoint(sqlc.narg('lon')::float8, sqlc.narg('lat')::float8), 4326) END,
        CAST(sqlc.narg('consumed')::text AS numeric), CAST(sqlc.narg('deviation')::text AS numeric))
ON CONFLICT (unit_id, ts) DO NOTHING
RETURNING id;

-- name: WorkerShiftRitase :many
SELECT unit_id, count(*)::int AS n FROM cycle
WHERE shift_date = @shift_date AND shift_code = @shift_code AND status = 'valid' GROUP BY unit_id;

-- Runtime (Task 18): packages/db/src/repo/shift-schedule.ts loadShiftSchedule (-infinity comes back as NULL) and the
-- audit insert of apps/worker/src/site-profile.ts.
-- name: WorkerShiftSchedule :many
SELECT CASE WHEN isfinite(effective_from) THEN effective_from END AS effective_from,
       transition_start,
       to_char(ds_start, 'HH24:MI')::text AS ds_start,
       to_char(ns_start, 'HH24:MI')::text AS ns_start,
       to_char(ds_ishoma_start, 'HH24:MI')::text AS ds_ishoma_start,
       to_char(ns_ishoma_start, 'HH24:MI')::text AS ns_ishoma_start
FROM shift_schedule
WHERE cancelled_at IS NULL
ORDER BY shift_schedule.effective_from;

-- name: WorkerAuditSiteProfile :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor, 'site_profile_switch', 'site_profile', @entity_id, @data);
