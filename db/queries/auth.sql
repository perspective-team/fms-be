-- name: AuthInsertSession :exec
-- D-P4-1: one row per tablet token; expires_at = now() + TTL (old iron-session ttl, A:server/auth/session.ts).
INSERT INTO auth_session (token_hash, kind, unit_id, operator_id, operator_session_id, expires_at)
VALUES (sqlc.arg(token_hash), 'tablet', sqlc.arg(unit_id)::text, sqlc.arg(operator_id)::text,
        sqlc.arg(operator_session_id)::bigint, now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision));

-- name: AuthRevokeSession :exec
UPDATE auth_session SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: AuthTabletOwner :one
-- The operator and session a live tablet token names, whatever became of that session (`open`), with what decides how long
-- the login lasts (old requireTablet and openSessionInfo in one read).
-- Unit and operator must match the session (fixed old bug, B-14 in docs/QUESTIONS.md): after a reseed restarts the ids, a
-- token must not attach to a new session that reuses its id.
SELECT o.unit_id, o.operator_id, o.id AS session_id, (o.logout_at IS NULL)::boolean AS open, o.shift_date, o.shift_code,
       p.is_active AS operator_active
FROM auth_session s
JOIN operator_session o ON o.id = s.operator_session_id AND o.unit_id = s.unit_id AND o.operator_id = s.operator_id
JOIN operator p ON p.id = o.operator_id
WHERE s.token_hash = $1 AND s.kind = 'tablet' AND s.revoked_at IS NULL AND s.expires_at > now();

-- name: AuthOpenSessionShift :one
-- The shift of an operator session that is not closed (old openSessionInfo).
SELECT shift_date, shift_code FROM operator_session WHERE id = $1 AND logout_at IS NULL;

-- name: AuthRenewTablet :execrows
-- At most once per renew_after: only a token whose expiry is that much older than a fresh one.
UPDATE auth_session SET expires_at = now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision)
WHERE token_hash = sqlc.arg(token_hash) AND kind = 'tablet' AND revoked_at IS NULL AND expires_at > now()
  AND expires_at < now() + make_interval(secs => sqlc.arg(ttl_seconds)::double precision - sqlc.arg(renew_after_seconds)::double precision);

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
