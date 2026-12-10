package alert

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// updateStatus runs the four branches of the old updateAlertStatus in one transaction: the guarded UPDATE (or the
// plain read for a note), then the activity row. No row (missing or already finished) writes nothing.
func updateStatus(ctx context.Context, pool *pgxpool.Pool, id int64, next Next, action, actor string, at time.Time, note *string) (*Lite, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("alert: begin status %d: %w", id, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // no-op after Commit

	at = at.Truncate(time.Millisecond)
	q := dbgen.New(tx)
	r, err := statusRow(ctx, q, id, next, actor, at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("alert: status %d: %w", id, err)
	}
	if err := q.AlertAPIActivity(ctx, dbgen.AlertAPIActivityParams{AlertID: id, Ts: at, Actor: actor, Action: action, Note: note}); err != nil {
		return nil, fmt.Errorf("alert: activity %d: %w", id, err)
	}
	l, err := toLite(r)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("alert: commit status %d: %w", id, err)
	}
	return &l, nil
}

func statusRow(ctx context.Context, q *dbgen.Queries, id int64, next Next, actor string, at time.Time) (row, error) {
	switch next {
	case NextAcknowledged:
		r, err := q.AlertAPIAcknowledge(ctx, dbgen.AlertAPIAcknowledgeParams{At: at, Actor: actor, ID: id})
		return row(r), err
	case NextInProgress:
		r, err := q.AlertAPIInProgress(ctx, dbgen.AlertAPIInProgressParams{At: at, Actor: actor, ID: id})
		return row(r), err
	case NextResolved, NextDismissed:
		r, err := q.AlertAPIFinish(ctx, dbgen.AlertAPIFinishParams{Status: string(next), At: at, Actor: actor, ID: id})
		return row(r), err
	default:
		r, err := q.AlertAPIRead(ctx, id)
		return row(r), err
	}
}
