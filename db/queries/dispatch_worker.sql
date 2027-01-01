-- name: DispatchWaitingOrders :many
SELECT DISTINCT ON (unit_id, kind = 'dump_now') id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at,
       completed_at, suggestion_id
FROM dispatch_order
WHERE kind IN ('next_dump', 'next_load', 'dump_now') AND status = 'in_progress'
ORDER BY unit_id, kind = 'dump_now', created_at DESC, id DESC;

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

-- name: DispatchCloseReplaced :exec
UPDATE dispatch_order
SET status = CASE WHEN kind IN ('assign_fleet', 'load_now') THEN 'completed' ELSE 'cancelled' END,
    completed_at = CASE WHEN kind IN ('assign_fleet', 'load_now') THEN @at::timestamptz ELSE completed_at END
WHERE unit_id = @unit_id AND id < @by_id AND kind = ANY(@kinds::text[]) AND status IN ('acknowledged', 'in_progress');

-- name: DispatchCloseDumpNow :many
UPDATE dispatch_order
SET status = CASE WHEN sqlc.narg(done_at)::timestamptz IS NULL THEN 'cancelled' ELSE 'completed' END,
    completed_at = sqlc.narg(done_at)::timestamptz
WHERE unit_id = @unit_id AND kind = 'dump_now' AND status IN ('acknowledged', 'in_progress')
  AND target->>'dumpGeofenceId' = @dump_geofence_id::text
RETURNING id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at, completed_at, suggestion_id;

-- Old text: apps/worker/src/dispatch.ts at 09a6923 (init waiting :111, applyOnce :283, onOrderAcked dump_now :159,
-- applyNextDump :297, onDumped :218) and at 6c092b5 (closeReplaced :201, endDumpOverride :273). Only the placeholders changed.
