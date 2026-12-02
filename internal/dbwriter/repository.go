package dbwriter

import (
	"context"
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Job is one queued database write. It gets the pool as dbgen.DBTX.
type Job func(ctx context.Context, db dbgen.DBTX) error

// DB is what the writer runs batches on (a *pgxpool.Pool).
type DB = dbgen.DBTX

func insertTelemetry(ctx context.Context, db DB, rows json.RawMessage) error {
	return dbgen.New(db).InsertTelemetryBatch(ctx, rows)
}

func upsertFuelHourly(ctx context.Context, db DB, rows json.RawMessage) error {
	return dbgen.New(db).UpsertFuelHourlyBatch(ctx, rows)
}
