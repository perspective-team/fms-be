-- name: AuthInsertSession :exec
-- D-P4-1: one row per issued token; expires_at = now() + TTL (old iron-session ttl, A:server/auth/session.ts:16).
INSERT INTO auth_session (token_hash, kind, user_id, unit_id, operator_id, operator_session_id, expires_at)
VALUES (sqlc.arg(token_hash), sqlc.arg(kind), sqlc.narg(user_id), sqlc.narg(unit_id), sqlc.narg(operator_id),
        sqlc.narg(operator_session_id), now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision));

-- name: AuthRevokeSession :exec
UPDATE auth_session SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: AuthControlUser :one
-- A live control token joined to its user. findUserById (A:server/modules/auth/auth.repository.ts:14) selects
-- id, full_name, role, is_active by id; currentUser checks is_active in code, so does the caller here.
SELECT u.id, u.full_name, u.role, u.is_active
FROM auth_session s
JOIN app_user u ON u.id = s.user_id
WHERE s.token_hash = $1 AND s.kind = 'control' AND s.revoked_at IS NULL AND s.expires_at > now();

-- name: AuthSessionUserID :one
-- The user a live control token names, active or not: old logoutController recorded session.userId from the cookie
-- without checking the user (A:server/modules/auth/auth.controller.ts:33).
SELECT user_id::text AS user_id FROM auth_session
WHERE token_hash = $1 AND kind = 'control' AND revoked_at IS NULL AND expires_at > now();

-- name: AuthTabletSession :one
-- A live tablet token whose operator_session is still open. The join is sessionActive
-- (A:server/modules/tablet/tablet.repository.ts:96): SELECT id FROM operator_session WHERE id = $1 AND logout_at IS NULL.
-- Unit and operator must match too (fixed old bug, B-14 in docs/QUESTIONS.md): after a reseed restarts the ids, a
-- token must not attach to a new session that reuses its id.
SELECT s.unit_id::text AS unit_id, s.operator_id::text AS operator_id, s.operator_session_id::bigint AS operator_session_id
FROM auth_session s
JOIN operator_session o ON o.id = s.operator_session_id AND o.logout_at IS NULL
  AND o.unit_id = s.unit_id AND o.operator_id = s.operator_id
WHERE s.token_hash = $1 AND s.kind = 'tablet' AND s.revoked_at IS NULL AND s.expires_at > now();

-- name: AuthLiveSession :one
-- A live token of the kind, whatever its user or operator_session: the map tile check (old hasSession only unsealed
-- the cookie, A:server/modules/site-map/basemap.controller.ts; D-P5-10).
SELECT EXISTS (
  SELECT 1 FROM auth_session
  WHERE token_hash = sqlc.arg(token_hash) AND kind = sqlc.arg(kind) AND revoked_at IS NULL AND expires_at > now()
) AS live;

-- name: AuthRoles :many
-- loadAccessMap (DB:repo/access.ts:11).
SELECT id, full_access, home_key FROM role;

-- name: AuthRoleAccess :many
-- loadAccessMap (DB:repo/access.ts:13).
SELECT role_id, access_key FROM role_access;

-- name: AuthFindUser :one
-- findUserById (A:server/modules/auth/auth.repository.ts:14).
SELECT id, full_name, role, title, password_hash, is_active FROM app_user WHERE id = $1;

-- name: AuthInsertAudit :exec
-- insertAudit (A:server/modules/auth/auth.repository.ts:21): entity_id is the actor.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.narg(actor), sqlc.arg(action), 'app_user', sqlc.narg(actor), sqlc.arg(data));
