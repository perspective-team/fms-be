-- name: AuthInsertSession :exec
-- D-P4-1: one row per tablet token; expires_at = now() + TTL (old iron-session ttl, A:server/auth/session.ts).
INSERT INTO auth_session (token_hash, kind, unit_id, operator_id, operator_session_id, expires_at)
VALUES (sqlc.arg(token_hash), 'tablet', sqlc.arg(unit_id)::text, sqlc.arg(operator_id)::text,
        sqlc.arg(operator_session_id)::bigint, now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision));

-- name: AuthRevokeSession :exec
UPDATE auth_session SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL;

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

-- name: AuthLiveTablet :one
-- A live tablet token, whatever its operator_session: the map tile check (old mapAccess only opened the cookie).
SELECT EXISTS (
  SELECT 1 FROM auth_session WHERE token_hash = $1 AND kind = 'tablet' AND revoked_at IS NULL AND expires_at > now()
) AS live;

-- name: CoreRoles :many
-- loadAccessMap and loadRoles (DB:repo/access.ts) in one read.
SELECT id, name, base_role, is_builtin, sort, full_access, home_key FROM core.role ORDER BY sort, id;

-- name: CoreRoleAccess :many
SELECT role_id, access_key FROM core.role_access;
