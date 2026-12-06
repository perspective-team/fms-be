package breakdown

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Audit actions of the two manual edits (M:breakdowns/breakdowns.repository.ts:105, :121).
const (
	auditETA = "breakdown.eta"
	auditHM  = "breakdown.hm"
)

// BreakdownCategoryDTO is one `{ code, name, icon }` of the board's category list.
type BreakdownCategoryDTO struct {
	Code string  `json:"code"`
	Name string  `json:"name"`
	Icon *string `json:"icon"`
}

// categories is categories() (repository :155).
func categories(ctx context.Context, pool *pgxpool.Pool) ([]BreakdownCategoryDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(pool).BreakdownBoardCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("breakdown: categories: %w", err)
	}
	out := make([]BreakdownCategoryDTO, len(rows))
	for i, r := range rows {
		out[i] = BreakdownCategoryDTO(r)
	}
	return out, nil
}

// statusWrite is what setStatus (repository :84) writes, and what the caller read before.
type statusWrite struct {
	ID             int64
	Status         string
	At             time.Time
	AssignedTo     *string // nil leaves the mechanic as it is
	AcknowledgedBy string
	// Expect is the status and mechanic the caller read: a row that changed since is not written.
	ExpectStatus     string
	ExpectAssignedTo *string
}

// setStatus moves the stage and reports whether the row was written (false: somebody else changed it first).
func setStatus(ctx context.Context, pool *pgxpool.Pool, w statusWrite) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	by := w.AcknowledgedBy
	n, err := dbgen.New(pool).BreakdownBoardSetStatus(ctx, dbgen.BreakdownBoardSetStatusParams{
		Status: w.Status, At: w.At.Truncate(time.Millisecond), AcknowledgedBy: &by, AssignedTo: w.AssignedTo,
		ID: w.ID, ExpectStatus: w.ExpectStatus, ExpectAssignedTo: w.ExpectAssignedTo,
	})
	if err != nil {
		return false, fmt.Errorf("breakdown: set status %d: %w", w.ID, err)
	}
	return n > 0, nil
}

// etaAudit is the `data` of the breakdown.eta audit row: `{ from, to }`.
type etaAudit struct {
	From *jsjson.Time `json:"from"`
	To   jsjson.Time  `json:"to"`
}

// setReadyEta saves the ready estimate and writes the old and new value to audit_log, in one transaction (repository :105).
func setReadyEta(ctx context.Context, pool *pgxpool.Pool, id int64, eta time.Time, actor string, at time.Time) error {
	return inTx(ctx, pool, "set eta", id, func(q *dbgen.Queries) error {
		old, err := q.BreakdownBoardLockEta(ctx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		eta, at = eta.Truncate(time.Millisecond), at.Truncate(time.Millisecond)
		if err := q.BreakdownBoardSetEta(ctx, dbgen.BreakdownBoardSetEtaParams{Eta: eta, Actor: actor, At: at, ID: id}); err != nil {
			return err
		}
		return audit(ctx, q, auditETA, id, actor, at, etaAudit{From: timePtr(old), To: jsjson.Time(eta)})
	})
}

// hmPair is `{ hmAtReport, hmAtResolve }` of the breakdown.hm audit row.
type hmPair struct {
	HMAtReport  *jsjson.Num `json:"hmAtReport"`
	HMAtResolve *jsjson.Num `json:"hmAtResolve"`
}

// hmAudit is the `data` of the breakdown.hm audit row. From is null when the row is gone.
type hmAudit struct {
	From *hmPair `json:"from"`
	To   hmPair  `json:"to"`
}

// hmEdit is the new HM values of a manual edit. Resolve is only written when ResolveSet; otherwise the old value stays.
type hmEdit struct {
	Report     *float64
	ResolveSet bool
	Resolve    *float64
}

// setHmManual saves the new HM values, marks the source manual and writes the old and new values to audit_log, in one
// transaction (repository :121).
func setHmManual(ctx context.Context, pool *pgxpool.Pool, id int64, hm hmEdit, actor string, at time.Time) error {
	return inTx(ctx, pool, "set hm", id, func(q *dbgen.Queries) error {
		old, err := q.BreakdownBoardLockHm(ctx, id)
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		resolve := hm.Resolve
		if !hm.ResolveSet {
			resolve = old.HmAtResolve // nil when the row is gone, like `old?.hmAtResolve ?? null`
		}
		if err := q.BreakdownBoardSetHm(ctx, dbgen.BreakdownBoardSetHmParams{HmAtReport: hm.Report, HmAtResolve: resolve, ID: id}); err != nil {
			return err
		}
		data := hmAudit{To: hmPair{HMAtReport: numPtr(hm.Report), HMAtResolve: numPtr(resolve)}}
		if found {
			data.From = &hmPair{HMAtReport: numPtr(old.HmAtReport), HMAtResolve: numPtr(old.HmAtResolve)}
		}
		return audit(ctx, q, auditHM, id, actor, at.Truncate(time.Millisecond), data)
	})
}

func audit(ctx context.Context, q *dbgen.Queries, action string, id int64, actor string, at time.Time, data any) error {
	raw, err := jsjson.Marshal(data)
	if err != nil {
		return err
	}
	return q.BreakdownBoardAudit(ctx, dbgen.BreakdownBoardAuditParams{
		Ts: at, Actor: actor, Action: action, EntityID: strconv.FormatInt(id, 10), Data: raw,
	})
}

// inTx runs fn in one transaction (the old `db.begin`).
func inTx(ctx context.Context, pool *pgxpool.Pool, what string, id int64, fn func(q *dbgen.Queries) error) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("breakdown: begin %s %d: %w", what, id, err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }() // no-op after Commit
	if err := fn(dbgen.New(tx)); err != nil {
		return fmt.Errorf("breakdown: %s %d: %w", what, id, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("breakdown: commit %s %d: %w", what, id, err)
	}
	return nil
}

// setCategoryCode is repository :148.
func setCategoryCode(ctx context.Context, pool *pgxpool.Pool, id int64, code string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(pool).BreakdownBoardSetCategory(ctx, dbgen.BreakdownBoardSetCategoryParams{Code: code, ID: id}); err != nil {
		return fmt.Errorf("breakdown: set category %d: %w", id, err)
	}
	return nil
}

// alertIDFor is alertIdForBreakdown (repository :159): the newest alert of the breakdown, nil when it has none.
func alertIDFor(ctx context.Context, pool *pgxpool.Pool, id int64) (*int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ref := id
	alertID, err := dbgen.New(pool).BreakdownBoardAlertID(ctx, &ref)
	return idOrNil(alertID, err, "alert of")
}
