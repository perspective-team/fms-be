// Package shiftclose has the rules of a closed shift that the corrections of the control room and the trips from the units
// share (packages/db/src/repo/shift-close.ts).
package shiftclose

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// nearTrip: two trips of one unit this close are the same trip.
const nearTrip = 2 * time.Minute

// Key is one shift: the date YYYY-MM-DD and the code DS or NS.
type Key struct{ Date, Code string }

// Lock makes every writer of the data of one shift wait in line, so nothing slips in while the shift is closed. Call it in
// a transaction; the lock ends with it (two sites share the name, which only makes one wait for the other).
func Lock(ctx context.Context, tx dbgen.DBTX, k Key) error {
	if err := dbgen.New(tx).ShiftCloseLock(ctx, "shift_close:"+k.Date+":"+k.Code); err != nil {
		return fmt.Errorf("shiftclose: lock: %w", err)
	}
	return nil
}

// IsClosed is isShiftClosed.
func IsClosed(ctx context.Context, db dbgen.DBTX, k Key) (bool, error) {
	closed, err := dbgen.New(db).ShiftCloseExists(ctx, dbgen.ShiftCloseExistsParams{ShiftDate: k.Date, ShiftCode: k.Code})
	if err != nil {
		return false, fmt.Errorf("shiftclose: is closed: %w", err)
	}
	return closed, nil
}

// TripNear reports another trip of the unit within 2 minutes of at: almost certainly the same trip. addedOnly looks only at
// trips the control room added that still count.
func TripNear(ctx context.Context, db dbgen.DBTX, unitID string, at time.Time, addedOnly bool) (bool, error) {
	near, err := dbgen.New(db).ShiftCloseTripNear(ctx, dbgen.ShiftCloseTripNearParams{
		UnitID: unitID, FromAt: at.Add(-nearTrip), ToAt: at.Add(nearTrip), AddedOnly: addedOnly,
	})
	if err != nil {
		return false, fmt.Errorf("shiftclose: trip near: %w", err)
	}
	return near, nil
}
