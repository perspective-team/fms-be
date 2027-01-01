package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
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
	dbgen.DispatchOpenAssignOrdersRow | dbgen.DispatchLastAckedOrdersRow | dbgen.DispatchCloseDumpNowRow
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

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// Row types of the assignment queries (the service reads them without importing dbgen).
type (
	fleetRow       = dbgen.DispatchApiFleetRowRow
	openAssignment = dbgen.DispatchApiOpenAssignmentRow
	unitClassRole  = dbgen.DispatchApiUnitClassRoleRow
	loaderFleetRow = dbgen.DispatchApiLoaderFleetRow
)

func toOrderDTO(r dbgen.DispatchApiOrderRow) OrderDTO {
	return OrderDTO{
		ID: r.ID, UnitID: r.UnitID, Kind: r.Kind, FleetID: r.FleetID, Status: r.Status, Note: r.Note,
		Target: OrderTarget{raw: r.Target}, CreatedBy: r.CreatedBy, CreatedAt: jsjson.Time(r.CreatedAt),
		AcknowledgedAt: timePtr(r.AcknowledgedAt), CompletedAt: timePtr(r.CompletedAt), SuggestionID: r.SuggestionID,
	}
}

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// getOrder is one dispatch order; nil when it does not exist (old getOrder).
func getOrder(ctx context.Context, db DBTX, id int64) (*OrderDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiOrder(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such order (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: order %d: %w", id, err)
	}
	o := toOrderDTO(r)
	return &o, nil
}

// openOrdersForUnit are the orders the unit's tablet has not accepted yet, oldest first (old openOrdersForUnit).
func openOrdersForUnit(ctx context.Context, db DBTX, unitID string) ([]OrderDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchApiOpenOrdersForUnit(ctx, unitID)
	if err != nil {
		return nil, fmt.Errorf("dispatch: open orders of %s: %w", unitID, err)
	}
	out := make([]OrderDTO, len(rows))
	for i, r := range rows {
		out[i] = toOrderDTO(dbgen.DispatchApiOrderRow(r))
	}
	return out, nil
}

// routeOf is the start node and the edges of a route; nil when it does not exist (old findOne).
func routeOf(ctx context.Context, db DBTX, id string) (*dbgen.DispatchApiRouteRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiRoute(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such route (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: route %s: %w", id, err)
	}
	return &r, nil
}

// fleetLoaders is every fleet id with its name, in id order (the part of the old fleets() the tablet uses).
func fleetLoaders(ctx context.Context, db DBTX) ([]dbgen.DispatchApiFleetLoadersRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchApiFleetLoaders(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: fleet loaders: %w", err)
	}
	return rows, nil
}

// found turns pgx.ErrNoRows into ok false.
func found[T any](v T, err error, what string) (out T, ok bool, _ error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, fmt.Errorf("dispatch: %s: %w", what, err)
	}
	return v, true, nil
}

func unitOf(ctx context.Context, db DBTX, unitID string) (unitClassRole, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiUnitClassRole(ctx, unitID)
	return found(r, err, "unit "+unitID)
}

func openAssignmentOf(ctx context.Context, db DBTX, unitID string) (openAssignment, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiOpenAssignment(ctx, unitID)
	return found(r, err, "open assignment of "+unitID)
}

func loaderFleetOf(ctx context.Context, db DBTX, unitID string) (loaderFleetRow, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiLoaderFleet(ctx, &unitID)
	return found(r, err, "fleet of loader "+unitID)
}

func fleetRowOf(ctx context.Context, db DBTX, fleetID string) (fleetRow, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchApiFleetRow(ctx, fleetID)
	return found(r, err, "fleet "+fleetID)
}

// loaderOperatorName is the operator logged in on the loader; "" with ok false when none is.
func loaderOperatorName(ctx context.Context, db DBTX, unitID string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	name, err := dbgen.New(db).DispatchApiLoaderOperator(ctx, unitID)
	return found(name, err, "operator of loader "+unitID)
}

func fleetTrucks(ctx context.Context, db DBTX, fleetID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	trucks, err := dbgen.New(db).DispatchApiFleetTrucks(ctx, &fleetID)
	if err != nil {
		return nil, fmt.Errorf("dispatch: trucks of fleet %s: %w", fleetID, err)
	}
	return trucks, nil
}

// acknowledgeAssignment is the old acknowledgeAssignment SQL: the accept time is written only when there is none or
// it is older than the session login; otherwise the existing time is read back.
func acknowledgeAssignment(ctx context.Context, db DBTX, in AckInput) (*time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	at, err := q.DispatchApiAcknowledgeAssignment(ctx, dbgen.DispatchApiAcknowledgeAssignmentParams{
		At: in.At, OperatorID: &in.OperatorID, UnitID: in.UnitID, SessionLoginAt: in.SessionLoginAt,
	})
	if err == nil {
		return at, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("dispatch: accept assignment of %s: %w", in.UnitID, err)
	}
	at, err = q.DispatchApiAssignmentAckAt(ctx, in.UnitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no fleet assignment to accept (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: accept time of %s: %w", in.UnitID, err)
	}
	return at, nil
}
