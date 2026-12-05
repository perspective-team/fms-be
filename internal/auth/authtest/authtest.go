// Package authtest gives endpoint tests a tablet session on a migrated database.
package authtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Tablet inserts a unit, an operator and one open operator_session (rows that already exist are kept), and returns a
// Store with a valid tablet token for that session. The tablet:seen key the middleware writes is removed at cleanup.
func Tablet(t *testing.T, pool *pgxpool.Pool, rdb redis.Cmdable) (store *auth.Store, token string) {
	t.Helper()
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i') ON CONFLICT DO NOTHING`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M-DT', 'dump_truck') ON CONFLICT DO NOTHING`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus', 'A', 'operator') ON CONFLICT DO NOTHING`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var sid int64
	if err := pool.QueryRow(ctx, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
		VALUES ('DT-101', 'OPR-1001', '2026-12-05', 'DS', now()) RETURNING id`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	store = auth.NewStore(pool, rdb, config.Config{})
	token, err := store.IssueTablet(ctx, "DT-101", "OPR-1001", sid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeyTabletSeen(sid)) })
	return store, token
}
