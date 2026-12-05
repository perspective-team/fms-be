-- name: SiteStateDisplay :one
-- packages/db/src/repo/settings.ts loadSettings, only the display row (apps/web/src/server/display-tz.ts reads display.timezone).
SELECT value FROM site_setting WHERE key = 'display';
