-- name: AccessAdminLastChange :one
-- lastChange (M:access/access.repository.ts): the access version is the id of the newest `access_update` audit row; no
-- row (pgx.ErrNoRows) means nothing was ever changed, version 0.
SELECT a.id, a.ts, u.full_name AS by_name
FROM audit_log a LEFT JOIN app_user u ON u.id = a.actor
WHERE a.action = 'access_update'
ORDER BY a.id DESC LIMIT 1;

-- name: AccessAdminRoles :many
-- roleRows (M:access/access.repository.ts).
SELECT id, name, sort FROM role ORDER BY sort;

-- name: AccessAdminUserCounts :many
-- userCounts (M:access/access.repository.ts): active accounts per role.
SELECT role, count(*)::int AS n FROM app_user WHERE is_active GROUP BY role;

-- name: AccessAdminLockRoles :exec
-- lockRoles (M:access/access.repository.ts): two saves at the same time run one after the other, so the version check is safe.
SELECT id FROM role ORDER BY id FOR UPDATE;

-- name: AccessAdminDeleteRoleAccess :exec
-- writeRoleAccess, step 1 (M:access/access.repository.ts).
DELETE FROM role_access WHERE role_id = @role_id::text;

-- name: AccessAdminInsertRoleAccess :exec
-- writeRoleAccess, step 2: one row per key in the given order. A key twice is a primary key violation, like the old
-- multi-row insert (a 500 there too, see the task report).
INSERT INTO role_access (role_id, access_key) SELECT @role_id::text, unnest(@keys::text[]);

-- name: AccessAdminUpdateRole :exec
-- writeRoleAccess, step 3 (M:access/access.repository.ts).
UPDATE role SET home_key = @home_key::text, updated_at = now(), updated_by = @actor::text WHERE id = @role_id::text;

-- name: AccessAdminInsertAudit :one
-- insertAccessAudit (M:access/access.repository.ts): ts is left to now(), like the old insert.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, 'access_update', 'role', @entity_id::text, @data::jsonb)
RETURNING id;

-- name: AccessAdminHistory :many
-- listHistory (M:access/access.repository.ts).
SELECT a.id, a.ts, u.full_name AS by_name, a.data
FROM audit_log a LEFT JOIN app_user u ON u.id = a.actor
WHERE a.action = 'access_update'
ORDER BY a.id DESC LIMIT @row_limit::int;
