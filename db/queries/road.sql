-- name: RoadSegmentsGeo :many
-- A:modules/roads/roads.repository.ts segmentsGeo: every segment (active and not) for the map, with the used flag.
SELECT s.id, s.road_code, s.road_name, s.kind, s.from_node, s.to_node, s.length_m, s.speed_limit_kmh, s.width_m,
       s.grade_pct, s.two_way, s.source, s.is_active,
       EXISTS (SELECT 1 FROM route r WHERE r.edges @> jsonb_build_array(jsonb_build_object('edge', s.id))) AS used,
       ST_AsGeoJSON(s.geom, 7)::jsonb AS geometry
FROM road_segment s ORDER BY s.road_code, s.id;

-- name: RoadSigns :many
-- A:modules/roads/roads.repository.ts listSigns: active signs on active segments, with the travel bearing at the sign
-- (segment +-5 m, +180 for the reverse direction).
-- Differences from the old text, none changes a value: speed_limit_kmh is not cast to int (sqlc would call a cast
-- NOT NULL, smallint prints the same number); lon and lat are cast to float8 (they already are, sqlc cannot tell);
-- the bearing, NULL for two-way signs and for a degenerate segment, comes as no_bearing plus a value (sqlc cannot
-- see a CASE with NULL as nullable, and scanning NULL into float8 would fail).
WITH p AS (
  SELECT p.*, s.road_code, s.from_node, s.to_node, s.geom AS sgeom, s.length_m,
         ST_LineLocatePoint(s.geom, p.geom) AS f
  FROM road_point p JOIN road_segment s ON s.id = p.segment_id
  WHERE p.kind = 'sign' AND p.is_active AND s.is_active
), b AS (
  SELECT p.*,
         CASE WHEN direction = 'both' THEN NULL ELSE
           mod(degrees(ST_Azimuth(
             ST_LineInterpolatePoint(sgeom, greatest(f - 5 / greatest(length_m, 1), 0))::geography,
             ST_LineInterpolatePoint(sgeom, least(f + 5 / greatest(length_m, 1), 1))::geography
           ))::numeric + CASE WHEN direction = 'reverse' THEN 180 ELSE 0 END, 360)::float8
         END AS bearing_raw
  FROM p
)
SELECT id, sign_type, speed_limit_kmh, label, direction, segment_id, road_code AS road,
       from_node, to_node, source, ST_X(geom)::float8 AS lon, ST_Y(geom)::float8 AS lat,
       (bearing_raw IS NULL)::boolean AS no_bearing, coalesce(bearing_raw, 0)::float8 AS bearing
FROM b ORDER BY road_code, id;
