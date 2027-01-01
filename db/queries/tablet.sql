-- name: TabletLockLogin :exec
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext(@key::text))) AS l;

-- name: TabletUnits :many
SELECT u.id, u.class AS cls, m.model,
       (SELECT fa.fleet_id FROM fleet_assignment fa WHERE fa.unit_id = u.id AND fa.ended_at IS NULL LIMIT 1) AS fleet_id
FROM unit u JOIN equipment_model m ON m.id = u.model_id
WHERE u.is_active AND u.devices->>'tablet' IS NOT NULL
ORDER BY u.id;

-- name: TabletUnitHasTablet :one
SELECT id FROM unit WHERE id = @id AND devices->>'tablet' IS NOT NULL;

-- name: TabletRoster :many
SELECT o.id, o.full_name AS name, o.employee_no, o.photo_updated_at, (r.operator_id IS NOT NULL)::boolean AS is_roster
FROM operator o
LEFT JOIN unit_roster r ON r.operator_id = o.id AND r.unit_id = @unit_id
WHERE o.is_active AND o.crew = ANY(@crews::text[]) AND (r.operator_id IS NOT NULL OR o.role = 'operator_spare')
ORDER BY is_roster DESC, o.full_name;

-- name: TabletRosterOperator :one
-- One operator as a roster row: the one the control room picked, of any crew.
SELECT id, full_name AS name, employee_no, photo_updated_at, false::boolean AS is_roster
FROM operator WHERE id = @id AND is_active;

-- name: TabletCrewOperatorsElsewhere :many
SELECT o.id, o.full_name AS name, o.employee_no, o.photo_updated_at, r.unit_id
FROM unit_roster r
JOIN unit u ON u.id = r.unit_id
JOIN operator o ON o.id = r.operator_id
WHERE r.crew = ANY(@crews::text[]) AND r.unit_id <> @unit_id AND u.is_active
  AND o.is_active AND o.role = 'operator'
ORDER BY o.full_name, o.id;

-- name: TabletOperatorForLogin :one
SELECT id, full_name AS name, pin_hash, crew, is_active FROM operator WHERE id = @id;

-- name: TabletOpenSession :one
INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
VALUES (@unit_id, @operator_id, @shift_date, @shift_code, @login_at) RETURNING id;

-- name: TabletSessionInfo :one
-- Operating in the very second of the login is left over from before this operator (demo reset), unless the P2H of this
-- session is sent: a paused demo clock puts the login and Mulai kerja in the same second.
SELECT s.shift_date, s.shift_code, s.login_at, s.hm_login,
  EXISTS (SELECT 1 FROM unit_state_log l
          WHERE l.unit_id = s.unit_id AND l.status = 'operating'
            AND (l.started_at > s.login_at OR (l.started_at = s.login_at AND s.p2h IS NOT NULL)))::boolean AS work_started
FROM operator_session s WHERE s.id = @id;

-- name: TabletSaveP2h :many
UPDATE operator_session SET p2h = @p2h::jsonb, hm_login = coalesce(sqlc.narg('hm')::numeric, hm_login)
WHERE id = @id AND p2h IS NULL RETURNING id;

-- name: TabletP2hState :one
SELECT (p2h IS NOT NULL)::boolean AS done, coalesce(p2h->'failed', '[]'::jsonb)::jsonb AS failed,
       coalesce(p2h->'warnings', '[]'::jsonb)::jsonb AS warnings
FROM operator_session WHERE id = @id;

-- name: TabletUnitMaxHm :one
-- The HM the control room set (unit.hm_set) is a new start: what sessions recorded before it no longer counts.
-- sqlc types max() as NOT NULL, so the null is a flag beside the value (no HM gives null, like `row?.hm ?? null`).
SELECT (x.hm IS NULL)::boolean AS no_hm, coalesce(x.hm, 0)::numeric AS hm
FROM (
  SELECT greatest(u.hm_set, max(greatest(
           CASE WHEN u.hm_set_at IS NULL OR s.login_at >= u.hm_set_at THEN s.hm_login END,
           CASE WHEN u.hm_set_at IS NULL OR s.logout_at >= u.hm_set_at THEN s.hm_logout END))) AS hm
  FROM unit u
  LEFT JOIN operator_session s ON s.unit_id = u.id AND s.id <> @exclude_session_id AND s.source = 'tablet'
  WHERE u.id = @unit_id GROUP BY u.id
) x;

