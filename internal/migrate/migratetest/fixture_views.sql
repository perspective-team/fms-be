CREATE VIEW {site}.test_account AS
  SELECT u.id, u.full_name, u.role, u.title, a.password_hash, a.is_active, a.created_at
  FROM {site}.app_user u JOIN core.account a ON a.id = u.id;
ALTER VIEW {site}.test_account ALTER is_active SET DEFAULT true;
CREATE VIEW {site}.test_role AS
  SELECT id, name, description, sort, full_access, home_key, updated_at, updated_by FROM core.role;
CREATE VIEW {site}.test_role_access AS SELECT role_id, access_key FROM core.role_access;

CREATE FUNCTION {site}.test_account_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = core, pg_temp AS $$
DECLARE global text := CASE WHEN NEW.role IN ('developer', 'central_admin') THEN NEW.role END;
BEGIN
  INSERT INTO core.account (id, full_name, title, password_hash, is_active, global_role)
  VALUES (NEW.id, NEW.full_name, NEW.title, NEW.password_hash, NEW.is_active, global)
  ON CONFLICT (id) DO UPDATE SET full_name = excluded.full_name, title = excluded.title,
    password_hash = excluded.password_hash, is_active = excluded.is_active, global_role = excluded.global_role;
  IF global IS NULL THEN
    INSERT INTO core.account_site (account_id, site_id, role_id) VALUES (NEW.id, '{site}', NEW.role)
    ON CONFLICT (account_id, site_id) DO UPDATE SET role_id = excluded.role_id;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER write INSTEAD OF INSERT OR UPDATE ON {site}.test_account
  FOR EACH ROW EXECUTE FUNCTION {site}.test_account_write();

CREATE FUNCTION {site}.test_role_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = core, pg_temp AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    INSERT INTO core.role (id, name, description, sort, full_access, home_key, base_role)
    VALUES (NEW.id, NEW.name, NEW.description, NEW.sort, coalesce(NEW.full_access, false), NEW.home_key, 'maintenance');
  ELSIF TG_OP = 'UPDATE' THEN
    UPDATE core.role SET name = NEW.name, sort = NEW.sort, full_access = NEW.full_access, home_key = NEW.home_key
    WHERE id = OLD.id;
  ELSE
    DELETE FROM core.role WHERE id = OLD.id;
    RETURN OLD;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER write INSTEAD OF INSERT OR UPDATE OR DELETE ON {site}.test_role
  FOR EACH ROW EXECUTE FUNCTION {site}.test_role_write();

CREATE FUNCTION {site}.test_role_access_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = core, pg_temp AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    INSERT INTO core.role_access (role_id, access_key) VALUES (NEW.role_id, NEW.access_key) ON CONFLICT DO NOTHING;
    RETURN NEW;
  END IF;
  DELETE FROM core.role_access WHERE role_id = OLD.role_id AND access_key = OLD.access_key;
  RETURN OLD;
END $$;
CREATE TRIGGER write INSTEAD OF INSERT OR DELETE ON {site}.test_role_access
  FOR EACH ROW EXECUTE FUNCTION {site}.test_role_access_write();

GRANT SELECT, INSERT, UPDATE, DELETE ON {site}.test_account, {site}.test_role, {site}.test_role_access TO fms_site_{site};
