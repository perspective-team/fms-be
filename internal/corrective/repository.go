package corrective

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
)

const queryTimeout = 10 * time.Second

// actionRow is ActionRow of the old repository: the SELECT of one corrective action with the name of its creator. The id
// is an int (`a.id::int`), the hours are float8, the due date is text.
type actionRow = dbgen.CorrectiveFindRow

// newAction is the argument of the old insert.
type newAction struct {
	ProblemKey, ProblemLabel, Title string
	Description                     *string // nil is NULL
	Pic, DueDate                    string
	BaselineHours, BaselineWindowH  float64
	CreatedBy                       string
	At                              time.Time
}

// Patch is the columns an update changes, as the old `Partial<Pick<ActionRow, ...>> & { description?: string }`: a nil
// field is kept. Description has its own flag because "" clears it (NULL) where nil keeps it.
type Patch struct {
	Title, Pic, Status *string
	DueDate            *string // YYYY-MM-DD
	Description        *string
	SetDescription     bool
}

type repository struct{ pool *pgxpool.Pool }

// list is `list(limit)`: the open actions first (the nearest due date first), then the finished ones, the latest first.
func (r repository) list(ctx context.Context, limit int32) ([]actionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(r.pool).CorrectiveList(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("corrective: list: %w", err)
	}
	out := make([]actionRow, len(rows))
	for i, x := range rows {
		out[i] = actionRow(x)
	}
	return out, nil
}

// find is `find(id)`: nil when there is no such action.
func (r repository) find(ctx context.Context, id int64) (*actionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	row, err := dbgen.New(r.pool).CorrectiveFind(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("corrective: find %d: %w", id, err)
	}
	return &row, nil
}

// insert is `insert(a)` and returns the new id.
func (r repository) insert(ctx context.Context, a newAction) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(r.pool).CorrectiveInsert(ctx, dbgen.CorrectiveInsertParams{
		ProblemKey: a.ProblemKey, ProblemLabel: a.ProblemLabel, Title: a.Title, Description: a.Description, Pic: a.Pic,
		DueDate: pgnum.Date(a.DueDate), BaselineHours: a.BaselineHours, BaselineWindowH: a.BaselineWindowH,
		CreatedBy: a.CreatedBy, At: a.At,
	})
	if err != nil {
		return 0, fmt.Errorf("corrective: insert: %w", err)
	}
	return int64(id), nil
}

// update is `update(id, patch, at)`: only the columns that were sent change, in one statement, so two people editing
// different fields do not overwrite each other (#47). Done time is written once, and cleared when the action is reopened.
// false means there is no such action.
func (r repository) update(ctx context.Context, id int64, p Patch, at time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	arg := dbgen.CorrectiveUpdateParams{Title: p.Title, SetDescription: p.SetDescription, Pic: p.Pic, Status: p.Status, At: at, ID: id}
	if p.SetDescription && p.Description != nil && *p.Description != "" { // `p.description || null`
		arg.Description = p.Description
	}
	if p.DueDate != nil {
		d := pgnum.Date(*p.DueDate)
		arg.DueDate = &d
	}
	_, err := dbgen.New(r.pool).CorrectiveUpdate(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("corrective: update %d: %w", id, err)
	}
	return true, nil
}
