// Package statelog writes the unit status log (unit_state_log) like the old worker's `transition`
// (apps/worker/src/processor.ts:333-376) and reads back the intervals still open at start (:222).
package statelog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/shift"
)

// queryTimeout bounds one Switch (two statements in one transaction) or one OpenLogs read.
const queryTimeout = 10 * time.Second

// Entry is one new interval: every column the old INSERT writes (processor.ts:370) plus HadOpen.
type Entry struct {
	UnitID string
	// StartedAt is the old `at`; it also closes the previous interval. Truncated to the millisecond (JS Date).
	StartedAt  time.Time
	Status     mining.UnitStatus
	Activity   *string
	ReasonCode *string
	Source     string
	OperatorID *string
	ShiftDate  string
	ShiftCode  shift.Code
	// HadOpen is the old `hadOpen` (the unit's in-memory `hasOpenLog` before this transition): only then
	// the open interval is closed first (processor.ts:365).
	HadOpen bool
}

// OpenLog is an interval without `ended_at` (old OpenLog row, processor.ts:224).
type OpenLog struct {
	UnitID     string
	Status     mining.UnitStatus
	ReasonCode *string
	Activity   *string
	StartedAt  time.Time
	ShiftDate  string
	ShiftCode  shift.Code
	Source     string
}

// beginner is what a pool, a connection and a transaction (as a savepoint) all have.
type beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Switch closes the open interval of the unit (only one that started before StartedAt, so a replay or a clock that
// went back never closes a later one) and opens the new one, in one transaction. An interval at the same
// second is overwritten, not duplicated (crash replay). db must be a pool, connection or transaction.
func Switch(ctx context.Context, db dbgen.DBTX, e Entry) error {
	b, ok := db.(beginner)
	if !ok {
		return errors.New("statelog: Switch needs a pool, connection or transaction that can Begin")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	tx, err := b.Begin(ctx)
	if err != nil {
		return fmt.Errorf("statelog: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // no-op after Commit
	q := dbgen.New(tx)
	at := e.StartedAt.Truncate(time.Millisecond)
	if e.HadOpen {
		if err := q.CloseOpenStateLog(ctx, dbgen.CloseOpenStateLogParams{At: at, UnitID: e.UnitID}); err != nil {
			return fmt.Errorf("statelog: close open interval of %s: %w", e.UnitID, err)
		}
	}
	err = q.UpsertStateLog(ctx, dbgen.UpsertStateLogParams{
		UnitID:     e.UnitID,
		Status:     string(e.Status),
		Activity:   e.Activity,
		ReasonCode: e.ReasonCode,
		StartedAt:  at,
		Source:     e.Source,
		OperatorID: e.OperatorID,
		ShiftDate:  pgnum.Date(e.ShiftDate),
		ShiftCode:  string(e.ShiftCode),
	})
	if err != nil {
		return fmt.Errorf("statelog: open interval of %s: %w", e.UnitID, err)
	}
	return tx.Commit(ctx)
}

// OpenLogs lists the intervals that are still open, one per unit at most (unique index unit_state_log_one_open).
// The order is not defined, like the old query.
func OpenLogs(ctx context.Context, db dbgen.DBTX) ([]OpenLog, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OpenStateLogs(ctx)
	if err != nil {
		return nil, fmt.Errorf("statelog: open intervals: %w", err)
	}
	out := make([]OpenLog, len(rows))
	for i, r := range rows {
		out[i] = OpenLog{
			UnitID:     r.UnitID,
			Status:     mining.UnitStatus(r.Status),
			ReasonCode: r.ReasonCode,
			Activity:   r.Activity,
			StartedAt:  r.StartedAt,
			ShiftDate:  string(r.ShiftDate),
			ShiftCode:  shift.Code(r.ShiftCode),
			Source:     r.Source,
		}
	}
	return out, nil
}
