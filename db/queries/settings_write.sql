-- name: SettingsMaterialCodes :many
-- M:settings/settings.repository.ts materialCodes: every material (active or not), in sort then code order.
SELECT code FROM material ORDER BY sort, code;

-- name: SettingsLastUpdate :one
-- M:settings/settings.repository.ts lastUpdate: the newest change of the rules or the targets and who made it (the other
-- site_setting rows have their own screens; the old
-- query was max(updated_at) with array_agg(updated_by ORDER BY updated_at DESC)[1], which sqlc cannot type). No row:
-- nothing was ever saved.
SELECT updated_at, updated_by FROM site_setting WHERE key IN ('rules', 'targets') ORDER BY updated_at DESC LIMIT 1;

-- name: SettingsSave :exec
-- DB:settings.ts saveSetting.
INSERT INTO site_setting (key, value, updated_by, updated_at)
VALUES (@key::text, @value::jsonb, @updated_by::text, now())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now();

-- updateTargetsFrom (M:settings/settings.repository.ts) is in internal/settings/repository.go: it works on every
-- material at once with unnest, which sqlc cannot parse (the old code ran two statements per material in a loop).

-- name: SettingsAudit :exec
-- M:settings/settings.repository.ts audit.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, 'settings_update', 'site_setting', 'site', @data::jsonb);

-- name: SettingsLockFleetLimit :exec
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('fleet_limit'))) AS l;

-- name: SettingsAuditFleetLimit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, 'fleet_limit_update', 'site_setting', 'fleet_limit', @data::jsonb);
