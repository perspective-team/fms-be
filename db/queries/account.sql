-- Accounts, control room sessions and the audit of schema core. Run on the pool of the core account only.

-- name: CoreInsertSession :exec
-- renewed_at 'epoch' is "never renewed" (old renewedAt ?? 0): the first screen that keeps a login alive renews it at once.
INSERT INTO core.auth_session (token_hash, account_id, password_stamp, renewed_at, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(account_id), sqlc.arg(password_stamp), 'epoch',
        now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision));

-- name: CoreSession :one
-- A live token: whose it is and the password stamp it was made with.
SELECT account_id, password_stamp, created_at, renewed_at FROM core.auth_session
WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > now();

-- name: CoreExtendSession :exec
UPDATE core.auth_session SET renewed_at = now(), expires_at = now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
WHERE token_hash = sqlc.arg(token_hash) AND revoked_at IS NULL;

-- name: CoreRevokeSession :exec
UPDATE core.auth_session SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: CoreDeleteOldSessions :exec
DELETE FROM core.auth_session WHERE expires_at < now() - interval '1 day';

-- name: CoreAccount :one
-- findAccount plus quickLoginEnabled (DB:repo/core.ts).
SELECT id, full_name, title, is_active, global_role, is_demo, must_change_password, password_hash,
       coalesce((SELECT quick_login_enabled FROM core.app_setting), false)::boolean AS quick_login
FROM core.account WHERE account.id = $1;

-- name: CoreGrants :many
-- listGrants (DB:repo/core.ts): an account with a global role opens every active site, whatever account_site says.
SELECT s.id AS site_id, r.id AS role_id, r.base_role,
       (s.is_active AND (a.global_role IS NOT NULL OR x.is_active))::boolean AS is_active
FROM core.account a
CROSS JOIN core.site s
LEFT JOIN core.account_site x ON x.account_id = a.id AND x.site_id = s.id
JOIN core.role r ON r.id = coalesce(a.global_role, x.role_id)
WHERE a.id = $1 AND (a.global_role IS NULL OR s.is_active)
ORDER BY s.sort, s.id;

-- name: CoreReplacePassword :execrows
-- The password the owner chose. No row: the hash is not the old one any more (just reset by someone else).
UPDATE core.account SET password_hash = sqlc.arg(new_hash), must_change_password = false
WHERE id = sqlc.arg(id) AND password_hash = sqlc.arg(old_hash);

-- name: CoreInsertAudit :exec
-- insertCoreAudit (DB:repo/core.ts); site_id null = counts for every site.
INSERT INTO core.audit_log (site_id, actor, action, entity, entity_id, data)
VALUES (sqlc.narg(site_id), sqlc.narg(actor), sqlc.arg(action), sqlc.narg(entity), sqlc.narg(entity_id), sqlc.arg(data));

-- name: CoreQuickLogins :many
-- listQuickLogins: the demo accounts of the login page.
SELECT id, full_name, title FROM core.account WHERE is_demo AND is_active ORDER BY created_at, id;

-- name: CoreQuickLogin :one
-- loadQuickLogin: no row counts as off.
SELECT quick_login_enabled, updated_by, updated_at FROM core.app_setting;

-- name: CoreEnsureSetting :exec
INSERT INTO core.app_setting DEFAULT VALUES ON CONFLICT DO NOTHING;

-- name: CoreLockQuickLogin :one
SELECT quick_login_enabled FROM core.app_setting FOR UPDATE;

-- name: CoreSetQuickLogin :exec
UPDATE core.app_setting SET quick_login_enabled = @enabled, updated_by = @actor::text, updated_at = now();
