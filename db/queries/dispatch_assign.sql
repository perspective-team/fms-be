-- name: DispatchAssignCancelDeferred :one
UPDATE dispatch_order SET status = 'cancelled'
WHERE id = @id AND kind IN ('next_dump', 'next_load') AND status IN ('sent', 'in_progress')
RETURNING id, unit_id, kind, fleet_id, status, note, target, created_by, created_at, acknowledged_at, completed_at,
          suggestion_id;

-- name: DispatchAssignAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor, @action, 'dispatch_order', @entity_id::text, @data::jsonb);

-- name: DispatchAssignDumpingArea :one
SELECT id, name, node_id, is_active FROM geofence WHERE id = @id AND type = 'dumping';

-- name: DispatchAssignTruckPlacement :one
SELECT fa.fleet_id, fa.dump_geofence_id AS own_dump_geofence_id, f.dump_geofence_id AS fleet_dump_geofence_id
FROM fleet_assignment fa LEFT JOIN fleet f ON f.id = fa.fleet_id
WHERE fa.unit_id = @unit_id AND fa.ended_at IS NULL;

-- name: DispatchAssignDumpingAreas :many
SELECT id, name FROM geofence WHERE type = 'dumping' AND is_active AND node_id IS NOT NULL ORDER BY name;

-- name: DispatchAssignPending :one
SELECT id, kind, status, target FROM dispatch_order
WHERE unit_id = @unit_id AND kind IN ('next_dump', 'next_load') AND status IN ('sent', 'in_progress')
ORDER BY created_at DESC, id DESC LIMIT 1;

-- File note (at the end so sqlc does not use it as the doc comment of the first query):
-- Old text: apps/web/src/server/modules/dispatch/dispatch.repository.ts (cancelDeferredOrder, auditOrder, dumpingArea,
-- truckPlacement, dumpingAreas) and packages/db/src/repo/assignments.ts (pendingAssignFor). Only the placeholders
-- changed, plus the `::text` casts that give sqlc the types. truckPlacement returns the truck's own and the fleet's
-- dumping area; Go takes the first that is set (the old `coalesce`, which sqlc would type as never null).
