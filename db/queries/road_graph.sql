-- name: RoadGraphSegments :many
SELECT id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, grade_pct, two_way,
       source, is_active,
       ST_AsGeoJSON(geom)::jsonb AS geometry
FROM road_segment ORDER BY id;

-- name: RoadGraphNodes :many
SELECT id, kind, name, elev_rl, source, props, ST_AsGeoJSON(geom)::jsonb AS geometry FROM road_node ORDER BY id;

-- name: RoadNetworkKey :one
SELECT concat_ws('|', s.n, s.t, n.n, n.t)::text AS k
FROM (SELECT count(*) AS n, max(updated_at) AS t FROM road_segment) s,
     (SELECT count(*) AS n, max(updated_at) AS t FROM road_node) n;

-- Old text: packages/db/src/repo/site-geo.ts loadRoadSegments, loadRoadNodes, roadNetworkKey (used by
-- apps/web/src/server/modules/routes/road-graph.ts). The ::text cast only names the type for sqlc.
