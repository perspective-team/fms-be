-- name: UnitLastPositions :many
SELECT unit_id, ts, ST_X(geom)::float8 AS lon, ST_Y(geom)::float8 AS lat, speed_kmh, heading_deg
FROM v_unit_last_position
ORDER BY unit_id;
