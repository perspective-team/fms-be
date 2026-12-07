package unit

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Rows of the history queries.
type (
	// StateIsland is one merged run of the same status and reason in the window.
	StateIsland = dbgen.UnitStateIslandsRow
	// TotalRow is the seconds and the number of spans of one status.
	TotalRow = dbgen.UnitStateTotalsRow
	// BreakdownRow is one breakdown that was open in the window.
	BreakdownRow = dbgen.UnitBreakdownHistoryRow
	// RitaseDayRow is the valid ritase of one calendar day of the site.
	RitaseDayRow = dbgen.UnitRitasePerDayRow
	// OperatorWindowRow is one operator who logged in on the unit in the window.
	OperatorWindowRow = dbgen.UnitOperatorsInWindowRow
)

// StateIslands is stateIslands: the status log in [from, to) cut to the window, consecutive rows of the same status and
// reason that touch merged into one run (gaps and islands). The operator is the one recorded at the start of the run.
func (r *Repository) StateIslands(ctx context.Context, unitID string, from, to time.Time) ([]StateIsland, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitStateIslands(ctx, dbgen.UnitStateIslandsParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("state islands", err)
	}
	return nonNil(rows), nil
}

// StateTotals is stateTotals: the exact seconds per status in the window, most seconds first.
func (r *Repository) StateTotals(ctx context.Context, unitID string, from, to time.Time) ([]TotalRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitStateTotals(ctx, dbgen.UnitStateTotalsParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("state totals", err)
	}
	return nonNil(rows), nil
}

// BreakdownHistory is breakdownHistory: the breakdowns of the unit that were open in the window (also the ones reported
// before it and not yet resolved), newest first, at most 100.
func (r *Repository) BreakdownHistory(ctx context.Context, unitID string, from, to time.Time) ([]BreakdownRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitBreakdownHistory(ctx, dbgen.UnitBreakdownHistoryParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("breakdown history", err)
	}
	return nonNil(rows), nil
}

// RitasePerDay is ritasePerDay: the valid ritase per calendar day of the site zone tz.
func (r *Repository) RitasePerDay(ctx context.Context, unitID string, from, to time.Time, tz string) ([]RitaseDayRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitRitasePerDay(ctx, dbgen.UnitRitasePerDayParams{Tz: tz, UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("ritase per day", err)
	}
	return nonNil(rows), nil
}

// OperatorsInWindow is operatorsInWindow: the operators who logged in on the unit in the window, their login time cut to
// the window.
func (r *Repository) OperatorsInWindow(ctx context.Context, unitID string, from, to time.Time) ([]OperatorWindowRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitOperatorsInWindow(ctx, dbgen.UnitOperatorsInWindowParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("operators in window", err)
	}
	return nonNil(rows), nil
}
