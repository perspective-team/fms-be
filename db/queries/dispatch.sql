-- name: DispatchOpenAssignOrders :many
SELECT id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at, completed_at, suggestion_id
FROM dispatch_order
WHERE kind IN ('assign_fleet', 'load_now') AND status IN ('acknowledged', 'in_progress')
ORDER BY id;

-- name: DispatchLastAckedOrders :many
SELECT DISTINCT ON (unit_id) id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at,
       completed_at, suggestion_id
FROM dispatch_order
WHERE acknowledged_at IS NOT NULL
ORDER BY unit_id, acknowledged_at DESC, id DESC;

-- name: DispatchAckOrder :one
UPDATE dispatch_order
SET acknowledged_at = coalesce(acknowledged_at, @at::timestamptz),
    status = CASE WHEN kind = ANY(@done_on_ack::text[]) OR (kind = 'assign_fleet' AND fleet_id IS NULL)
                  THEN 'completed' ELSE 'in_progress' END,
    completed_at = CASE WHEN kind = ANY(@done_on_ack::text[]) OR (kind = 'assign_fleet' AND fleet_id IS NULL)
                        THEN @at::timestamptz ELSE completed_at END
WHERE id = @id AND unit_id = @unit_id AND status = 'sent'
RETURNING id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at, completed_at, suggestion_id;

-- name: DispatchEndOpenAssignment :exec
UPDATE fleet_assignment SET ended_at = @at::timestamptz WHERE unit_id = @unit_id AND ended_at IS NULL;

-- name: DispatchInsertAssignment :exec
INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, assigned_by, reason, acknowledged_at, acknowledged_by)
VALUES (@unit_id, @fleet_id, @at::timestamptz, @assigned_by, @reason, @at::timestamptz, @acknowledged_by);

-- name: DispatchFacilityOrderID :one
SELECT id FROM dispatch_order WHERE unit_id = @unit_id AND kind = @kind AND status = 'in_progress'
ORDER BY created_at DESC LIMIT 1;

-- name: DispatchCompleteOrder :one
UPDATE dispatch_order SET status = 'completed', completed_at = @at::timestamptz
WHERE id = @id AND status IN ('acknowledged', 'in_progress')
RETURNING id, unit_id, kind, fleet_id, status, target, created_by, created_at, acknowledged_at, completed_at, suggestion_id;

-- name: DispatchOpenSuggestions :many
SELECT id, from_fleet_id, to_fleet_id, unit_ids FROM dispatch_suggestion WHERE status = 'open';

-- name: DispatchExpireSuggestion :one
UPDATE dispatch_suggestion SET status = 'expired', decided_at = @at::timestamptz
WHERE id = @id AND status = 'open' RETURNING id;

-- name: DispatchDismissSuggestionAlerts :exec
UPDATE alert SET status = 'dismissed', resolved_at = @at::timestamptz
WHERE ref_table = 'dispatch_suggestion' AND ref_id = @ref_id AND status IN ('open', 'acknowledged');

-- name: DispatchInsertSuggestion :one
INSERT INTO dispatch_suggestion (created_at, kind, from_fleet_id, to_fleet_id, unit_ids, reason, expected)
VALUES (@created_at::timestamptz, 'rebalance', @from_fleet_id, @to_fleet_id, @unit_ids::text[], @reason,
        @expected::jsonb)
RETURNING id;

-- name: DispatchOpenAssignments :many
SELECT unit_id, fleet_id, dump_geofence_id FROM fleet_assignment WHERE ended_at IS NULL;

-- Old text: apps/worker/src/dispatch.ts (init :78, onOrderAcked :110, onFacility :148, complete :156, evaluate :219,
-- resetFromDb :297). Only the placeholders changed, except `kind IN ${sql(DONE_ON_ACK)}`, which is
-- `kind = ANY(@done_on_ack)` with the same list, and `kind IN ${sql(ASSIGN_KINDS)}` (09a6923), written out as
-- ('assign_fleet', 'load_now'). Rows come in the old order (no ORDER BY was added to a query without one).
-- (File note at the end: sqlc would turn a header comment into the doc of the first query.)
