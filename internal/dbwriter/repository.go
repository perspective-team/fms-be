package dbwriter

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Job is one queued database write. It runs inside a transaction (db is that pgx.Tx, so a job can
// type-assert to pgx.Tx for savepoints) with a server-side statement_timeout below the client timeout,
// so a job that is too slow is aborted and rolled back by the server, never committed after the client
// gave up. All statements of a job commit or roll back together; a failed statement aborts the rest.
//
// A job must be idempotent (unique keys, ON CONFLICT): after a real connection loss during COMMIT the
// outcome is unknown and the job is retried, exactly like the old worker.
//
// Publishes (and other side effects that must follow committed data) inside a job go through Defer(ctx, ...).
type Job func(ctx context.Context, db dbgen.DBTX) error

// DB is what the writer runs statements on (a pool or a transaction).
type DB = dbgen.DBTX

func insertTelemetry(ctx context.Context, db DB, rows json.RawMessage) error {
	return dbgen.New(db).InsertTelemetryBatch(ctx, rows)
}

func upsertFuelHourly(ctx context.Context, db DB, rows json.RawMessage) error {
	return dbgen.New(db).UpsertFuelHourlyBatch(ctx, rows)
}

// inTx runs fn in a transaction whose statements the server aborts after stmtTimeout (SQLSTATE 57014).
func inTx(ctx context.Context, pool *pgxpool.Pool, stmtTimeout time.Duration, fn func(DB) error) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, strconv.FormatInt(stmtTimeout.Milliseconds(), 10)); err != nil {
			return fmt.Errorf("set statement_timeout: %w", err)
		}
		return fn(tx)
	})
	if err != nil {
		return fmt.Errorf("transaction: %w", err)
	}
	return nil
}
