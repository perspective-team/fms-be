// Package migrate applies the embedded SQL migrations with dbmate.
package migrate

import (
	"context"
	"fmt"
	"io"
	"net/url"

	"github.com/amacneil/dbmate/v2/pkg/dbmate"
	_ "github.com/amacneil/dbmate/v2/pkg/driver/postgres" // registers the postgres driver

	"github.com/perspective-team/fms-be/db"
)

const migrationsDir = "migrations"

func open(databaseURL string, out io.Writer) (*dbmate.DB, error) {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("migrate: parse database url: %w", err)
	}
	m := dbmate.New(u)
	m.FS = db.FS
	m.MigrationsDir = []string{migrationsDir}
	m.AutoDumpSchema = false // schema dump needs pg_dump, which is not in the image
	m.UseMigrationLock = true
	m.Log = out
	return m, nil
}

// Up applies every pending migration. The database must already exist. Running it again is a no-op.
// dbmate has no context support, so ctx is only checked before the run starts.
func Up(ctx context.Context, databaseURL string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	m, err := open(databaseURL, io.Discard)
	if err != nil {
		return err
	}
	if err := m.Migrate(); err != nil {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// Status writes one line per migration (applied or pending) to out and returns the pending count.
func Status(ctx context.Context, databaseURL string, out io.Writer) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("migrate: %w", err)
	}
	m, err := open(databaseURL, out)
	if err != nil {
		return 0, err
	}
	pending, err := m.Status(false)
	if err != nil {
		return 0, fmt.Errorf("migrate status: %w", err)
	}
	return pending, nil
}
