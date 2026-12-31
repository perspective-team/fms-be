-- Accounts that only the parity cases use, loaded into both databases by tools/parity/stack.sh reset (password: that of
-- the dispatcher, see parity/roles.yaml). Site bka.
--   parity-noacc            a role without any access key: 403 everywhere
--   parity-dev              developer (the stack has no DEVELOPER_PASSWORD, so the seed makes none)
--   parity-off, parity-off2    switched off by the trigger at the moment their login is logged
--   parity-role, parity-role2  dispatcher at login, maintenance right after it (same trigger)
INSERT INTO core.role (id, name, sort, full_access, home_key, base_role)
VALUES ('parity-noacc', 'Parity tanpa akses', 99, false, 'live', 'dispatcher');

INSERT INTO core.account (id, full_name, password_hash, global_role)
SELECT v.id, v.name, a.password_hash, v.global_role
FROM core.account a, (VALUES
  ('parity-noacc', 'Parity Tanpa Akses', NULL),
  ('parity-dev', 'Parity Dev', 'developer'),
  ('parity-off', 'Parity Off', NULL),
  ('parity-off2', 'Parity Off Dua', NULL),
  ('parity-role', 'Parity Role', NULL),
  ('parity-role2', 'Parity Role Dua', NULL)
) AS v (id, name, global_role)
WHERE a.id = 'dispatcher';

INSERT INTO core.account_site (account_id, site_id, role_id)
SELECT id, 'bka', CASE id WHEN 'parity-noacc' THEN 'parity-noacc' ELSE 'dispatcher' END
FROM core.account WHERE id LIKE 'parity-%' AND global_role IS NULL;

CREATE FUNCTION core.parity_after_login() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.actor LIKE 'parity-off%' THEN
    UPDATE core.account SET is_active = false WHERE id = NEW.actor;
  ELSE
    UPDATE core.account_site SET role_id = 'maintenance' WHERE account_id = NEW.actor;
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER parity_after_login AFTER INSERT ON core.audit_log FOR EACH ROW
WHEN (NEW.action = 'login' AND (NEW.actor LIKE 'parity-off%' OR NEW.actor LIKE 'parity-role%'))
EXECUTE FUNCTION core.parity_after_login();

-- The demo accounts log in only while quick login is on, and a new site starts with it off.
INSERT INTO core.app_setting DEFAULT VALUES ON CONFLICT DO NOTHING;
UPDATE core.app_setting SET quick_login_enabled = true;
