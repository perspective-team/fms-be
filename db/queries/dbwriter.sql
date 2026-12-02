-- name: InsertTelemetryBatch :exec
-- Old text: W:writer.ts (jsonb_to_recordset batch, ON CONFLICT DO NOTHING keeps a replayed batch idempotent).
INSERT INTO telemetry (unit_id, ts, geom, speed_kmh, heading_deg, ignition, fuel_in_lph, fuel_out_lph,
                       fuel_total_l, payload, hm)
SELECT x.unit_id, x.ts, ST_SetSRID(ST_MakePoint(x.lon, x.lat), 4326), x.speed_kmh, x.heading_deg, x.ignition,
       x.fuel_in_lph, x.fuel_out_lph, x.fuel_total_l, x.payload, x.hm
FROM jsonb_to_recordset(@rows::jsonb) AS x(unit_id text, ts timestamptz, lon float8, lat float8, speed_kmh real, heading_deg smallint,
         ignition boolean, fuel_in_lph real, fuel_out_lph real, fuel_total_l float8, payload real, hm numeric)
ON CONFLICT (unit_id, ts) DO NOTHING;

-- name: UpsertFuelHourlyBatch :exec
-- Adds (does not overwrite) so a restart or a replay never loses what an earlier flush wrote.
-- Old text had SELECT *; sqlc turns that over a recordset into one column, so the columns are listed.
INSERT INTO fuel_hourly (unit_id, hour_start, fuel_in_l, fuel_out_l, fuel_used_l, engine_s, idle_s, idle_fuel_l,
                         working_s, distance_m)
SELECT x.unit_id, x.hour_start, x.fuel_in_l, x.fuel_out_l, x.fuel_used_l, x.engine_s, x.idle_s, x.idle_fuel_l,
       x.working_s, x.distance_m
FROM jsonb_to_recordset(@rows::jsonb) AS x(unit_id text, hour_start timestamptz,
       fuel_in_l numeric, fuel_out_l numeric, fuel_used_l numeric, engine_s int, idle_s int, idle_fuel_l numeric,
       working_s int, distance_m int)
ON CONFLICT (unit_id, hour_start) DO UPDATE SET
  fuel_in_l = fuel_hourly.fuel_in_l + EXCLUDED.fuel_in_l,
  fuel_out_l = fuel_hourly.fuel_out_l + EXCLUDED.fuel_out_l,
  fuel_used_l = fuel_hourly.fuel_used_l + EXCLUDED.fuel_used_l,
  engine_s = fuel_hourly.engine_s + EXCLUDED.engine_s,
  idle_s = fuel_hourly.idle_s + EXCLUDED.idle_s,
  idle_fuel_l = fuel_hourly.idle_fuel_l + EXCLUDED.idle_fuel_l,
  working_s = fuel_hourly.working_s + EXCLUDED.working_s,
  distance_m = fuel_hourly.distance_m + EXCLUDED.distance_m;
