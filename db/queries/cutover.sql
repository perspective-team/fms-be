-- Koreksi & tutup shift. Old text: M:cutover/cutover.repository.ts and the UPDATEs of M:unit-control/unit-control.service.ts,
-- only the placeholders changed. A date parameter goes through to_date (a double cast breaks sqlc).

-- name: CutoverOpenTabletUnits :many
-- Units whose tablet operator of that shift is still logged in: the HM end and the summary are written at logout.
SELECT DISTINCT unit_id FROM operator_session
WHERE shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code AND logout_at IS NULL AND source = 'tablet'
ORDER BY unit_id;

-- name: CutoverInsertClose :exec
INSERT INTO shift_close (shift_date, shift_code, closed_by, closed_at)
VALUES (to_date(@shift_date::text, 'YYYY-MM-DD'), @shift_code, @actor, @at);

-- name: CutoverDeleteClose :execrows
DELETE FROM shift_close WHERE shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code;

-- name: CutoverClosesSince :many
SELECT shift_date, shift_code, closed_at, closed_by FROM shift_close WHERE shift_date >= to_date(@since::text, 'YYYY-MM-DD');

-- name: CutoverUnitFuel :many
-- The status seconds of the old query come from the report repository (one stateSeconds).
SELECT u.id AS unit_id, u.class AS cls, coalesce(f.liters, 0)::float8 AS fuel_l
FROM unit u LEFT JOIN (
  SELECT unit_id, sum(fuel_used_l) AS liters FROM fuel_hourly
  WHERE hour_start >= @from_at AND hour_start < @to_at GROUP BY unit_id
) f ON f.unit_id = u.id
WHERE u.is_active ORDER BY u.id;

-- name: CutoverTrips :many
SELECT c.id, c.unit_id, c.operator_id, o.full_name AS operator_name, c.dump_end_at, c.payload::float8 AS payload,
       c.material_code, m.name AS material_name, m.unit AS material_unit, c.load_geofence_id, l.name AS load_name,
       c.dump_geofence_id, d.name AS dump_name, c.status, c.suspect_reason
FROM cycle c JOIN material m ON m.code = c.material_code
LEFT JOIN operator o ON o.id = c.operator_id
LEFT JOIN geofence l ON l.id = c.load_geofence_id
LEFT JOIN geofence d ON d.id = c.dump_geofence_id
WHERE c.shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND c.shift_code = @shift_code
  AND (sqlc.narg(unit_id)::text IS NULL OR c.unit_id = sqlc.narg(unit_id)::text)
ORDER BY c.dump_end_at DESC, c.id;

-- name: CutoverSessions :many
SELECT s.id, s.unit_id, s.operator_id, o.full_name AS operator_name, s.login_at, s.logout_at, s.hm_login, s.hm_logout
FROM operator_session s JOIN operator o ON o.id = s.operator_id
WHERE s.shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND s.shift_code = @shift_code
ORDER BY s.login_at, s.id;

-- name: CutoverHistory :many
SELECT id, ts AS at, coalesce(actor, '-') AS actor, action, data FROM audit_log
WHERE entity = 'shift' AND entity_id = @entity_id::text
ORDER BY ts DESC, id DESC;

-- name: CutoverStates :many
SELECT l.id, l.status, l.reason_code, l.started_at, l.ended_at, l.source, o.full_name AS operator_name
FROM unit_state_log l LEFT JOIN operator o ON o.id = l.operator_id
WHERE l.unit_id = @unit_id AND l.shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND l.shift_code = @shift_code
ORDER BY l.started_at DESC;

-- name: CutoverTripForUpdate :one
SELECT unit_id, status, suspect_reason, dump_end_at, operator_id, material_code, payload, load_geofence_id, dump_geofence_id
FROM cycle
WHERE id = @id AND shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code FOR UPDATE;

-- name: CutoverTripLoader :one
-- The loader of the trip, so the summary of its operator is counted again too.
SELECT loader_unit_id FROM cycle WHERE id = @id;

-- name: CutoverUpdateTrip :exec
-- The fleet and the loader follow the loading front (its active fleet first). A front without a fleet keeps the old fleet.
UPDATE cycle SET operator_id = sqlc.narg(operator_id), material_code = @material_code, payload = @payload,
       fleet_id = CASE WHEN cycle.load_geofence_id IS DISTINCT FROM sqlc.narg(load_geofence_id)::text
         THEN coalesce((SELECT f.id FROM fleet f WHERE f.load_geofence_id = sqlc.narg(load_geofence_id)::text
                        ORDER BY f.is_active DESC, f.id LIMIT 1), cycle.fleet_id) ELSE cycle.fleet_id END,
       loader_unit_id = CASE WHEN cycle.load_geofence_id IS DISTINCT FROM sqlc.narg(load_geofence_id)::text
         THEN (SELECT f.loader_unit_id FROM fleet f WHERE f.load_geofence_id = sqlc.narg(load_geofence_id)::text
               ORDER BY f.is_active DESC, f.id LIMIT 1) ELSE cycle.loader_unit_id END,
       load_geofence_id = sqlc.narg(load_geofence_id)::text, dump_geofence_id = sqlc.narg(dump_geofence_id), status = 'manual'
WHERE cycle.id = @id;

-- name: CutoverSetTripStatus :exec
UPDATE cycle SET status = @status, suspect_reason = sqlc.narg(suspect_reason) WHERE id = @id;

