package worker

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

// Every site has its own worker on the one database: the lock keeps out a second worker of the same site only.
func TestLockPerSite(t *testing.T) {
	bka := migratetest.Migrated(t)
	wbn := migratetest.AddSite(t, bka, "wbn")
	lock := func(url string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, release, err := AcquireLock(ctx, url, 100*time.Millisecond, slog.New(slog.DiscardHandler))
		if err == nil {
			t.Cleanup(release)
		}
		return err
	}
	for _, pool := range []string{bka.Config().ConnString(), wbn.Config().ConnString()} {
		if err := lock(pool); err != nil {
			t.Fatalf("first worker of a site: %v", err)
		}
	}
	if err := lock(wbn.Config().ConnString()); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second worker of one site: %v, want it to wait", err)
	}
}
