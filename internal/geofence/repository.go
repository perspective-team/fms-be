package geofence

import (
	"context"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// list is loadGeofences (DB:repo/site-geo.ts:117): every geofence ordered by id, inactive ones too.
func list(ctx context.Context, db dbgen.DBTX) ([]dbgen.GeofenceAllRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).GeofenceAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("geofence: list: %w", err)
	}
	return rows, nil
}
