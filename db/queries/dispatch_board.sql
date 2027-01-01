-- name: DispatchBoardRecentOrders :many
-- The newest open order of every truck, and up to 60 finished ones since @since.
(SELECT DISTINCT ON (unit_id) id, unit_id, kind, fleet_id, status, note, target, created_by, created_at,
        acknowledged_at, completed_at, suggestion_id
 FROM dispatch_order WHERE status IN ('sent', 'acknowledged', 'in_progress')
 ORDER BY unit_id, created_at DESC, id DESC)
UNION ALL
(SELECT id, unit_id, kind, fleet_id, status, note, target, created_by, created_at,
        acknowledged_at, completed_at, suggestion_id
 FROM dispatch_order
 WHERE created_at >= @since::timestamptz AND status NOT IN ('sent', 'acknowledged', 'in_progress')
 ORDER BY created_at DESC LIMIT 60)
ORDER BY created_at DESC, id DESC;

-- name: DispatchBoardOpenMoves :many
-- Fleet orders not in force yet: sent, or a next_load that waits for the truck to be empty.
SELECT unit_id, fleet_id FROM dispatch_order
WHERE status IN ('sent', 'in_progress') AND kind IN ('assign_fleet', 'load_now', 'next_load')
  AND (status = 'sent' OR kind = 'next_load')
ORDER BY id;

-- name: DispatchBoardHasWaitingOrder :one
SELECT EXISTS (SELECT 1 FROM dispatch_order WHERE unit_id = @unit_id
  AND (status = 'sent' OR (status = 'in_progress' AND kind IN ('next_dump', 'next_load')))) AS waiting;

-- name: DispatchBoardHasDumpOverride :one
SELECT EXISTS (SELECT 1 FROM fleet_assignment
  WHERE unit_id = @unit_id AND ended_at IS NULL AND dump_geofence_id IS NOT NULL) AS overridden;

-- name: DispatchBoardLockOrder :exec
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext(@key::text))) AS l;

-- name: DispatchBoardCancelSent :many
UPDATE dispatch_order SET status = 'cancelled'
WHERE unit_id = @unit_id
  AND (status = 'sent' OR (status = 'in_progress' AND kind IN ('next_dump', 'next_load')))
RETURNING id;

-- name: DispatchBoardInsertOrder :one
INSERT INTO dispatch_order (unit_id, kind, fleet_id, route_id, target, note, status, created_by, created_at, suggestion_id)
VALUES (@unit_id, @kind, @fleet_id, @route_id, @target::jsonb, @note, 'sent', @created_by, @created_at::timestamptz,
        @suggestion_id)
RETURNING id, unit_id, kind, fleet_id, status, note, target, created_by, created_at, acknowledged_at, completed_at,
          suggestion_id;

-- name: DispatchBoardSuggestions :many
SELECT id, created_at, from_fleet_id, to_fleet_id, unit_ids, reason, expected, status
FROM dispatch_suggestion WHERE status = ANY(@status::text[]) ORDER BY created_at DESC LIMIT 20;

-- name: DispatchBoardOpenSuggestion :one
SELECT id, unit_ids, to_fleet_id FROM dispatch_suggestion WHERE id = @id AND status = 'open';

-- name: DispatchBoardDecideSuggestion :one
UPDATE dispatch_suggestion SET status = @status::text, decided_by = @user_id, decided_at = @at::timestamptz
WHERE id = @id AND status = 'open' RETURNING id, unit_ids, to_fleet_id;

-- name: DispatchBoardResolveSuggestionAlerts :exec
UPDATE alert SET status = 'resolved', resolved_at = @at::timestamptz, resolved_by = @user_id
WHERE ref_table = 'dispatch_suggestion' AND ref_id = @ref_id AND status IN ('open', 'acknowledged');

-- name: DispatchBoardSetFleetActive :exec
UPDATE fleet SET is_active = @active, updated_at = @at::timestamptz, updated_by = @by WHERE id = @id;

-- name: DispatchBoardActiveFleetConflict :one
SELECT o.id, o.name
FROM fleet f JOIN fleet o ON o.id <> f.id AND o.is_active AND o.load_geofence_id = f.load_geofence_id
WHERE f.id = @id LIMIT 1;

-- name: DispatchBoardTruckSessions :many
SELECT s.unit_id, o.full_name AS operator_name, s.login_at, fa.acknowledged_at
FROM operator_session s
JOIN unit u ON u.id = s.unit_id
JOIN operator o ON o.id = s.operator_id
LEFT JOIN fleet_assignment fa ON fa.unit_id = s.unit_id AND fa.ended_at IS NULL
WHERE s.logout_at IS NULL AND s.source = 'tablet' AND u.class = ANY(@hauler_classes::text[]) AND u.role IS NULL
ORDER BY s.unit_id;

-- name: DispatchBoardModelPayloads :many
SELECT mp.model_id, mp.material_code, mp.payload
FROM model_payload mp JOIN material m ON m.code = mp.material_code
ORDER BY mp.model_id, m.sort, mp.material_code;

-- File note (at the end so sqlc does not use it as the doc comment of the first query):
-- Old text: apps/web/src/server/modules/dispatch/dispatch.repository.ts (recentOrders, insertOrder, suggestions,
-- openSuggestion, decideSuggestion, setFleetActive, activeFleetConflict, openMoves, hasWaitingOrder, hasDumpOverride), packages/db/src/repo/
-- assignments.ts (openTruckSessions) and materials.ts (loadModelPayloads). Only the placeholders changed. fleets()
-- and trucks() (PostGIS and scalar sub-selects sqlc cannot type) are hand-written pgx in board_repository.go. The
-- order lock key is `order:<unit>`, the one `replacements` also takes; `fleet-limit:<fleet>` guards the trucks of a fleet.
