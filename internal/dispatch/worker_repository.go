package dispatch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// SQL of the Assign kinds on the worker side (next_dump, next_load, dump_now, load_now; old 09a6923). A separate file
// from repository.go, which the api side of dispatch also edits.

// waitingOrders are, per unit, the newest accepted next_dump/next_load/dump_now that has not taken effect yet.
func waitingOrders(ctx context.Context, db dbgen.DBTX) ([]orderRow, error) {
	rows, err := dbgen.New(db).DispatchWaitingOrders(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: waiting orders: %w", err)
	}
	out := make([]orderRow, len(rows))
	for i, r := range rows {
		out[i] = orderRow(r)
	}
	return out, nil
}

// completeInProgress completes an order only while it is still in progress (a cancel that came first wins); nil when
// it was cancelled or replaced.
func completeInProgress(ctx context.Context, db dbgen.DBTX, orderID int64, at time.Time) (*orderRow, error) {
	r, err := dbgen.New(db).DispatchCompleteInProgress(ctx, dbgen.DispatchCompleteInProgressParams{At: at, ID: orderID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // already cancelled or replaced (old empty RETURNING)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: complete order %d: %w", orderID, err)
	}
	o := orderRow(r)
	return &o, nil
}

// setDumpOverride sets the truck's own dump area on its open fleet assignment (nil = back to the fleet's).
func setDumpOverride(ctx context.Context, db dbgen.DBTX, unitID string, geofenceID *string) error {
	err := dbgen.New(db).DispatchSetDumpOverride(ctx, dbgen.DispatchSetDumpOverrideParams{DumpGeofenceID: geofenceID, UnitID: unitID})
	if err != nil {
		return fmt.Errorf("dispatch: dump area of %s: %w", unitID, err)
	}
	return nil
}

// clearDumpOverride clears the truck's own dump area only while it is still geofenceID (a later one is kept).
func clearDumpOverride(ctx context.Context, db dbgen.DBTX, unitID, geofenceID string) error {
	err := dbgen.New(db).DispatchClearDumpOverride(ctx, dbgen.DispatchClearDumpOverrideParams{UnitID: unitID, DumpGeofenceID: &geofenceID})
	if err != nil {
		return fmt.Errorf("dispatch: clear dump area of %s: %w", unitID, err)
	}
	return nil
}
