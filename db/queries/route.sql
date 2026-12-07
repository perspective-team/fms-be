-- name: RouteList :many
-- list (M:routes/routes.repository.ts): custom routes first, newest first. `geometry` is GeoJSON with 7 decimals (NULL for
-- a route without a line); `used` is a fleet or an order that points at the route.
SELECT r.id, r.name, r.kind, r.fleet_id, r.from_node, r.to_node, r.node_ids, r.edges, r.waypoints, r.length_m,
       ST_AsGeoJSON(r.geom, 7)::jsonb AS geometry, r.created_at,
       (EXISTS (SELECT 1 FROM fleet f WHERE f.haul_route_id = r.id OR f.return_route_id = r.id)
        OR EXISTS (SELECT 1 FROM dispatch_order o WHERE o.route_id = r.id))::boolean AS used
FROM route r ORDER BY (r.kind = 'custom') DESC, r.created_at DESC, r.id;

-- name: RouteFindOne :one
-- findOne (M:routes/routes.repository.ts), without the constant columns (`NULL AS geometry`, `false AS used`).
SELECT id, name, kind, fleet_id, from_node, to_node, node_ids, edges, waypoints, length_m, created_at
FROM route WHERE id = @id;

-- name: RouteLockID :exec
-- nextId, first statement: two saves at once must not get the same number (#43); held until the transaction ends.
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('route_id'))) AS l;

-- name: RouteMaxCustomNumber :one
-- nextId, second statement: the highest number of the ids `R-C-<n>`, plus one. The cast to int fails past 2^31 (old bug).
SELECT (coalesce(max(substring(id FROM '^R-C-(\d+)$')::int), 0) + 1)::int AS n FROM route WHERE id ~ '^R-C-\d+$';

-- name: RouteInsert :exec
-- insert (M:routes/routes.repository.ts): a custom route; `line` is the GeoJSON LineString text.
INSERT INTO route (id, name, kind, from_node, to_node, node_ids, edges, waypoints, length_m, geom, created_by)
VALUES (sqlc.arg(id)::text, sqlc.arg(name)::text, 'custom', sqlc.arg(from_node)::text, sqlc.arg(to_node)::text,
        sqlc.arg(node_ids)::text[], sqlc.arg(edges)::jsonb, sqlc.arg(waypoints)::jsonb, sqlc.arg(length_m)::numeric,
        ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(line)::text), 4326), sqlc.arg(actor)::text);

-- name: RouteIsUsed :one
-- isUsed (M:routes/routes.repository.ts): a fleet or an order uses the route, so it stays as history.
SELECT (EXISTS (SELECT 1 FROM fleet WHERE haul_route_id = @id::text OR return_route_id = @id::text)
        OR EXISTS (SELECT 1 FROM dispatch_order WHERE route_id = @id::text))::boolean AS used;

-- name: RouteDelete :exec
-- remove (M:routes/routes.repository.ts)
DELETE FROM route WHERE id = @id::text;

-- name: RouteAudit :exec
-- audit (M:routes/routes.repository.ts): entity is always 'route'; ts is left to now().
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.arg(actor)::text, sqlc.arg(action)::text, 'route', sqlc.arg(entity_id)::text, sqlc.arg(data)::jsonb);

-- name: RouteFleetTrucks :many
-- fleetTrucks (M:routes/routes.repository.ts): the trucks now in the fleet, for "send to the fleet".
SELECT unit_id FROM fleet_assignment WHERE fleet_id = @fleet_id::text AND ended_at IS NULL ORDER BY unit_id;