-- name: CutoverInsertTrip :one
-- The hauling distance is the length of the route of the fleet at that front: without it ton km and fuel ratio are wrong.
WITH f AS (
  SELECT id, loader_unit_id, haul_route_id FROM fleet WHERE load_geofence_id = sqlc.narg(load_geofence_id)::text
  ORDER BY is_active DESC, id LIMIT 1
)
INSERT INTO cycle (unit_id, operator_id, fleet_id, loader_unit_id, material_code, load_geofence_id, dump_geofence_id,
                   shift_date, shift_code, load_end_at, dump_end_at, payload, distance_loaded_m, status, source)
VALUES (@unit_id, sqlc.narg(operator_id), (SELECT f.id FROM f), (SELECT f.loader_unit_id FROM f), @material_code,
        sqlc.narg(load_geofence_id)::text, sqlc.narg(dump_geofence_id), to_date(@shift_date::text, 'YYYY-MM-DD'), @shift_code,
        @at::timestamptz, @at::timestamptz, @payload,
        (SELECT round(r.length_m) FROM route r WHERE r.id = (SELECT f.haul_route_id FROM f)), 'manual', 'manual')
RETURNING id;

-- name: CutoverFuelTotal :one
SELECT coalesce(sum(fuel_used_l), 0)::float8 AS liters FROM fuel_hourly
WHERE unit_id = @unit_id AND hour_start >= @from_at AND hour_start < @to_at;

-- name: CutoverScaleFuel :exec
UPDATE fuel_hourly SET fuel_used_l = fuel_used_l * @k::float8, idle_fuel_l = idle_fuel_l * @k::float8
WHERE unit_id = @unit_id AND hour_start >= @from_at AND hour_start < @to_at;

-- name: CutoverSetFuel :exec
-- A shift without fuel use: everything goes into its first hour.
INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l) VALUES (@unit_id, @hour_start, @liters)
ON CONFLICT (unit_id, hour_start) DO UPDATE SET fuel_used_l = EXCLUDED.fuel_used_l;

-- name: CutoverSessionForUpdate :one
SELECT unit_id, logout_at, hm_login, hm_logout FROM operator_session
WHERE id = @id AND shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code FOR UPDATE;

-- name: CutoverUpdateSessionHm :exec
UPDATE operator_session SET hm_login = sqlc.narg(hm_login)::numeric, hm_logout = sqlc.narg(hm_logout)::numeric,
       hm_logout_source = CASE WHEN hm_logout IS DISTINCT FROM sqlc.narg(hm_logout)::numeric
         THEN CASE WHEN sqlc.narg(hm_logout)::numeric IS NULL THEN NULL ELSE 'dispatcher' END
         ELSE hm_logout_source END,
       summary = CASE WHEN summary IS NULL THEN NULL
         ELSE summary || jsonb_build_object('hmStart', sqlc.narg(hm_login)::numeric, 'hmEnd', sqlc.narg(hm_logout)::numeric) END
WHERE id = @id;

-- name: CutoverSummarizedSessions :many
-- Sessions of the unit in this shift that have a summary (counted again after a trip or status correction).
SELECT id, login_at, (summary->>'workSeconds')::float8 AS work_seconds, hm_login, hm_logout
FROM operator_session
WHERE unit_id = @unit_id AND shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code
  AND summary->>'workSeconds' IS NOT NULL;

-- name: CutoverSaveSummary :exec
UPDATE operator_session SET summary = @summary WHERE id = @id;

-- name: CutoverStatesInRange :many
SELECT id, status, reason_code, started_at, ended_at, operator_id FROM unit_state_log
WHERE unit_id = @unit_id AND started_at < @to_at::timestamptz AND (ended_at IS NULL OR ended_at > @from_at::timestamptz)
ORDER BY started_at FOR UPDATE;

-- name: CutoverSplitState :exec
INSERT INTO unit_state_log (unit_id, status, activity, reason_code, started_at, ended_at, source, operator_id, shift_date, shift_code)
SELECT l.unit_id, l.status, l.activity, l.reason_code, @start_at::timestamptz, l.ended_at, l.source, l.operator_id, l.shift_date, l.shift_code
FROM unit_state_log l WHERE l.id = @id;

-- name: CutoverEndState :exec
UPDATE unit_state_log SET ended_at = @at::timestamptz WHERE id = @id;

-- name: CutoverStartState :exec
UPDATE unit_state_log SET started_at = @at::timestamptz WHERE id = @id;

-- name: CutoverDeleteState :exec
DELETE FROM unit_state_log WHERE id = @id;

-- name: CutoverInsertState :exec
INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, ended_at, source, operator_id, shift_date, shift_code)
VALUES (@unit_id, @status, sqlc.narg(reason_code), @start_at, @end_at::timestamptz, 'dispatcher', sqlc.narg(operator_id),
        to_date(@shift_date::text, 'YYYY-MM-DD'), @shift_code);

-- name: UnitControlUnitActive :one
SELECT EXISTS (SELECT 1 FROM unit WHERE id = @id AND is_active) AS active;

-- name: UnitControlDelayCode :one
-- delayCode (M:tablet/tablet.repository.ts): an active code, also used by the status correction.
SELECT category, name FROM delay_code WHERE code = @code AND is_active;

-- name: UnitControlSetHm :exec
UPDATE unit SET hm_offset = hm_offset + @delta::numeric, hm_set = @hm::numeric, hm_set_at = @at::timestamptz WHERE id = @id;

-- name: UnitControlLowerHmLogin :exec
-- The HM start of the operator who is logged in goes down too when it was taken from the wrong number, else Shift end
-- refuses the right HM of the meter.
UPDATE operator_session SET hm_login = greatest(0, least(hm_login + @delta::numeric, @hm::numeric))
WHERE unit_id = @unit_id AND logout_at IS NULL AND hm_login > @hm::numeric;
