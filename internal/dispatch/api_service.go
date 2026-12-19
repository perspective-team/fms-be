package dispatch

// The tablet-facing half of the old dispatch module (A:server/modules/dispatch/dispatch.service.ts and
// DB:assignments.ts): accept an order, read a unit's assignment and open orders.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/unitops"
)

const (
	orderSent      = "sent"
	opsOrderAcked  = "order_acked"
	simOrderName   = "order"
	kindResume     = "resume"
	roleLoader     = "loader"
	edgeForward    = "forward"
	edgeReverse    = "reverse"
	statusAccepted = "acknowledged"
)

// OrderTarget is the `target` jsonb of an order exactly as Postgres returns it: the key order of jsonb (short keys
// first), which is also the order the old JSON.parse gave. Its numbers keep the text Postgres stores.
type OrderTarget struct{ raw []byte }

// MarshalJSON writes the stored object, null when the column was NULL.
func (t OrderTarget) MarshalJSON() ([]byte, error) {
	if len(t.raw) == 0 {
		return []byte("null"), nil
	}
	return t.raw, nil
}

// OrderDTO is a dispatch order for the tablet (the old OrderRow of dispatch.repository.ts). Field order is
// ORDER_COLS there.
type OrderDTO struct {
	ID             int64        `json:"id"`
	UnitID         string       `json:"unitId"`
	Kind           string       `json:"kind"`
	FleetID        *string      `json:"fleetId"`
	Status         string       `json:"status"`
	Note           *string      `json:"note"`
	Target         OrderTarget  `json:"target"`
	CreatedBy      *string      `json:"createdBy"`
	CreatedAt      jsjson.Time  `json:"createdAt"`
	AcknowledgedAt *jsjson.Time `json:"acknowledgedAt"`
	CompletedAt    *jsjson.Time `json:"completedAt"`
	SuggestionID   *int64       `json:"suggestionId"`
}

// TabletRef is the tablet session an order is accepted from (old TabletSession).
type TabletRef struct {
	UnitID     string
	OperatorID string
	SessionID  int64
}

// AckResult is the answer to a tablet accept: `{id, status:'acknowledged'}`.
type AckResult struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// OpenBreakdown is unitops.OpenBreakdown, here for the constructor.
type OpenBreakdown = unitops.OpenBreakdown

// APIService is the tablet-facing dispatch service. openBreakdown is breakdown.OpenForUnit, injected because breakdown
// is a sibling slice.
type APIService struct {
	db            *pgxpool.Pool
	rdb           redis.Cmdable
	openBreakdown OpenBreakdown
	roads         *road.GraphCache // set by WithRoads; only the control-room order checks read it
	pits          pitCache
}

// NewAPIService builds the service.
func NewAPIService(db *pgxpool.Pool, rdb redis.Cmdable, openBreakdown OpenBreakdown) *APIService {
	return &APIService{db: db, rdb: rdb, openBreakdown: openBreakdown}
}

// WithRoads sets the road graph cache the control-room order checks use (PrepareOrder: a route over an inactive road is
// refused). The tablet half does not need it. It returns s.
func (s *APIService) WithRoads(g *road.GraphCache) *APIService {
	s.roads = g
	return s
}

// OpenOrdersForUnit are the unit's orders still waiting for the tablet; never nil (JSON []).
func (s *APIService) OpenOrdersForUnit(ctx context.Context, unitID string) ([]OrderDTO, error) {
	return openOrdersForUnit(ctx, s.db, unitID)
}

