-- migrate:up
-- fms-be only, like 20261211083907: the standby_moving alert of the worker is written once per unit and event time, so a
-- batch replayed after a crash does not duplicate it (the old insertAlertOnce looked for the row first).
CREATE UNIQUE INDEX alert_standby_once_key ON alert (type, unit_id, created_at) WHERE type = 'standby_moving';

-- migrate:down
DROP INDEX alert_standby_once_key;
