package breakdown

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one call (a single statement).
const queryTimeout = 10 * time.Second

// Insert writes a breakdown and returns its id, or nil when the unit already has an open one (unique index
// breakdown_one_open: ON CONFLICT DO NOTHING, so a losing concurrent request is not an error).
func Insert(ctx context.Context, db dbgen.DBTX, b New) (*int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).InsertBreakdown(ctx, dbgen.InsertBreakdownParams{
		UnitID: b.UnitID, OperatorID: b.OperatorID, CategoryCode: b.CategoryCode, Description: b.Description,
		Source: b.Source, LocationLabel: b.LocationLabel, Lon: b.Lon, Lat: b.Lat,
		ReportedAt: b.ReportedAt.Truncate(time.Millisecond), HmAtReport: b.HM,
	})
	return idOrNil(id, err, "insert")
}

// LatestOpenID is the id of the unit's open breakdown (newest by reported_at), or nil when there is none.
func LatestOpenID(ctx context.Context, db dbgen.DBTX, unitID string) (*int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).LatestOpenBreakdownID(ctx, unitID)
	return idOrNil(id, err, "latest open")
}

// Resolve closes the breakdown at `at`. Acknowledged and mechanic-arrived times that are still empty get `at`; a
// breakdown that is already resolved is left as it is.
func Resolve(ctx context.Context, db dbgen.DBTX, id int64, at time.Time, engine Engine) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).ResolveBreakdown(ctx, dbgen.ResolveBreakdownParams{
		At: at.Truncate(time.Millisecond), Hm: engine.HM, EngineSeconds: engine.EngineSeconds, ID: id,
	})
	if err != nil {
		return fmt.Errorf("breakdown: resolve %d: %w", id, err)
	}
	return nil
}

// idOrNil turns "no row" into nil; any other error aborts (a failed statement also aborts the dbwriter transaction).
func idOrNil(id int64, err error, what string) (*int64, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("breakdown: %s: %w", what, err)
	}
	return &id, nil
}