// FleetLoaders maps every fleet id to its display name for order texts (was the loader unit), in the id order of the old fleets().
func (s *APIService) FleetLoaders(ctx context.Context) (*jsjson.Object[*string], error) {
	rows, err := fleetLoaders(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := &jsjson.Object[*string]{}
	for _, r := range rows {
		out.Set(r.ID, &r.Name)
	}
	return out, nil
}

// simEdge and simOrderCmd are the cmd:sim order contract, shared in package realtime (it has DumpNode too).
type (
	simEdge     = realtime.SimEdge
	simOrderCmd = realtime.SimOrder
)

// orderTarget is what the accept reads from `target` (the old cast in ackFromTablet).
type orderTarget struct {
	NodeID     *string  `json:"nodeId"`
	Lon        *float64 `json:"lon"`
	Lat        *float64 `json:"lat"`
	ReasonCode *string  `json:"reasonCode"`
	RouteID    *string  `json:"routeId"`
	DumpNode   *string  `json:"dumpNode"`
}

func validationError(ctx context.Context, cause error) *apperr.Error {
	return apperr.New(apperr.CodeValidation,
		i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", i18n.Tr(ctx, "cek isian")), cause)
}

// routeOfTarget is the route the target names: its start node and edges, both nil when the route is gone (old
// findOne null). An edge the simulator schema would reject is a validation error, like the old zod parse.
func (s *APIService) routeOfTarget(ctx context.Context, routeID *string) (fromNode *string, edges *[]simEdge, err error) {
	if routeID == nil || *routeID == "" {
		return nil, nil, nil
	}
	r, err := routeOf(ctx, s.db, *routeID)
	if err != nil || r == nil {
		return nil, nil, err
	}
	list := []simEdge{}
	if err := json.Unmarshal(r.Edges, &list); err != nil {
		return nil, nil, validationError(ctx, err)
	}
	for _, e := range list {
		if e.Dir != edgeForward && e.Dir != edgeReverse {
			return nil, nil, validationError(ctx, fmt.Errorf("edge %q: direction %q", e.Edge, e.Dir))
		}
	}
	return r.FromNode, &list, nil
}

// AckFromTablet is the operator pressing "Accept" on a real tablet (old ackFromTablet): the worker records the order
// as accepted, the simulator runs it, then the unit's status follows the kind of order (statusOnAck) unless the unit is
// in breakdown. Accepting "Resume" also records the assignment as accepted. The order row is written by the worker.
// The publishes keep the old order: order_acked, cmd:sim order, status, assignment accept.
func (s *APIService) AckFromTablet(ctx context.Context, orderID int64, t TabletRef) (AckResult, error) {
	o, err := getOrder(ctx, s.db, orderID)
	if err != nil {
		return AckResult{}, err
	}
	if o == nil || o.UnitID != t.UnitID {
		return AckResult{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Perintah"))
	}
	if o.Status != orderSent {
		return AckResult{}, apperr.Conflict(i18n.Tr(ctx, "Perintah ini sudah diterima atau dibatalkan."))
	}
	at := siteclock.Now(ctx, s.rdb)
	var target orderTarget
	if len(o.Target.raw) > 0 {
		// shortcut: a target of the wrong shape is rejected before anything is published; the old code published
		// order_acked first and failed in the simulator schema. The dispatcher writes typed targets, so only a
		// hand-edited row gets here.
		if err := json.Unmarshal(o.Target.raw, &target); err != nil {
			return AckResult{}, validationError(ctx, err)
		}
	}
	fromNode, edges, err := s.routeOfTarget(ctx, target.RouteID)
	if err != nil {
		return AckResult{}, err
	}
	err = unitops.PublishOps(ctx, s.rdb, realtime.OpsOrderAcked{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: t.OperatorID, Type: opsOrderAcked},
		UnitID:  t.UnitID, OrderID: orderID,
	})
	if err != nil {
		return AckResult{}, fmt.Errorf("dispatch: order_acked %d: %w", orderID, err)
	}
	if err := realtime.PublishSim(ctx, s.rdb, simOrderCmd{
		Cmd: simOrderName, UnitID: t.UnitID, Kind: o.Kind, OrderID: orderID, FleetID: o.FleetID, NodeID: target.NodeID,
		Lon: numPtr(target.Lon), Lat: numPtr(target.Lat), ReasonCode: target.ReasonCode, FromNode: fromNode, Edges: edges,
		DumpNode: target.DumpNode, Execute: true,
	}); err != nil {
		return AckResult{}, fmt.Errorf("dispatch: cmd:sim order %d: %w", orderID, err)
	}
	if err := s.setStatusOnAck(ctx, o, t, at, target.ReasonCode); err != nil {
		return AckResult{}, err
	}
	if o.Kind == kindResume {
		_, err := RecordAssignmentAck(ctx, s.rdb, s.db, RecordAckParams{
			UnitID: t.UnitID, OperatorID: t.OperatorID, SessionID: t.SessionID, At: at,
		})
		if err != nil {
			return AckResult{}, err
		}
	}
	return AckResult{ID: orderID, Status: statusAccepted}, nil
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// setStatusOnAck moves the unit to the status the accepted order calls for, unless the unit is in breakdown.
func (s *APIService) setStatusOnAck(ctx context.Context, o *OrderDTO, t TabletRef, at time.Time, reasonCode *string) error {
	fleetID := ""
	if o.FleetID != nil {
		fleetID = *o.FleetID
	}
	next, ok := mining.StatusOnAck(o.Kind, fleetID, reasonCode)
	if !ok {
		return nil
	}
	open, err := s.openBreakdown(ctx, t.UnitID)
	if err != nil {
		return fmt.Errorf("dispatch: open breakdown of %s: %w", t.UnitID, err)
	}
	if open != nil {
		return nil
	}
	return unitops.PublishTabletStatus(ctx, s.rdb, unitops.StatusChange{
		UnitID: t.UnitID, Actor: t.OperatorID, At: at, StatusPair: next,
	})
}

// RecordAckParams is the old recordAssignmentAck parameter object.
type RecordAckParams struct {
	UnitID     string
	OperatorID string
	SessionID  int64
	At         time.Time
}

// RecordAssignmentAck records the unit's fleet assignment as accepted by the operator of this session (old
// recordAssignmentAck of tablet-assignment.ts, idempotent per session) and, when there is an accept time, tells the
// board and the tablet. It returns the accept time in force, nil when the unit has no fleet assignment or the session
// does not exist.
func RecordAssignmentAck(ctx context.Context, rdb redis.Cmdable, db DBTX, p RecordAckParams) (*time.Time, error) {
	login, err := opsession.LoginAt(ctx, db, p.SessionID)
	if err != nil || login == nil {
		return nil, err
	}
	ack, err := AcknowledgeAssignment(ctx, db, AckInput{
		UnitID: p.UnitID, OperatorID: p.OperatorID, At: p.At, SessionLoginAt: *login,
	})
	if err != nil || ack == nil {
		return nil, err
	}
	if err := unitops.NotifyAssignmentChanged(ctx, rdb, p.UnitID); err != nil {
		return nil, err
	}
	return ack, nil
}

// AckInput is the old acknowledgeAssignment parameter object.
type AckInput struct {
	UnitID         string
	OperatorID     string
	At             time.Time
	SessionLoginAt time.Time
}

// AcknowledgeAssignment records the unit's fleet assignment as accepted. Idempotent per session: the time is written
// only when there is none or it is older than the session login. It returns the accept time in force, nil when the
// unit has no fleet assignment (old acknowledgeAssignment).
func AcknowledgeAssignment(ctx context.Context, db DBTX, in AckInput) (*time.Time, error) {
	in.At = in.At.Truncate(time.Millisecond).UTC() // JS Date
	in.SessionLoginAt = in.SessionLoginAt.Truncate(time.Millisecond).UTC()
	at, err := acknowledgeAssignment(ctx, db, in)
	if err != nil || at == nil {
		return nil, err
	}
	v := at.Truncate(time.Millisecond).UTC()
	return &v, nil
}

// AssignmentPlace is a loading or dumping area.
type AssignmentPlace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AssignmentLoader is the loader of a truck's fleet and the operator on it.
type AssignmentLoader struct {
	UnitID       string  `json:"unitId"`
	OperatorName *string `json:"operatorName"`
}

// AssignmentMaterial is the fleet's material.
type AssignmentMaterial struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Unit string `json:"unit"`
}

// AssignmentTarget is `{ritase}` of a truck or `{production, unit}` of a loader.
type AssignmentTarget struct {
	Ritase     *jsjson.Num `json:"ritase,omitempty"`
	Production *jsjson.Num `json:"production,omitempty"`
	Unit       *string     `json:"unit,omitempty"`
}

// AssignmentPerson is who assigned the fleet.
type AssignmentPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TabletAssignment is the assignment card of a unit (S:assignment.ts TabletAssignment; `state.assignment`). The field
// order is EMPTY of DB:assignments.ts with `trucks` between target and assignedBy (the loader literal) and `task`
// last (the support literal spreads EMPTY and adds it).
type TabletAssignment struct {
	Kind           mining.AssignKind   `json:"kind"`
	FleetID        *string             `json:"fleetId"`
	FleetName      *string             `json:"fleetName"`
	Loader         *AssignmentLoader   `json:"loader"`
	Load           *AssignmentPlace    `json:"load"`
	Dump           *AssignmentPlace    `json:"dump"`
	Material       *AssignmentMaterial `json:"material"`
	DumpOverridden *bool               `json:"dumpOverridden,omitempty"` // truck only: dump set by Assign, not the fleet's
	Pending        **PendingAssign     `json:"pending,omitempty"`        // truck only (then null or the object): Assign not applied yet
	Target         *AssignmentTarget   `json:"target"`
	Trucks         *[]string           `json:"trucks,omitempty"`
	AssignedBy     *AssignmentPerson   `json:"assignedBy"`
	AssignedAt     *jsjson.Time        `json:"assignedAt"`
	AcknowledgedAt *jsjson.Time        `json:"acknowledgedAt"`
	Task           *string             `json:"task,omitempty"`
}

func emptyAssignment() TabletAssignment { return TabletAssignment{Kind: mining.KindNone} }

// number is JS Number(text): NaN when it is not a number.
func number(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

func fleetPlace(f fleetRow) (load, dump *AssignmentPlace, material *AssignmentMaterial) {
	place := func(id, name *string) *AssignmentPlace {
		if id == nil || *id == "" {
			return nil
		}
		p := AssignmentPlace{ID: *id, Name: *id}
		if name != nil {
			p.Name = *name
		}
		return &p
	}
	return place(f.LoadID, f.LoadName), place(f.DumpID, f.DumpName),
		&AssignmentMaterial{Code: f.MaterialCode, Name: f.MaterialName, Unit: f.MaterialUnit}
}

func person(id, name *string) *AssignmentPerson {
	if id == nil || *id == "" {
		return nil
	}
	p := AssignmentPerson{ID: *id, Name: *id}
	if name != nil {
		p.Name = *name
	}
	return &p
}

// AssignmentFor is the assignment card of a unit (old assignmentFor). A dump truck reads its open fleet_assignment,
// a loader the fleet whose loader it is (an active one first), a support unit its `unit.role`. An inactive loader
// fleet is still named (kind none with fleetId and fleetName) so the card can say which fleet it was.
func AssignmentFor(ctx context.Context, db DBTX, unitID string) (TabletAssignment, error) {
	in, ok, err := readAssignInputs(ctx, db, unitID)
	if err != nil || !ok {
		return emptyAssignment(), err
	}
	kind := mining.AssignmentKind(in.params)
	if kind == mining.KindSupport {
		a := emptyAssignment()
		a.Kind = kind
		if task, ok := mining.SupportTaskLabel(in.params.Role); ok {
			a.Task = &task
		}
		return a, nil
	}
	if kind == mining.KindFleet && in.open != nil && in.open.FleetID != nil {
		return truckFleetAssignment(ctx, db, unitID, *in.open)
	}
	if in.loaderFleet != nil {
		return loaderAssignment(ctx, db, kind, in.loaderFleet.ID)
	}
	return emptyAssignment(), nil
}

// assignInputs is what the old assignmentFor reads before it picks the kind: the unit, its open fleet assignment and,
// for a loader, the fleet it loads for.
type assignInputs struct {
	params      mining.AssignParams
	open        *openAssignment
	loaderFleet *loaderFleetRow
}

// readAssignInputs reads them; ok is false when the unit does not exist.
func readAssignInputs(ctx context.Context, db DBTX, unitID string) (in assignInputs, ok bool, err error) {
	unit, ok, err := unitOf(ctx, db, unitID)
	if err != nil || !ok {
		return in, false, err
	}
	in.params = mining.AssignParams{Cls: unit.Class}
	if unit.Role != nil {
		in.params.Role = *unit.Role
	}
	open, hasOpen, err := openAssignmentOf(ctx, db, unitID)
	if err != nil {
		return in, false, err
	}
	if hasOpen {
		in.open = &open
		if open.FleetID != nil {
			in.params.TruckFleetID = *open.FleetID
		}
	}
	if in.params.Role == roleLoader {
		lf, found, err := loaderFleetOf(ctx, db, unitID)
		if err != nil {
			return in, false, err
		}
		if found {
			in.loaderFleet = &lf
			in.params.LoaderFleetActive = lf.IsActive
		}
	}
	return in, true, nil
}

func truckFleetAssignment(ctx context.Context, db DBTX, unitID string, open openAssignment) (TabletAssignment, error) {
	f, ok, err := fleetRowOf(ctx, db, *open.FleetID)
	if err != nil || !ok {
		return emptyAssignment(), err
	}
	a := TabletAssignment{Kind: mining.KindFleet, FleetID: &f.ID, FleetName: &f.Name}
	// fleet keyed on a front: the excavator is not tracked, the loader card is only for old fleets with a unit
	if f.LoaderUnitID != nil {
		opName, hasOp, err := loaderOperatorName(ctx, db, *f.LoaderUnitID)
		if err != nil {
			return emptyAssignment(), err
		}
		a.Loader = &AssignmentLoader{UnitID: *f.LoaderUnitID}
		if hasOp {
			a.Loader.OperatorName = &opName
		}
	}
	a.Load, a.Dump, a.Material = fleetPlace(f)
	// the truck's own dumping area (Assign) replaces the fleet's
	overridden := open.DumpID != nil
	if overridden {
		a.Dump = &AssignmentPlace{ID: *open.DumpID, Name: *open.DumpID}
		if open.DumpName != nil {
			a.Dump.Name = *open.DumpName
		}
	}
	a.DumpOverridden = &overridden
	pending, err := pendingAssignFor(ctx, db, unitID)
	if err != nil {
		return emptyAssignment(), err
	}
	a.Pending = &pending
	if ritase := jsmath.Round(number(f.RitaseRaw)); ritase > 0 {
		n := jsjson.Num(ritase)
		a.Target = &AssignmentTarget{Ritase: &n}
	}
	a.AssignedBy = person(open.AssignedBy, open.AssignedByName)
	started := jsjson.Time(open.StartedAt)
	a.AssignedAt = &started
	a.AcknowledgedAt = timePtr(open.AcknowledgedAt)
	return a, nil
}

func loaderAssignment(ctx context.Context, db DBTX, kind mining.AssignKind, fleetID string) (TabletAssignment, error) {
	f, ok, err := fleetRowOf(ctx, db, fleetID)
	if err != nil || !ok {
		return emptyAssignment(), err
	}
	a := emptyAssignment()
	a.FleetID, a.FleetName = &f.ID, &f.Name
	if kind != mining.KindLoader {
		return a, nil
	}
	a.Kind = kind
	trucks, err := fleetTrucks(ctx, db, f.ID)
	if err != nil {
		return emptyAssignment(), err
	}
	a.Load, a.Dump, a.Material = fleetPlace(f)
	if production := number(f.PerShiftRaw); production > 0 {
		n := jsjson.Num(production)
		unit := f.MaterialUnit
		a.Target = &AssignmentTarget{Production: &n, Unit: &unit}
	}
	if trucks == nil {
		trucks = []string{}
	}
	a.Trucks = &trucks
	if f.UpdatedBy != nil && *f.UpdatedBy != "" {
		a.AssignedBy = person(f.UpdatedBy, f.UpdatedByName)
		updated := jsjson.Time(f.UpdatedAt)
		a.AssignedAt = &updated
	}
	return a, nil
}
