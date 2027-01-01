package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/db"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/site"
)

// ErrLegacyDatabase means DATABASE_URL points at a database from before the multi-site layout.
var ErrLegacyDatabase = errors.New("DATABASE_URL menunjuk ke database lama (satu site di schema public). Isi dengan nama lain, contoh fms_app")

// Passwords gives the password of a database account (fms_core, fms_site_<id>). nil keeps the accounts without a new
// password and works through the superuser connection switched to the account (tests: the accounts belong to the whole
// server, so a test must not change the password another database relies on).
type Passwords func(account string) (string, error)

type runner struct {
	base string // DATABASE_URL, a superuser
	pw   Passwords
	conn *pgx.Conn
}

// Up migrates schema core, then every site registered in core.site, then River's tables in public. It never adds a site.
// databaseURL is a superuser on a database that exists. Running it again is a no-op.
// ctx cancels the wait, not the statements already sent to the server.
func Up(ctx context.Context, databaseURL string, pw Passwords) error {
	err := withRunner(ctx, databaseURL, pw, func(r runner) error {
		if err := r.core(ctx); err != nil {
			return err
		}
		ids, err := r.sites(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := r.site(ctx, id); err != nil {
				return fmt.Errorf("site %s: %w", id, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return riverUp(ctx, databaseURL)
}

// AddSite creates the schema and account of a site, migrates and links it, and registers it last with the lowest free
// Redis number: a site that fails halfway is not registered, and adding it again continues. Safe to repeat.
func AddSite(ctx context.Context, databaseURL, id, name string, pw Passwords) error {
	if !site.ValidID(id) {
		return fmt.Errorf("id site tidak boleh dipakai: %q (huruf kecil dan angka, 2 sampai 16, bukan nama halaman)", id)
	}
	return withRunner(ctx, databaseURL, pw, func(r runner) error {
		if err := r.core(ctx); err != nil {
			return err
		}
		if err := r.site(ctx, id); err != nil {
			return fmt.Errorf("site %s: %w", id, err)
		}
		// site-register.sql of the old repo; a 16th site has no number left and fails on NOT NULL
		_, err := r.conn.Exec(ctx, `INSERT INTO core.site (id, name, redis_db, sort)
			SELECT $1, $2, (SELECT min(g) FROM generate_series(1, 15) g WHERE g NOT IN (SELECT redis_db FROM core.site)),
			       (SELECT count(*) FROM core.site)
			ON CONFLICT (id) DO NOTHING`, id, name)
		if err != nil {
			return fmt.Errorf("daftarkan site %s: %w", id, err)
		}
		return nil
	})
}

func withRunner(ctx context.Context, databaseURL string, pw Passwords, f func(runner) error) error {
	u, err := withConnectTimeout(databaseURL)
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("migrate: %w", ctx.Err())
		}
		return fmt.Errorf("migrate: %w", err) // pgx hides the password in its connect errors
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }() // also ends the lock
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(runLockKey)); err != nil {
		return fmt.Errorf("migrate: lock: %w", err)
	}
	return f(runner{base: databaseURL, pw: pw, conn: conn})
}

func (r runner) core(ctx context.Context) error {
	var legacy bool
	if err := r.conn.QueryRow(ctx, "SELECT to_regclass('public.app_user') IS NOT NULL").Scan(&legacy); err != nil {
		return fmt.Errorf("migrate core: %w", err)
	}
	if legacy {
		return ErrLegacyDatabase
	}
	// the extensions need a superuser, and the site migrations run as the site account
	for _, sql := range []string{
		"CREATE EXTENSION IF NOT EXISTS timescaledb SCHEMA public",
		"CREATE EXTENSION IF NOT EXISTS postgis SCHEMA public",
		"CREATE SCHEMA IF NOT EXISTS core",
	} {
		if _, err := r.conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("migrate core: %w", err)
		}
	}
	if err := r.account(ctx, database.CoreAccount, "core"); err != nil {
		return err
	}
	u, err := database.CoreAdminURL(r.base)
	if err != nil {
		return err
	}
	return up(ctx, u, coreDir)
}

func (r runner) site(ctx context.Context, id string) error {
	account := database.SiteAccount(id)
	if err := r.account(ctx, account, id); err != nil {
		return err
	}
	create := "CREATE SCHEMA IF NOT EXISTS " + pgx.Identifier{id}.Sanitize() + " AUTHORIZATION " + pgx.Identifier{account}.Sanitize()
	if _, err := r.conn.Exec(ctx, create); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	u, err := r.siteURL(id)
	if err != nil {
		return err
	}
	if err := up(ctx, u, siteDir); err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('fms.site', $1, true)", id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, db.SiteLink)
		return err
	})
	if err != nil {
		return fmt.Errorf("hubungkan ke core: %w", err)
	}
	return nil
}

