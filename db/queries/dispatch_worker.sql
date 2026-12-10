-- name: DispatchWaitingOrders :many
SELECT DISTINCT ON (unit_id) id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at,
       completed_at, suggestion_id
FROM dispatch_order
WHERE kind IN ('next_dump', 'next_load', 'dump_now') AND status = 'in_progress'
ORDER BY unit_id, created_at DESC, id DESC;

-- name: DispatchCompleteInProgress :one
UPDATE dispatch_order SET status = 'completed', completed_at = @at::timestamptz
WHERE id = @id AND status = 'in_progress'
RETURNING id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at, completed_at, suggestion_id;

-- name: DispatchSetDumpOverride :exec
UPDATE fleet_assignment SET dump_geofence_id = sqlc.narg(dump_geofence_id)
WHERE unit_id = @unit_id AND ended_at IS NULL;

-- name: DispatchClearDumpOverride :exec
UPDATE fleet_assignment SET dump_geofence_id = NULL
WHERE unit_id = @unit_id AND ended_at IS NULL AND dump_geofence_id = @dump_geofence_id;

-- Old text: apps/worker/src/dispatch.ts at 09a6923 (init waiting :111, applyOnce :283, onOrderAcked dump_now :159,
-- applyNextDump :297, onDumped :218). Only the placeholders changed.
