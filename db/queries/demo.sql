-- Demo Panel (Task 27). Old text: M:demo/demo.service.ts and restoreSeedFleets of DB:fleets.ts. Only the placeholders
-- change.

-- name: DemoSetGeofenceActive :exec
-- setGeofence (demo.service.ts:62)
UPDATE geofence SET is_active = sqlc.arg(active), updated_at = now() WHERE id = sqlc.arg(id);

-- name: DemoBlastUnits :many
-- SCN-09: trucks of F1 and F2 plus the two Pit Utara excavators (UNION, no ORDER BY, like the old text).
SELECT unit_id FROM fleet_assignment WHERE ended_at IS NULL AND fleet_id IN ('F1', 'F2')
UNION SELECT unnest(ARRAY['EX-01', 'EX-02']);

-- name: DemoOpenBreakdowns :many
-- reset: open breakdowns, read before the transaction.
SELECT id, unit_id FROM breakdown WHERE status <> 'resolved';

-- name: DemoCurrentAssignments :many
SELECT unit_id, fleet_id FROM fleet_assignment WHERE ended_at IS NULL;

-- name: DemoEndAssignment :exec
UPDATE fleet_assignment SET ended_at = sqlc.arg(at) WHERE unit_id = sqlc.arg(unit_id) AND ended_at IS NULL;

-- name: DemoInsertAssignment :exec
INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, assigned_by, reason)
VALUES (sqlc.arg(unit_id), sqlc.narg(fleet_id), sqlc.arg(at), sqlc.arg(actor), 'Reset demo');

-- name: DemoClearDumpOverrides :exec
-- the dump point of Assign goes back to the dump point of the fleet
UPDATE fleet_assignment SET dump_geofence_id = NULL WHERE ended_at IS NULL AND dump_geofence_id IS NOT NULL;

-- name: DemoReopenSiteRoads :many
UPDATE road_segment SET is_active = true, updated_at = now() WHERE source = 'site' AND NOT is_active RETURNING id;

-- name: DemoReturnReplacements :exec
-- restoreSeedFleets (DB:fleets.ts:284) from here to DemoUpsertConversation.
UPDATE loader_replacement SET returned_at = sqlc.arg(at), returned_by = sqlc.narg(actor) WHERE returned_at IS NULL;

-- name: DemoDeactivateFleets :many
WITH before AS (SELECT id, is_active FROM fleet FOR UPDATE)
UPDATE fleet f SET is_active = false, updated_at = sqlc.arg(at), updated_by = sqlc.narg(actor)
FROM before b WHERE b.id = f.id AND b.is_active
RETURNING f.id;

-- name: DemoRenameNonSeed :many
UPDATE fleet SET name = name || ' (' || id || ')', updated_at = sqlc.arg(at), updated_by = sqlc.narg(actor)
WHERE NOT (id = ANY(sqlc.arg(seed_ids)::text[])) AND lower(btrim(name)) = ANY(sqlc.arg(seed_names)::text[])
RETURNING id;

-- name: DemoTempSeedNames :exec
UPDATE fleet SET name = id || ' ~reset' WHERE id = ANY(sqlc.arg(seed_ids)::text[]);

-- name: DemoUpsertRoute :exec
INSERT INTO route (id, name, kind, fleet_id, from_node, to_node, node_ids, edges, length_m)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(fleet_id), sqlc.arg(from_node), sqlc.arg(to_node),
        sqlc.arg(node_ids), sqlc.arg(edges), sqlc.arg(length_m))
ON CONFLICT (id) DO UPDATE SET
  name = EXCLUDED.name, kind = EXCLUDED.kind, fleet_id = EXCLUDED.fleet_id,
  from_node = EXCLUDED.from_node, to_node = EXCLUDED.to_node, node_ids = EXCLUDED.node_ids,
  edges = EXCLUDED.edges, length_m = EXCLUDED.length_m;

-- name: DemoUpsertFleet :exec
INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, dump_geofence_id, haul_route_id,
                   return_route_id, is_active, haul_group, calibration, updated_at, updated_by)
VALUES (sqlc.arg(id), sqlc.arg(name), NULL, sqlc.arg(material_code), sqlc.arg(load_geofence_id),
        sqlc.arg(dump_geofence_id), sqlc.arg(haul_route_id), sqlc.arg(return_route_id), sqlc.arg(is_active),
        sqlc.narg(haul_group), sqlc.arg(calibration), sqlc.arg(at), sqlc.narg(actor))
ON CONFLICT (id) DO UPDATE SET
  name = EXCLUDED.name, loader_unit_id = EXCLUDED.loader_unit_id, material_code = EXCLUDED.material_code,
  load_geofence_id = EXCLUDED.load_geofence_id, dump_geofence_id = EXCLUDED.dump_geofence_id,
  haul_route_id = EXCLUDED.haul_route_id, return_route_id = EXCLUDED.return_route_id,
  is_active = EXCLUDED.is_active, haul_group = EXCLUDED.haul_group, calibration = EXCLUDED.calibration,
  updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by;

-- name: DemoRestoreLoadArea :exec
UPDATE geofence SET material_code = sqlc.narg(material_code), loader_unit_id = NULL,
  updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id);

-- name: DemoUpsertConversation :exec
INSERT INTO conversation (id, kind, fleet_id, title) VALUES (sqlc.arg(id), 'broadcast', sqlc.arg(fleet_id), sqlc.arg(title))
ON CONFLICT (id) DO UPDATE SET title = EXCLUDED.title, fleet_id = EXCLUDED.fleet_id;

-- name: DemoCloseBlastZone :exec
-- reset, after restoreSeedFleets: the blasting zone off, open suggestions and alerts closed.
UPDATE geofence SET is_active = false, updated_at = now() WHERE id = 'GF-RZ-BLAST';

-- name: DemoCancelOrders :many
-- cancelOpenOrders: locked from the newest, the order the worker uses when an order is accepted.
WITH o AS (
  SELECT id FROM dispatch_order WHERE status IN ('sent', 'acknowledged', 'in_progress')
  ORDER BY id DESC FOR UPDATE)
UPDATE dispatch_order d SET status = 'cancelled' FROM o WHERE d.id = o.id
RETURNING d.id, d.unit_id;

-- name: DemoExpireSuggestions :exec
UPDATE dispatch_suggestion SET status = 'expired', decided_at = sqlc.arg(at) WHERE status = 'open';

-- name: DemoResolveAlerts :exec
UPDATE alert SET status = 'resolved', resolved_at = sqlc.arg(at), resolved_by = sqlc.arg(actor)
WHERE status IN ('open', 'acknowledged', 'in_progress');
