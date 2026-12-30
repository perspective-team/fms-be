package site

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Row is one row of core.site.
type Row struct {
	ID       string
	Name     string
	RedisDB  int
	Sort     int
	IsActive bool
}

// All lists every site, the inactive ones too, in menu order. core is a pool that may read core.site.
func All(ctx context.Context, core *pgxpool.Pool) ([]Row, error) {
	rows, err := dbgen.New(core).SiteAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("daftar site: %w", err)
	}
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = Row{ID: r.ID, Name: r.Name, RedisDB: int(r.RedisDb), Sort: int(r.Sort), IsActive: r.IsActive}
	}
	return out, nil
}

const pgUndefinedTable = "42P01"

// CheckSelf stops a process whose FMS_SITE and FMS_REDIS_DB do not belong together, before its first Redis call: two
// workers in one consumer group would silently take each other's telemetry. pool is the account of the site.
func CheckSelf(ctx context.Context, pool *pgxpool.Pool, id string, redisDB int) error {
	own, err := dbgen.New(pool).SiteSelf(ctx)
	var pg *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pg) && pg.Code == pgUndefinedTable) {
		return fmt.Errorf("nomor Redis site %s tidak ada di database (belum dimigrasi atau belum terdaftar). Jalankan make migrate", id)
	}
	if err != nil {
		return fmt.Errorf("baca site_self: %w", err)
	}
	if int(own.RedisDb) != redisDB {
		return fmt.Errorf("FMS_REDIS_DB=%d salah: nomor Redis site %s di database %d", redisDB, id, own.RedisDb)
	}
	return nil
}
