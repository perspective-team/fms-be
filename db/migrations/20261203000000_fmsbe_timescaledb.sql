-- migrate:up
-- fms-be only (no counterpart in the old repo). telemetry becomes a TimescaleDB hypertable.
-- 1-day chunks: retention deletes after TELEMETRY_RETENTION_DAYS (default 3), so whole chunks age out.
-- No default index: PRIMARY KEY (unit_id, ts) and telemetry_ts_brin already exist.
-- migrate_data: cutover converts a restored live database that already holds rows.
CREATE EXTENSION IF NOT EXISTS timescaledb;

SELECT create_hypertable('telemetry', by_range('ts', INTERVAL '1 day'),
  create_default_indexes => false, migrate_data => true);

ALTER TABLE telemetry SET (timescaledb.enable_columnstore = true,
  timescaledb.segmentby = 'unit_id', timescaledb.orderby = 'ts DESC');

CALL add_columnstore_policy('telemetry', after => INTERVAL '7 days');

-- migrate:down
-- The hypertable conversion itself is one-way: telemetry stays a hypertable. Only the columnstore is undone.
CALL remove_columnstore_policy('telemetry', if_exists => true);
ALTER TABLE telemetry SET (timescaledb.enable_columnstore = false);
