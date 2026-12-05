package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
)

// queryTimeout bounds the reads the worker runs outside the writer (Init, ReloadFleets, ResetFromDB).
const queryTimeout = 10 * time.Second

// orderRow is the old OrderRow (W:dispatch.ts:26). The sqlc row types of the order queries have exactly these fields.
type orderRow struct {
	ID             int64
	UnitID         string
	Kind           string
	FleetID        *string
	Status         string
	Target         json.RawMessage
	CreatedBy      *string
	CreatedAt      time.Time
	AcknowledgedAt *time.Time
	CompletedAt    *time.Time
	SuggestionID   *int64
}

type orderRows interface {
	dbgen.DispatchOpenAssignOrdersRow | dbgen.DispatchLastAckedOrdersRow
}

func toOrders[R orderRows](rows []R, err error, what string) ([]orderRow, error) {
	if err != nil {
		return nil, fmt.Errorf("dispatch: %s: %w", what, err)
	}
	out := make([]orderRow, len(rows))
	for i, r := range rows {
		out[i] = orderRow(r)
	}
	return out, nil
}

// openAssignOrders are the accepted assign_fleet orders that wait for their first cycle.
func openAssignOrders(ctx context.Context, db dbgen.DBTX) ([]orderRow, error) {
	rows, err := dbgen.New(db).DispatchOpenAssignOrders(ctx)
	return toOrders(rows, err, "open assign orders")
}

// lastAckedOrders is the last accepted order of every unit.
func lastAckedOrders(ctx context.Context, db dbgen.DBTX) ([]orderRow, error) {
	rows, err := dbgen.New(db).DispatchLastAckedOrders(ctx)
	return toOrders(rows, err, "last acked orders")
}

// ackOrder marks a sent order accepted (or completed for standby and resume); nil when it was not 'sent'.
func ackOrder(ctx context.Context, db dbgen.DBTX, orderID int64, unitID string, at time.Time) (*orderRow, error) {
	r, err := dbgen.New(db).DispatchAckOrder(ctx, dbgen.DispatchAckOrderParams{
		At: at, DoneOnAck: doneOnAck, ID: orderID, UnitID: unitID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: ack order %d: %w", orderID, err)
	}
	o := orderRow(r)
	return &o, nil
}

// completeOrder completes an accepted order; nil when it was not accepted or in progress.
func completeOrder(ctx context.Context, db dbgen.DBTX, orderID int64, at time.Time) (*orderRow, error) {
	r, err := dbgen.New(db).DispatchCompleteOrder(ctx, dbgen.DispatchCompleteOrderParams{At: at, ID: orderID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: complete order %d: %w", orderID, err)
	}
	o := orderRow(r)
	return &o, nil
}

// reassign ends the unit's open fleet assignment and opens the one of the accepted order.
func reassign(ctx context.Context, db dbgen.DBTX, o orderRow, at time.Time, operatorID *string) error {
	q := dbgen.New(db)
	if err := q.DispatchEndOpenAssignment(ctx, dbgen.DispatchEndOpenAssignmentParams{At: at, UnitID: o.UnitID}); err != nil {
		return fmt.Errorf("dispatch: end assignment of %s: %w", o.UnitID, err)
	}
	reason := fmt.Sprintf("Perintah dispatch #%d", o.ID)
	err := q.DispatchInsertAssignment(ctx, dbgen.DispatchInsertAssignmentParams{
		UnitID: o.UnitID, FleetID: o.FleetID, At: at, AssignedBy: o.CreatedBy, Reason: &reason, AcknowledgedBy: operatorID,
	})
	if err != nil {
		return fmt.Errorf("dispatch: insert assignment of %s: %w", o.UnitID, err)
	}
	return nil
}

// facilityOrderID is the newest in-progress order of kind for the unit, nil when there is none.
func facilityOrderID(ctx context.Context, db dbgen.DBTX, unitID, kind string) (*int64, error) {
	id, err := dbgen.New(db).DispatchFacilityOrderID(ctx, dbgen.DispatchFacilityOrderIDParams{UnitID: unitID, Kind: kind})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: facility order of %s: %w", unitID, err)
	}
	return &id, nil
}

// expireSuggestion expires a suggestion that is still open and dismisses its alerts; false when it was decided meanwhile.
func expireSuggestion(ctx context.Context, db dbgen.DBTX, id int64, at time.Time) (bool, error) {
	q := dbgen.New(db)
	_, err := q.DispatchExpireSuggestion(ctx, dbgen.DispatchExpireSuggestionParams{At: at, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("dispatch: expire suggestion %d: %w", id, err)
	}
	if err := q.DispatchDismissSuggestionAlerts(ctx, dbgen.DispatchDismissSuggestionAlertsParams{At: at, RefID: &id}); err != nil {
		return false, fmt.Errorf("dispatch: dismiss alerts of suggestion %d: %w", id, err)
	}
	return true, nil
}

// openSuggestion is an open dispatch_suggestion row.
type openSuggestion struct {
	ID                     int64
	FromFleetID, ToFleetID *string
	UnitIDs                []string
}

// openSuggestions are the suggestions still open, in the database's row order (the old query has no ORDER BY).
func openSuggestions(ctx context.Context, db dbgen.DBTX) ([]openSuggestion, error) {
	rows, err := dbgen.New(db).DispatchOpenSuggestions(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: open suggestions: %w", err)
	}
	out := make([]openSuggestion, len(rows))
	for i, r := range rows {
		out[i] = openSuggestion{ID: r.ID, FromFleetID: r.FromFleetID, ToFleetID: r.ToFleetID, UnitIDs: r.UnitIds}
	}
	return out, nil
}

// insertSuggestion stores a rebalance suggestion and returns its id.
func insertSuggestion(ctx context.Context, db dbgen.DBTX, at time.Time, s *mining.RebalanceSuggestion, units []string, reason string, expected json.RawMessage) (int64, error) {
	id, err := dbgen.New(db).DispatchInsertSuggestion(ctx, dbgen.DispatchInsertSuggestionParams{
		CreatedAt: at, FromFleetID: &s.FromFleetID, ToFleetID: &s.ToFleetID, UnitIds: units, Reason: reason, Expected: expected,
	})
	if err != nil {
		return 0, fmt.Errorf("dispatch: insert suggestion: %w", err)
	}
	return id, nil
}

// openAssignments are the open fleet assignments (unit and fleet).
func openAssignments(ctx context.Context, db dbgen.DBTX) ([]dbgen.DispatchOpenAssignmentsRow, error) {
	rows, err := dbgen.New(db).DispatchOpenAssignments(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: open assignments: %w", err)
	}
	return rows, nil
}
