// Package migrate applies the embedded SQL migrations with dbmate.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"

	"github.com/amacneil/dbmate/v2/pkg/dbmate"
	_ "github.com/amacneil/dbmate/v2/pkg/driver/postgres" // registers the postgres driver

	"github.com/perspective-team/fms-be/db"
)

const (
	migrationsDir = "migrations"
	// Seconds dbmate waits to connect when the URL has no connect_timeout of its own.
	defaultConnectTimeout = "10"
)

func open(databaseURL string, out io.Writer) (*dbmate.DB, error) {
	u, err := url.Parse(databaseURL)
	if err != nil {
		// url.Error repeats the whole URL, password included, so the cause is dropped on purpose.
		return nil, errors.New("DATABASE_URL is not a valid URL")
	}
	q := u.Query()
	if !q.Has("connect_timeout") {
		q.Set("connect_timeout", defaultConnectTimeout)
		u.RawQuery = q.Encode()
	}
	m := dbmate.New(u)
	m.FS = db.FS
	m.MigrationsDir = []string{migrationsDir}
	m.AutoDumpSchema = false // schema dump needs pg_dump, which is not in the image
	m.UseMigrationLock = true
	m.Log = out
	return m, nil
}

// await runs f and returns early when ctx ends, because dbmate itself ignores contexts.
// shortcut: f keeps running in the background after an early return, fine for the short-lived fmsctl, revisit if the api ever migrates.
func await(ctx context.Context, f func() error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("migrate: %w", ctx.Err())
	}
}

// Up applies every pending migration. The database must already exist. Running it again is a no-op.
// ctx cancels the wait, not the statements already sent to the server.
func Up(ctx context.Context, databaseURL string) error {
	m, err := open(databaseURL, io.Discard)
	if err != nil {
		return err
	}
	return await(ctx, func() error {
		if err := m.Migrate(); err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
		return nil
	})
}

// Status writes one line per migration (applied or pending) to out and returns the pending count.
func Status(ctx context.Context, databaseURL string, out io.Writer) (int, error) {
	m, err := open(databaseURL, out)
	if err != nil {
		return 0, err
	}
	var pending int
	err = await(ctx, func() error {
		n, err := m.Status(false)
		if err != nil {
			return fmt.Errorf("migrate status: %w", err)
		}
		pending = n
		return nil
	})
	if err != nil {
		return 0, err
	}
	return pending, nil
}
