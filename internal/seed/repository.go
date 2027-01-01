package seed

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Profile is the site profile stored in the database (site_setting site_profile), "" when there is none.
func Profile(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	p, err := dbgen.New(pool).SiteProfile(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return p, err
}

// CheckSite refuses the data of another site when FMS_SITE says which site this process is for (seed/run.ts): a load replaces
// everything of that site.
func CheckSite(profile, site string) error {
	if site == "" || profile == "" || profile == site {
		return nil
	}
	return fmt.Errorf("profil %s diminta, tapi FMS_SITE di .env berisi %s. Kosongkan FMS_SITE atau samakan dengan SITE", profile, site)
}

// HasData reports whether the database already holds site data (any unit row).
func HasData(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	return dbgen.New(pool).HasUnits(ctx)
}

func accountExists(ctx context.Context, core *pgxpool.Pool, id string) (bool, error) {
	return dbgen.New(core).SeedAccountExists(ctx, id)
}

// insertAccount returns the number of accounts created, 0 when the username is taken.
func insertAccount(ctx context.Context, core *pgxpool.Pool, siteID string, u seedUser, hash string, demo bool) (int64, error) {
	q := dbgen.New(core)
	p := dbgen.SeedInsertAccountParams{ID: u.Username, FullName: u.Name, Title: u.Title, PasswordHash: hash, IsDemo: demo}
	if access.GlobalRole(u.Role) {
		p.GlobalRole = &u.Role
	}
	n, err := q.SeedInsertAccount(ctx, p)
	if err != nil {
		return 0, fmt.Errorf("akun %s: %w", u.Username, err)
	}
	if err := q.SeedGrantDemo(ctx, dbgen.SeedGrantDemoParams{SiteID: siteID, RoleID: u.Role, AccountID: u.Username}); err != nil {
		return n, fmt.Errorf("akses akun %s: %w", u.Username, err)
	}
	return n, nil
}

// addGPS adds the units of SEED_GPS_UNITS and, on a GPS-only site, closes the demo fleets and raises the offline limit.
func addGPS(ctx context.Context, tx pgx.Tx, o Options) error {
	q := dbgen.New(tx)
	for _, u := range o.GPSUnits {
		if err := q.SeedInsertGPSUnit(ctx, dbgen.SeedInsertGPSUnitParams{ID: u.ID, ModelID: u.ModelID, Class: u.Class, Imei: u.IMEI}); err != nil {
			return fmt.Errorf("unit GPS %s: %w", u.ID, err)
		}
	}
	if !o.GPSOnly {
		return nil
	}
	if err := q.SeedCloseFleets(ctx); err != nil {
		return fmt.Errorf("nonaktifkan fleet: %w", err)
	}
	if err := q.SeedClearLastMessages(ctx); err != nil {
		return fmt.Errorf("kosongkan waktu pesan terakhir: %w", err)
	}
	// McEasy sends about once a minute: with the default of 60 s the units would go offline and back all the time
	if err := q.SeedSaveRules(ctx, []byte(`{"offline": {"timeout_s": 180}}`)); err != nil {
		return fmt.Errorf("batas offline: %w", err)
	}
	return nil
}
