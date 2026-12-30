-- Roles and their access live in schema core and count for every site (M:access/access.repository.ts). Run on the pool of
-- the core account, except AccessAdminUserCounts.

-- name: AccessAdminLastChange :one
-- lastChange: the access version is the id of the newest access or role audit row; no row means version 0.
SELECT a.id, a.ts, u.full_name AS by_name
FROM core.audit_log a LEFT JOIN core.account u ON u.id = a.actor
WHERE a.action = ANY(@actions::text[])
ORDER BY a.id DESC LIMIT 1;

-- name: AccessAdminUserCounts :many
-- userCounts: active accounts per role on this site only, so on the pool of the site.
SELECT role, count(*)::int AS n FROM app_user WHERE is_active GROUP BY role;

-- name: AccessAdminUsedBy :one
-- usedByCounts: accounts with this role on any site, inactive access included (the foreign key keeps the role while there is one).
SELECT count(DISTINCT account_id)::int FROM core.account_site WHERE role_id = $1;

-- name: AccessAdminLockRoles :exec
-- lockRoles: two saves at the same time run one after the other, so the version check is safe.
SELECT id FROM core.role ORDER BY id FOR UPDATE;

-- name: AccessAdminInsertRole :exec
-- insertRole: to the right of the built-in roles; numbers under 100 stay free for built-in roles added later.
INSERT INTO core.role (id, name, sort, home_key, base_role)
SELECT @id::text, @name::text, greatest(max(sort) + 1, 100), @home_key::text, @base_role::text FROM core.role;

-- name: AccessAdminRenameRole :exec
UPDATE core.role SET name = @name, base_role = @base_role, updated_at = now(), updated_by = @actor::text WHERE id = @id;

-- name: AccessAdminDeleteRole :exec
-- role_access goes with it (CASCADE); still used by an account: 23001.
DELETE FROM core.role WHERE id = $1;

-- name: AccessAdminDeleteRoleAccess :exec
DELETE FROM core.role_access WHERE role_id = @role_id::text;

-- name: AccessAdminInsertRoleAccess :exec
-- DISTINCT: a key the client sent twice would break the primary key.
INSERT INTO core.role_access (role_id, access_key) SELECT DISTINCT @role_id::text, unnest(@keys::text[]);

-- name: AccessAdminUpdateRole :exec
UPDATE core.role SET home_key = @home_key::text, updated_at = now(), updated_by = @actor::text WHERE id = @role_id::text;

-- name: AccessAdminHistory :many
SELECT a.id, a.ts, u.full_name AS by_name, a.action, a.data
FROM core.audit_log a LEFT JOIN core.account u ON u.id = a.actor
WHERE a.action = ANY(@actions::text[])
ORDER BY a.id DESC LIMIT @row_limit::int;
