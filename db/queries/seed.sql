-- name: SiteProfile :one
SELECT coalesce(value->>'id', '')::text AS profile FROM site_setting WHERE key = 'site_profile';

-- name: UpsertDeveloper :exec
-- Same row as the old seed's developer account (data/master/users.json); a reseed replaces the password.
INSERT INTO app_user (id, full_name, role, title, password_hash)
VALUES ('developer', 'Developer', 'developer', 'Developer sistem', $1)
ON CONFLICT (id) DO UPDATE
SET full_name = EXCLUDED.full_name, role = EXCLUDED.role, title = EXCLUDED.title,
    password_hash = EXCLUDED.password_hash, is_active = true;

-- name: HasUnits :one
SELECT EXISTS (SELECT 1 FROM unit) AS has_units;