func (r runner) siteURL(id string) (string, error) {
	account := database.SiteAccount(id)
	if r.pw == nil {
		return database.AsRole(r.base, account, id)
	}
	pw, err := r.pw(account)
	if err != nil {
		return "", err
	}
	return database.SiteURL(r.base, id, pw)
}

// account creates the database account when it is missing and gives it the password of the settings, and its schema as
// the default search path: the old simulator and psql connect with the account name only.
func (r runner) account(ctx context.Context, name, schema string) error {
	ident := pgx.Identifier{name}.Sanitize()
	// accounts belong to the server, not to one database: another run may create the same one right now
	_, err := r.conn.Exec(ctx, "DO $$ BEGIN CREATE ROLE "+ident+" LOGIN; EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; END $$")
	if err != nil {
		return fmt.Errorf("akun database %s: %w", name, err)
	}
	if r.pw == nil {
		return nil
	}
	pw, err := r.pw(name)
	if err != nil {
		return err
	}
	var alter string
	if err := r.conn.QueryRow(ctx, "SELECT format('ALTER ROLE %I PASSWORD %L; ALTER ROLE %1$I SET search_path = %3$I, public', $1::text, $2::text, $3::text)", name, pw, schema).Scan(&alter); err != nil {
		return fmt.Errorf("akun database %s: %w", name, err)
	}
	if _, err := r.conn.Exec(ctx, alter); err != nil {
		return fmt.Errorf("password akun database %s: %w", name, err)
	}
	return nil
}

func (r runner) sites(ctx context.Context) ([]string, error) {
	rows, err := r.conn.Query(ctx, "SELECT id FROM core.site ORDER BY sort, id")
	if err != nil {
		return nil, fmt.Errorf("daftar site: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("daftar site: %w", err)
	}
	return ids, nil
}

// up applies the pending files of one folder; ctx ends the wait, not the running statement.
func up(ctx context.Context, databaseURL, dir string) error {
	m, err := open(databaseURL, dir, io.Discard)
	if err != nil {
		return err
	}
	return await(ctx, func() error {
		if err := m.Migrate(); err != nil {
			return fmt.Errorf("migrate up %s: %w", dir, err)
		}
		return nil
	})
}

// Status writes one line per migration (applied or pending) of core and every registered site to out and returns the
// pending count. River tracks its own versions in river_migration and is not listed.
func Status(ctx context.Context, databaseURL string, pw Passwords, out io.Writer) (int, error) {
	pending := 0
	err := withRunner(ctx, databaseURL, pw, func(r runner) error {
		u, err := database.CoreAdminURL(r.base)
		if err != nil {
			return err
		}
		if pending, err = status(ctx, u, coreDir, "core", out); err != nil {
			return err
		}
		var ready bool
		if err := r.conn.QueryRow(ctx, "SELECT to_regclass('core.site') IS NOT NULL").Scan(&ready); err != nil || !ready {
			return err
		}
		ids, err := r.sites(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if u, err = r.siteURL(id); err != nil {
				return err
			}
			n, err := status(ctx, u, siteDir, "site "+id, out)
			if err != nil {
				return err
			}
			pending += n
		}
		return nil
	})
	return pending, err
}

func status(ctx context.Context, databaseURL, dir, title string, out io.Writer) (int, error) {
	_, _ = fmt.Fprintln(out, "== "+title)
	m, err := open(databaseURL, dir, out)
	if err != nil {
		return 0, err
	}
	var pending int
	err = await(ctx, func() error {
		n, err := m.Status(false)
		if err != nil {
			return fmt.Errorf("migrate status %s: %w", title, err)
		}
		pending = n
		return nil
	})
	return pending, err
}
