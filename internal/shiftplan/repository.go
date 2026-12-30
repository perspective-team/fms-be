package shiftplan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/shift"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// VersionRow is one shift_schedule row with the names of the people who saved and cancelled it (old VersionDbRow).
// EffectiveFrom is nil for the first version: `-infinity` in the table, `null` on the wire (the old SQL turned it into
// NULL, so the old endpoint sent null).
type VersionRow struct {
	ID              int32
	EffectiveFrom   *time.Time
	TransitionStart *time.Time
	DSStart         string
	NSStart         string
	DSIshomaStart   string
	NSIshomaStart   string
	CreatedAt       time.Time
	CreatedByName   *string
	CancelledAt     *time.Time
	CancelledByName *string
}

// lock is lockSchedule: one save or cancel at a time, until the transaction ends.
func lock(ctx context.Context, db dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).ShiftPlanLock(ctx); err != nil {
		return fmt.Errorf("shiftplan: lock: %w", err)
	}
	return nil
}

// listVersions is listVersions: every version, cancelled ones too, newest first.
func listVersions(ctx context.Context, db dbgen.DBTX) ([]VersionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).ShiftPlanList(ctx)
	if err != nil {
		return nil, fmt.Errorf("shiftplan: list: %w", err)
	}
	out := make([]VersionRow, len(rows))
	for i, r := range rows {
		out[i] = VersionRow{
			ID: r.ID, TransitionStart: r.TransitionStart, DSStart: r.DsStart, NSStart: r.NsStart,
			DSIshomaStart: r.DsIshomaStart, NSIshomaStart: r.NsIshomaStart, CreatedAt: r.CreatedAt,
			CreatedByName: r.CreatedByName, CancelledAt: r.CancelledAt, CancelledByName: r.CancelledByName,
		}
		if t, ok := r.EffectiveFrom.(time.Time); ok { // nil: -infinity
			out[i].EffectiveFrom = &t
		}
	}
	return out, nil
}

// insertVersion is insertVersion: the id of the new row. A plan always has a transition start.
func insertVersion(ctx context.Context, db dbgen.DBTX, v shift.Version, actor string, at time.Time) (int32, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if v.TransitionStart == nil {
		return 0, errors.New("shiftplan: insert: version without transition start")
	}
	id, err := dbgen.New(db).ShiftPlanInsert(ctx, dbgen.ShiftPlanInsertParams{
		EffectiveFrom: v.EffectiveFrom, TransitionStart: *v.TransitionStart, DsStart: v.DSStart, NsStart: v.NSStart,
		DsIshomaStart: v.DSIshomaStart, NsIshomaStart: v.NSIshomaStart, Actor: actor, At: at,
	})
	if err != nil {
		return 0, fmt.Errorf("shiftplan: insert: %w", err)
	}
	return id, nil
}

// cancelPending is cancelPending: the id of the cancelled change, ok false when none was scheduled.
func cancelPending(ctx context.Context, db dbgen.DBTX, now time.Time, actor string) (id int32, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err = dbgen.New(db).ShiftPlanCancelPending(ctx, dbgen.ShiftPlanCancelPendingParams{Now: now, Actor: actor})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("shiftplan: cancel: %w", err)
	}
	return id, true, nil
}

// audit is audit: one audit_log row about the shift_schedule row `entityID`.
func audit(ctx context.Context, db dbgen.DBTX, actor, action string, entityID int32, data json.RawMessage) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).ShiftPlanAudit(ctx, dbgen.ShiftPlanAuditParams{
		Actor: actor, Action: action, EntityID: fmt.Sprint(entityID), Data: data,
	})
	if err != nil {
		return fmt.Errorf("shiftplan: audit: %w", err)
	}
	return nil
}

// hasHaulGroups is hasHaulGroups (M:reports/reports.service.ts): a unit or a fleet belongs to a haul group.
func hasHaulGroups(ctx context.Context, db dbgen.DBTX) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return dbgen.New(db).ShiftHasHaulGroups(ctx)
}
