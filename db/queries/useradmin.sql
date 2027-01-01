-- Accounts of the Pengguna page (M:users/users.repository.ts). Run on the pool of the core account only.

-- name: UserList :many
-- listAccounts: accounts with every access row, the inactive ones too. id: only that account. site_ids: only accounts
-- without a global role that have a row on one of these sites.
SELECT a.id, a.full_name, a.title, a.is_active, a.global_role, a.is_demo, a.must_change_password,
       coalesce((SELECT jsonb_agg(jsonb_build_object('siteId', x.site_id, 'roleId', x.role_id, 'isActive', x.is_active)
                                  ORDER BY s.sort, s.id)
                 FROM core.account_site x JOIN core.site s ON s.id = x.site_id
                 WHERE x.account_id = a.id), '[]')::jsonb AS grants
FROM core.account a
WHERE (sqlc.narg(id)::text IS NULL OR a.id = sqlc.narg(id)::text)
  AND (sqlc.narg(site_ids)::text[] IS NULL
       OR (a.global_role IS NULL AND EXISTS (SELECT 1 FROM core.account_site x
           WHERE x.account_id = a.id AND x.site_id = ANY(sqlc.narg(site_ids)::text[]))))
ORDER BY a.full_name, a.id;

-- name: UserLockAll :exec
-- lockAccounts: every change of an account waits here until the one before it is done.
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('fms.core.accounts'))) AS l;

-- name: UserLock :exec
-- lockAccount: a password change does not go through UserLockAll. NO KEY, so the foreign key checks on core.account (an
-- audit row, a saved role) neither wait nor deadlock.
SELECT 1 FROM core.account WHERE id = @id FOR NO KEY UPDATE;

-- name: UserLockRoles :many
-- lockSiteRoles: the roles of ids that can be given per site, locked so none is deleted before the access is saved.
SELECT id FROM core.role WHERE id = ANY(@ids::text[]) AND id NOT IN ('developer', 'central_admin') ORDER BY id FOR KEY SHARE;

-- name: UserInsert :execrows
-- insertAccount; no row: the username is taken.
INSERT INTO core.account (id, full_name, title, global_role, password_hash, must_change_password)
VALUES (@id, @full_name, sqlc.narg(title), sqlc.narg(global_role), @password_hash, true)
ON CONFLICT DO NOTHING;

-- name: UserSaveGrant :exec
INSERT INTO core.account_site (account_id, site_id, role_id, is_active) VALUES (@account_id, @site_id, @role_id, @is_active)
ON CONFLICT (account_id, site_id) DO UPDATE SET role_id = EXCLUDED.role_id, is_active = EXCLUDED.is_active;

-- name: UserSetActive :exec
UPDATE core.account SET is_active = @is_active WHERE id = @id;

-- name: UserSetTemporaryPassword :exec
UPDATE core.account SET password_hash = @password_hash, must_change_password = true WHERE id = @id;

-- name: UserSetGlobalRole :exec
UPDATE core.account SET global_role = sqlc.narg(global_role) WHERE id = @id;

-- name: UserCloseAllSites :exec
-- closeAllSites: an inactive row on every site, so the name stays in the history of each and access from before the
-- global role does not come back. New rows take a built-in role, which never keeps a custom role from being deleted.
INSERT INTO core.account_site (account_id, site_id, role_id, is_active)
SELECT @id::text, id, 'dispatcher', false FROM core.site
ON CONFLICT (account_id, site_id) DO UPDATE SET is_active = false;
