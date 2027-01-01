-- name: CtxUnits :many
SELECT u.id, u.class, u.model_id, m.specs, fa.fleet_id, fa.dump_geofence_id, ra.operator_id AS crew_a,
       rb.operator_id AS crew_b, u.hm_offset
FROM unit u
JOIN equipment_model m ON m.id = u.model_id
LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
LEFT JOIN unit_roster ra ON ra.unit_id = u.id AND ra.crew = 'A'
LEFT JOIN unit_roster rb ON rb.unit_id = u.id AND rb.crew = 'B'
WHERE u.is_active ORDER BY u.id;

-- name: CtxFleets :many
SELECT id, name, loader_unit_id, material_code, is_active, load_geofence_id, dump_geofence_id, calibration
FROM fleet ORDER BY id;

-- name: CtxMaterials :many
SELECT code, name, kind, unit, density_t_per_bcm, color, sort, is_active, updated_at, updated_by
FROM material ORDER BY sort, code;

-- name: CtxModelPayloads :many
SELECT mp.model_id, mp.material_code, mp.payload
FROM model_payload mp JOIN material m ON m.code = mp.material_code
ORDER BY mp.model_id, m.sort, mp.material_code;

-- name: CtxRoadSegments :many
SELECT id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, is_active,
       ST_AsGeoJSON(geom)::jsonb AS geometry
FROM road_segment ORDER BY id;

-- name: CtxRoadNodes :many
SELECT id, kind, name, ST_AsGeoJSON(geom)::jsonb AS geometry FROM road_node ORDER BY id;

-- name: CtxSpeedSigns :many
SELECT p.id, p.segment_id, p.offset_m, p.direction, p.speed_limit_kmh
FROM road_point p JOIN road_segment s ON s.id = p.segment_id
WHERE p.kind = 'sign' AND p.sign_type = 'speed_limit' AND p.is_active AND s.is_active
ORDER BY p.id;

-- name: CtxGeofences :many
SELECT id, name, type, parent_id, speed_limit_kmh, material_code, loader_unit_id, node_id, is_active, props,
       ST_AsGeoJSON(geom, 7)::jsonb AS geometry
FROM geofence ORDER BY id;

-- name: CtxSettings :many
SELECT key, value FROM site_setting;

-- name: CtxShiftSchedule :many
-- packages/db/src/repo/shift-schedule.ts loadShiftSchedule (-infinity comes back as NULL); worker and api both load it.
SELECT CASE WHEN isfinite(effective_from) THEN effective_from END AS effective_from,
       transition_start,
       to_char(ds_start, 'HH24:MI')::text AS ds_start,
       to_char(ns_start, 'HH24:MI')::text AS ns_start,
       to_char(ds_ishoma_start, 'HH24:MI')::text AS ds_ishoma_start,
       to_char(ns_ishoma_start, 'HH24:MI')::text AS ns_ishoma_start
FROM shift_schedule
WHERE cancelled_at IS NULL
ORDER BY shift_schedule.effective_from;

-- Old text: apps/worker/src/context.ts (loadUnits, fleet select) and packages/db/src/repo/{site-geo,materials,settings}.ts.
-- (File note at the end: sqlc would turn a header comment into the doc of the first query.)
-- The two scalar sub-selects of loadUnits (open fleet assignment, roster A and B) are LEFT JOINs here: at most one
-- row each (unique index fleet_assignment_one_open, primary key of unit_roster), so the rows are the same and sqlc
-- sees the columns as nullable. Casts to float8 are gone: the sqlc overrides already map numeric to float64.
