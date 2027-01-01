-- name: ReplacementUnitInfo :one
SELECT id, class AS cls, model_id FROM unit WHERE id = @id;

-- name: ReplacementActiveFleetOfLoader :one
SELECT id FROM fleet WHERE loader_unit_id = @unit_id AND is_active ORDER BY id LIMIT 1;

-- name: ReplacementOpenFleetOf :many
SELECT fleet_id FROM fleet_assignment WHERE unit_id = @unit_id AND ended_at IS NULL;

-- name: ReplacementOrder :one
SELECT unit_id, status FROM dispatch_order
WHERE kind = 'assign_fleet' AND status <> 'cancelled' AND (target->>'breakdownId')::bigint = @breakdown_id::bigint
ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: ReplacementLockUnit :exec
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext(@lock_key::text))) AS l;

-- name: ReplacementPendingAssign :many
SELECT 1::int AS one FROM dispatch_order WHERE unit_id = @unit_id AND kind = 'assign_fleet' AND status = 'sent' LIMIT 1;

-- name: ReplacementCloseOpenMoves :many
-- closeOpenMoves: the moves and dumping orders of the broken truck. A move that applied already is completed (the truck
-- moved when it was accepted), the others are cancelled. Locked from the newest, the order the worker uses.
WITH o AS (
  SELECT x.id, (x.status = 'sent' OR x.kind NOT IN ('assign_fleet', 'load_now')) AS waiting FROM dispatch_order x
  WHERE x.unit_id = @unit_id AND x.kind IN ('assign_fleet', 'load_now', 'next_load', 'dump_now', 'next_dump')
    AND x.status IN ('sent', 'acknowledged', 'in_progress')
  ORDER BY x.id DESC FOR UPDATE)
UPDATE dispatch_order d
SET status = CASE WHEN o.waiting THEN 'cancelled' ELSE 'completed' END,
    completed_at = CASE WHEN o.waiting THEN d.completed_at ELSE @at::timestamptz END
FROM o WHERE d.id = o.id RETURNING d.id, d.status;

-- name: ReplacementCloseAssignment :many
UPDATE fleet_assignment SET ended_at = @at
WHERE unit_id = @unit_id AND ended_at IS NULL AND fleet_id = @fleet_id RETURNING id;

-- name: ReplacementInsertDetached :exec
INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, assigned_by, reason, breakdown_id)
VALUES (@unit_id, NULL, @at, @actor::text, @reason::text, @breakdown_id::bigint);

-- name: ReplacementOpenLoader :one
SELECT id, breakdown_id, fleet_id, broken_unit_id, replacement_unit_id, donor_fleet_id, freed_area_ids,
       prev_calibration, returned_at
FROM loader_replacement WHERE breakdown_id = @breakdown_id AND returned_at IS NULL;

-- name: ReplacementModelPayloads :many
-- loadModelPayloads (DB:materials.ts:30): model order, then material order, then code.
SELECT mp.model_id, mp.material_code, mp.payload
FROM model_payload mp JOIN material m ON m.code = mp.material_code
ORDER BY mp.model_id, m.sort, mp.material_code;

-- name: ReplacementAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor, 'breakdown_replace', 'breakdown', @entity_id::text, @data::jsonb);

-- File note (at the end so sqlc does not use it as the doc comment of the first query):
-- Old text: apps/web/src/server/modules/replacements/replacements.repository.ts (unitInfo, activeFleetOfLoader,
-- openFleetOf, replacementOrder, lockPendingAssign, closeAssignment, insertDetachedAssignment, openLoaderReplacement,
-- audit). Only the placeholders changed, plus casts that give sqlc the types. openFleetOf is :many so a unit with no
-- open row and a row with fleet null both read as null (old `r?.fleetId ?? null`). fleetRows, truckRows and
-- loaderOptionRows are hand-written pgx in internal/replacement/repository.go (scalar sub-selects, array_agg).
