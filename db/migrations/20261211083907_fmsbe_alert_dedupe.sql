-- migrate:up
-- fms-be only (Q-P3-4, Abel 11 Dec): worker alerts without an event table of their own are written once per
-- type + unit + event time, so a batch replayed after a crash does not duplicate them (the worker inserts with
-- ON CONFLICT DO NOTHING and publishes only a new row). Covered: idle, offline, geofence_violation, hm_missing, the
-- fuel tamper alert (fuel_anomaly without ref_table; the refuel deviation alert has ref_table 'refuel_event' and is
-- kept once by the refuel_event key), and fatigue and left_dump_loaded (same key as their old exists-check).
-- ref_id (hm_missing: the session) and payload geofenceId (geofence_violation: the zone) are part of the key, so two
-- sessions closed in one sweep, or two restricted zones entered at the same moment, keep one alert each.
-- alert is a plain table (only telemetry is a hypertable), so the index needs no time column rule.
-- A NULL unit_id never conflicts (NULLs are distinct), like the old exists-check.

-- Duplicates already stored: keep the oldest id per key. Activity rows other than 'created' (acknowledged, notes,
-- resolved by a user) move to the kept alert; the rest go with the duplicate (alert_activity ON DELETE CASCADE).
-- No other table references alert.id. Two statements with the same CTE (a temp table would become an sqlc model).
WITH k AS (
  SELECT id, min(id) OVER (
    PARTITION BY type, unit_id, created_at, COALESCE(ref_id, 0), COALESCE(payload->>'geofenceId', '')) AS keep
  FROM alert
  WHERE unit_id IS NOT NULL
    AND (type IN ('idle', 'offline', 'geofence_violation', 'hm_missing', 'fatigue', 'left_dump_loaded')
         OR (type = 'fuel_anomaly' AND ref_table IS NULL))
)
UPDATE alert_activity a SET alert_id = k.keep FROM k WHERE a.alert_id = k.id AND k.id <> k.keep AND a.action <> 'created';

WITH k AS (
  SELECT id, min(id) OVER (
    PARTITION BY type, unit_id, created_at, COALESCE(ref_id, 0), COALESCE(payload->>'geofenceId', '')) AS keep
  FROM alert
  WHERE unit_id IS NOT NULL
    AND (type IN ('idle', 'offline', 'geofence_violation', 'hm_missing', 'fatigue', 'left_dump_loaded')
         OR (type = 'fuel_anomaly' AND ref_table IS NULL))
)
DELETE FROM alert WHERE id IN (SELECT id FROM k WHERE id <> keep);

CREATE UNIQUE INDEX alert_worker_once_key
  ON alert (type, unit_id, created_at, (COALESCE(ref_id, 0)), (COALESCE(payload->>'geofenceId', '')))
  WHERE type IN ('idle', 'offline', 'geofence_violation', 'hm_missing', 'fatigue', 'left_dump_loaded')
     OR (type = 'fuel_anomaly' AND ref_table IS NULL);

-- migrate:down
-- Deleted duplicates are not restored.
DROP INDEX alert_worker_once_key;
