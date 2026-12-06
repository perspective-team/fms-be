-- name: RouteFindOne :one
SELECT id, name, kind, fleet_id, from_node, to_node, node_ids, edges, waypoints, length_m, created_at
FROM route WHERE id = @id;

-- File note (at the end so sqlc does not use it as the doc comment of the first query):
-- Old text: apps/web/src/server/modules/routes/routes.repository.ts `findOne`, without the constant columns
-- (`NULL AS geometry`, `false AS used`). Task 16 adds the rest of the route reads.
