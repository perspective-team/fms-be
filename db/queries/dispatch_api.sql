-- Old text: apps/web/src/server/modules/dispatch/dispatch.repository.ts (getOrder, openOrdersForUnit, fleets),
-- modules/routes/routes.repository.ts (findOne) and packages/db/src/repo/assignments.ts (assignmentFor,
-- acknowledgeAssignment). Only the placeholders changed, except: findOne selects only the two columns the tablet
-- accept uses, fleets() only the two columns it returns (same joins and order), and the calibration numbers are read
-- as text (`coalesce(->>, '0')`) and parsed in Go like `Number(x ?? 0)`.

-- name: DispatchApiOrder :one
SELECT id, unit_id, kind, fleet_id, status, note, target, created_by, created_at, acknowledged_at, completed_at,
       suggestion_id
FROM dispatch_order WHERE id = @id;

-- name: DispatchApiOpenOrdersForUnit :many
SELECT id, unit_id, kind, fleet_id, status, note, target, created_by, created_at, acknowledged_at, completed_at,
       suggestion_id
FROM dispatch_order WHERE unit_id = @unit_id AND status = 'sent' ORDER BY created_at;

-- name: DispatchApiRoute :one
SELECT from_node, edges FROM route WHERE id = @id;

-- name: DispatchApiFleetLoaders :many
SELECT f.id, f.loader_unit_id
FROM fleet f
JOIN unit u ON u.id = f.loader_unit_id
JOIN material m ON m.code = f.material_code
ORDER BY f.id;

-- name: DispatchApiUnitClassRole :one
SELECT class, role FROM unit WHERE id = @unit_id;

-- name: DispatchApiOpenAssignment :one
SELECT fa.fleet_id, fa.started_at, fa.assigned_by, au.full_name AS assigned_by_name, fa.acknowledged_at,
       og.id AS dump_id, og.name AS dump_name
FROM fleet_assignment fa
LEFT JOIN app_user au ON au.id = fa.assigned_by
LEFT JOIN geofence og ON og.id = fa.dump_geofence_id
WHERE fa.unit_id = @unit_id AND fa.ended_at IS NULL;

-- name: DispatchApiLoaderFleet :one
SELECT id, is_active FROM fleet WHERE loader_unit_id = @unit_id ORDER BY is_active DESC, length(id), id LIMIT 1;

-- name: DispatchApiFleetRow :one
SELECT f.id, f.name, f.loader_unit_id, f.is_active,
       coalesce(f.calibration->>'ritase_per_truck_per_shift', '0')::text AS ritase_raw,
       coalesce(f.calibration->>'per_shift_est', '0')::text AS per_shift_raw,
       f.updated_at, f.updated_by, au.full_name AS updated_by_name,
       m.code AS material_code, m.name AS material_name, m.unit AS material_unit,
       lg.id AS load_id, lg.name AS load_name, dg.id AS dump_id, dg.name AS dump_name
FROM fleet f
JOIN material m ON m.code = f.material_code
LEFT JOIN geofence lg ON lg.id = f.load_geofence_id
LEFT JOIN geofence dg ON dg.id = f.dump_geofence_id
LEFT JOIN app_user au ON au.id = f.updated_by
WHERE f.id = @fleet_id;

-- name: DispatchApiLoaderOperator :one
SELECT o.full_name FROM operator_session s JOIN operator o ON o.id = s.operator_id
WHERE s.unit_id = @unit_id AND s.logout_at IS NULL
ORDER BY s.login_at DESC LIMIT 1;

-- name: DispatchApiFleetTrucks :many
SELECT unit_id FROM fleet_assignment WHERE fleet_id = @fleet_id AND ended_at IS NULL ORDER BY unit_id;

-- name: DispatchApiAcknowledgeAssignment :one
UPDATE fleet_assignment SET acknowledged_at = @at::timestamptz, acknowledged_by = @operator_id
WHERE unit_id = @unit_id AND ended_at IS NULL AND fleet_id IS NOT NULL
  AND (acknowledged_at IS NULL OR acknowledged_at < @session_login_at::timestamptz)
RETURNING acknowledged_at;

-- name: DispatchApiAssignmentAckAt :one
SELECT acknowledged_at FROM fleet_assignment
WHERE unit_id = @unit_id AND ended_at IS NULL AND fleet_id IS NOT NULL;