-- name: TabletFitCheckDone :one
SELECT session_id AS id FROM fit_check WHERE session_id = @session_id;

-- name: TabletSaveFitCheck :many
INSERT INTO fit_check (session_id, operator_id, unit_id, slept_6h, on_medication, has_problem, ready, risks, submitted_at)
VALUES (@session_id, @operator_id, @unit_id, @slept_6h, @on_medication, @has_problem, @ready,
        @risks::text[], @submitted_at)
ON CONFLICT (session_id) DO NOTHING
RETURNING session_id;

-- name: TabletContextUnit :one
SELECT u.id, u.class AS cls, m.brand, m.model, m.icon,
       (SELECT jsonb_object_agg(mp.material_code, mp.payload::float8) FROM model_payload mp
        WHERE mp.model_id = m.id)::jsonb AS payload,
       (SELECT fa.fleet_id FROM fleet_assignment fa WHERE fa.unit_id = u.id AND fa.ended_at IS NULL LIMIT 1) AS fleet_id
FROM unit u JOIN equipment_model m ON m.id = u.model_id WHERE u.id = @unit_id;

-- name: TabletContextOperator :one
SELECT id, full_name AS name, employee_no, crew, photo_updated_at FROM operator WHERE id = @operator_id;

-- name: TabletContextFleet :one
SELECT f.id, f.name, f.loader_unit_id, f.material_code, m.unit AS material_unit,
       lg.name AS load_name, dg.name AS dump_name,
       ST_AsGeoJSON(h.geom)::jsonb AS haul, ST_AsGeoJSON(r.geom)::jsonb AS ret,
       h.edges AS haul_edges, h.from_node AS haul_from, r.edges AS ret_edges, r.from_node AS ret_from,
       f.calibration, og.name AS override_dump_name, og.node_id AS override_dump_node
FROM fleet f JOIN material m ON m.code = f.material_code
LEFT JOIN geofence lg ON lg.id = f.load_geofence_id
LEFT JOIN geofence dg ON dg.id = f.dump_geofence_id
LEFT JOIN route h ON h.id = f.haul_route_id
LEFT JOIN route r ON r.id = f.return_route_id
LEFT JOIN fleet_assignment fa ON fa.unit_id = @unit_id AND fa.ended_at IS NULL
LEFT JOIN geofence og ON og.id = fa.dump_geofence_id
WHERE f.id = @fleet_id;

-- name: TabletDelayCodes :many
SELECT d.code, d.category, d.name, d.pinned, coalesce(u.n, 0)::int AS uses
FROM delay_code d
LEFT JOIN (
  SELECT reason_code, count(*) AS n FROM unit_state_log
  WHERE unit_id = @unit_id AND started_at >= @since AND started_at < @until AND reason_code IS NOT NULL
    AND (ended_at IS NULL OR ended_at > started_at) -- interval 0 detik bukan pemakaian
  GROUP BY reason_code
) u ON u.reason_code = d.code
WHERE d.is_active
ORDER BY d.code;

-- name: TabletReasonCategory :one
SELECT category FROM delay_code WHERE code = @code;

-- name: TabletActiveOrderRoute :one
-- `now` is sqlc.arg: with the @now shorthand sqlc fails to resolve the derived table alias `o`.
SELECT o.id AS order_id, r.id AS route_id, r.name, n.name AS dest_name, ST_AsGeoJSON(r.geom)::jsonb AS geom,
       r.edges, r.from_node
FROM (SELECT id, kind, route_id, status, acknowledged_at FROM dispatch_order
      WHERE unit_id = @unit_id AND acknowledged_at IS NOT NULL
      ORDER BY acknowledged_at DESC, id DESC LIMIT 1) o
JOIN route r ON r.id = o.route_id
LEFT JOIN road_node n ON n.id = r.to_node
WHERE o.kind = 'follow_route' AND o.status IN ('acknowledged', 'in_progress') AND r.geom IS NOT NULL AND o.acknowledged_at > sqlc.arg(now)::timestamptz - interval '12 hours';

-- File note (at the end so sqlc does not use it as the doc comment of the first query):
-- Old text: apps/web/src/server/modules/tablet/tablet.repository.ts (every function) and packages/db/src/repo/sessions.ts
-- unitMaxHm (called by p2hInfo). Only the placeholders changed, except: `o.crew IN ${crews}` is `= ANY(@crews::text[])`,
-- lockLogin is one query run twice (unit key, then operator key), and the functions that ran several queries
-- (p2hInfo, tabletContext) are one query per SELECT.
