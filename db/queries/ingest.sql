-- name: IngestUnits :many
-- loadUnits (W:ingest/main.ts): the active units of one site with their GPS IMEI from Master Data, '' without one.
SELECT id, coalesce(devices->>'gps_imei', '')::text AS imei FROM unit WHERE is_active ORDER BY id;
