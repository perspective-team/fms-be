-- name: SiteProfile :one
SELECT coalesce(value->>'id', '')::text AS profile FROM site_setting WHERE key = 'site_profile';

-- name: HasUnits :one
SELECT EXISTS (SELECT 1 FROM unit) AS has_units;

-- name: SeedAccountExists :one
SELECT EXISTS (SELECT 1 FROM core.account WHERE id = $1);

-- name: SeedInsertAccount :execrows
-- seedAccounts (DB:seed/accounts.ts): an existing account is never changed.
INSERT INTO core.account (id, full_name, title, password_hash, global_role, is_demo)
VALUES (@id, @full_name, sqlc.narg(title), @password_hash, sqlc.narg(global_role), @is_demo)
ON CONFLICT DO NOTHING;

-- name: SeedGrantDemo :exec
-- A demo username can already belong to a real person, who must not get access: only a demo account does. FOR SHARE
-- waits for a change of that account that is still running, then checks is_demo again.
INSERT INTO core.account_site (account_id, site_id, role_id)
SELECT a.id, @site_id::text, @role_id::text FROM core.account a WHERE a.id = @account_id AND a.is_demo FOR SHARE
ON CONFLICT DO NOTHING;
