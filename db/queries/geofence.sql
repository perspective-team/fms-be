-- name: GeofenceAll :many
-- DB:repo/site-geo.ts loadGeofences, columns the tablet map uses: every geofence, inactive ones too.
SELECT id, name, type, speed_limit_kmh, is_active, ST_AsGeoJSON(geom, 7)::jsonb AS geometry
FROM geofence ORDER BY id;
