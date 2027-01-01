-- name: SettingsLoad :many
-- DB:settings.ts loadSettings: every site_setting row; the caller validates each value (a broken one is ignored).
SELECT key, value FROM site_setting;

-- name: SettingsOne :one
SELECT value FROM site_setting WHERE key = @key;
