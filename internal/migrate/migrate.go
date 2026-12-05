// Package migrate applies the embedded SQL migrations with dbmate, then River's job-queue migrations.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"time"

	"github.com/amacneil/dbmate/v2/pkg/dbmate"
	_ "github.com/amacneil/dbmate/v2/pkg/driver/postgres" // registers the postgres driver
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/perspective-team/fms-be/db"
)

const (
	migrationsDir = "migrations"
	// Seconds dbmate waits to connect when the URL has no connect_timeout of its own.
	defaultConnectTimeout = "10"
	// Advisory lock key serializing River migrations (ASCII "FMSRIVER"), distinct from dbmate's own lock.
	riverLockKey  = 0x464d535249564552
	unlockTimeout = 5 * time.Second
	// The advisory-lock connection plus one for River's own queries.
	riverMinConns = 2
)

// withConnectTimeout parses databaseURL and adds a default connect_timeout when it has none.
func withConnectTimeout(databaseURL string) (*url.URL, error) {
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
	return u, nil
}

func open(databaseURL string, out io.Writer) (*dbmate.DB, error) {
	u, err := withConnectTimeout(databaseURL)
	if err != nil {
		return nil, err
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

// Up applies every pending migration: dbmate first, then River's own tables in the public schema.
// The database must already exist. Running it again is a no-op.
// ctx cancels the wait, not the statements already sent to the server.
func Up(ctx context.Context, databaseURL string) error {
	m, err := open(databaseURL, io.Discard)
	if err != nil {
		return err
	}
	err = await(ctx, func() error {
		if err := m.Migrate(); err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return riverUp(ctx, databaseURL)
}

// riverUp applies River's migrations. River migrates itself (versioned in river_migration), so no SQL lives in db/migrations.
func riverUp(ctx context.Context, databaseURL string) error {
	u, err := withConnectTimeout(databaseURL)
	if err != nil {
		return err
	}
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return errors.New("migrate river: DATABASE_URL is not a valid connection string") // the cause can repeat the password
	}
	// The lock below holds one connection for the whole run and River needs another, so pool_max_conns=1 would deadlock.
	cfg.MaxConns = max(cfg.MaxConns, riverMinConns)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("migrate river: %w", err)
	}
	defer pool.Close()

	// River's migrations are not safe to run concurrently, so serialize them with a session advisory lock.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("migrate river: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", riverLockKey); err != nil {
		return fmt.Errorf("migrate river: lock: %w", err)
	}
	defer func() {
		// Unlock even when ctx ended, otherwise the lock stays held until the connection closes.
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", riverLockKey)
	}()

	rm, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Logger: slog.Default()})
	if err != nil {
		return fmt.Errorf("migrate river: %w", err)
	}
	if _, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("migrate river: %w", err)
	}
	return nil
}

// Status reports dbmate migrations only; River tracks its own versions in river_migration.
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
