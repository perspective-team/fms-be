package seed

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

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

// HasData reports whether the database already holds site data (any unit row).
func HasData(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	return dbgen.New(pool).HasUnits(ctx)
}

func upsertDeveloper(ctx context.Context, pool *pgxpool.Pool, hash string) error {
	return dbgen.New(pool).UpsertDeveloper(ctx, hash)
}
