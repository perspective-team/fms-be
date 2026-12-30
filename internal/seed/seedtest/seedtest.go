// Package seedtest gives tests the accounts of a freshly added site next to seed.Load. Only _test.go files import it.
package seedtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/seed"
)

// Accounts creates the demo accounts on the site of pool and switches the quick login on, so they can log in.
func Accounts(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	core := migratetest.Core(t, pool)
	if _, _, err := seed.Accounts(ctx, core, migratetest.Site, func(string) string { return "" }); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}
	if _, err := core.Exec(ctx, `UPDATE app_setting SET quick_login_enabled = true`); err != nil {
		t.Fatal(err)
	}
}
