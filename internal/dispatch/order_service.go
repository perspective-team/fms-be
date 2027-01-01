package dispatch

// The control-room half of the old dispatch module (M:dispatch/dispatch.service.ts): create an order, approve and
// reject a suggestion, switch a fleet on or off. The order is split like the old code so that "Cari pengganti"
// (Task 15) can prepare, save in its own transaction and announce: PrepareOrder, InsertOrder, AnnounceOrder.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/route"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Names written to Redis and stored; the order kinds are S:domain-enums.ts ORDER_KINDS.
const (
	opsOrderCreated  = "order_created"
	opsFleetChanged  = "fleet_changed"
	simFleetActive   = "fleet_active"
	eventOrder       = "order"
	eventOrderUpdate = "order_updated"
	eventSuggestion  = "suggestion"
	statusCancelled  = "cancelled"
	statusApproved   = "approved"
	statusRejected   = "rejected"
	stateBreakdown   = "breakdown"
	kindFleet        = "fleet"
	actionActivate   = "activate"
	actionDeactivate = "deactivate"
	decisionApprove  = "approve"
	decisionReject   = "reject"
)

// liveUnit is the part of a live unit this module reads (S:live.ts UnitLive: id, status and loaded).
type liveUnit struct {
	ID string `json:"id"`
	St string `json:"st"`
	Ld bool   `json:"ld"`
}

// liveStatuses is the old liveUnits(): the `live:snapshot` list by unit id. A missing key is no units; a snapshot that
// is not a JSON list is an error (the old JSON.parse threw, a 500).
func (s *APIService) liveStatuses(ctx context.Context) (map[string]liveUnit, error) {
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveSnapshot).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("dispatch: read %s: %w", realtime.KeyLiveSnapshot, err)
	}
	var list []liveUnit
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, fmt.Errorf("dispatch: parse %s: %w", realtime.KeyLiveSnapshot, err)
		}
	}
	out := make(map[string]liveUnit, len(list))
	for _, u := range list {
		out[u.ID] = u
	}
	return out, nil
}

// CreateOrderOpts is the old CreateOrderOpts.
type CreateOrderOpts struct {
	SuggestionID *int64
	// Refresh: the assignment is renewed, so the truck's own fleet is allowed (the fleet's route changed).
	// CreateOrder then answers ErrOrderNotNeeded for a truck that waits on another order, has a dumping area of its own
	// or left the fleet meanwhile.
	Refresh bool
	// Limited: the fleet limit is checked again inside the transaction (activation, Setting fleet). A single move from
	// the Dispatch board is not limited.
	Limited bool
	// Target adds keys to the order's `target` (for example `replaces`, `breakdownId`).
	Target map[string]any
}

// PreparedOrder is an order that passed every check and is ready to save (old PreparedOrder; its `at` is Row.At).
type PreparedOrder struct {
	Input CreateOrderInput
	Row   OrderRow
	Route *route.Route
}

func optsOf(opts []CreateOrderOpts) CreateOrderOpts {
	if len(opts) == 0 {
		return CreateOrderOpts{}
	}
	return opts[0]
}

// PrepareOrder is every check of a new order and the shape of its dispatch_order row (old prepareOrder); nothing is
// saved. The checks run in the old order: the unit must be live, a fleet move needs a hauler and an active other
// fleet, a unit in breakdown takes no order, a route must exist and avoid inactive roads.
func (s *APIService) PrepareOrder(ctx context.Context, in CreateOrderInput, actor string, opts ...CreateOrderOpts) (PreparedOrder, error) {
	o := optsOf(opts)
	at := siteclock.Now(ctx, s.rdb)
	trucks, err := boardTrucks(ctx, s.db)
	if err != nil {
		return PreparedOrder{}, err
	}
	live, err := s.liveStatuses(ctx)
	if err != nil {
		return PreparedOrder{}, err
	}
	unitLive, ok := live[in.UnitID]
	if !ok {
		return PreparedOrder{}, apperr.NotFound(ctx, "Unit "+in.UnitID)
	}
	if in.Kind == kindAssignFleet {
		if err := s.checkFleetMove(ctx, in, trucks, o.Refresh); err != nil {
			return PreparedOrder{}, err
		}
	}
	if unitLive.St == stateBreakdown {
		return PreparedOrder{}, apperr.Conflict(i18n.Tr(ctx, "{0} sedang breakdown. Selesaikan perbaikan dulu.", in.UnitID))
	}
	var assign map[string]any
	if slices.Contains(mining.UnitAssignKinds, in.Kind) {
		if assign, err = s.assignTarget(ctx, in, trucks, unitLive.Ld); err != nil {
			return PreparedOrder{}, err
		}
	}
	rt, err := s.checkRoute(ctx, in)
	if err != nil {
		return PreparedOrder{}, err
	}
	return PreparedOrder{
		Input: in, Route: rt,
		Row: OrderRow{
			UnitID: in.UnitID, Kind: in.Kind, FleetID: in.FleetID, RouteID: routeID(rt), Target: buildTarget(in, rt, assign, o),
			Note: in.Note, CreatedBy: actor, At: at, SuggestionID: o.SuggestionID,
		},
	}, nil
}

// checkFleetMove is the assign_fleet part of prepareOrder.
func (s *APIService) checkFleetMove(ctx context.Context, in CreateOrderInput, trucks []truckRow, refresh bool) error {
	var truck *truckRow
	for i := range trucks {
		if trucks[i].ID == in.UnitID {
			truck = &trucks[i]
			break
		}
	}
	if truck == nil {
		return apperr.BadRequest(i18n.Tr(ctx, "Pindah fleet hanya untuk dump truck."))
	}
	if sameFleet(truck.FleetID, in.FleetID) && (!refresh || in.FleetID == nil) {
		return apperr.Conflict(i18n.Tr(ctx, "{0} sudah di fleet itu.", in.UnitID))
	}
	if in.FleetID == nil {
		return nil
	}
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return err
	}
	for _, f := range fleets {
		if f.ID != *in.FleetID {
			continue
		}
		if !f.IsActive {
			return apperr.Conflict(i18n.Tr(ctx, "{0} belum aktif. Aktifkan fleet dulu.", f.Name))
		}
		return nil
	}
	return apperr.NotFound(ctx, "Fleet")
}

// sameFleet is `truck.fleetId === (input.fleetId ?? null)`.
func sameFleet(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// checkRoute is the route part of prepareOrder: nil when no route was asked for; 404 when it is gone or has no start,
// end or edges; 409 ROUTE_ROAD_INACTIVE when it runs over a road that was switched off.
func (s *APIService) checkRoute(ctx context.Context, in CreateOrderInput) (*route.Route, error) {
	if in.RouteID == nil || *in.RouteID == "" {
		return nil, nil //nolint:nilnil // no route asked for (old null)
	}
	rt, err := route.FindOne(ctx, s.db, *in.RouteID)
	if err != nil {
		return nil, err
	}
	if rt == nil || rt.FromNode == nil || *rt.FromNode == "" || rt.ToNode == nil || *rt.ToNode == "" || len(rt.Edges) == 0 {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Rute"))
	}
	if err := s.checkRoadsActive(ctx, rt); err != nil {
		return nil, err
	}
	return rt, nil
}

// checkRoadsActive is 409 ROUTE_ROAD_INACTIVE for the first edge of the route whose road was switched off.
func (s *APIService) checkRoadsActive(ctx context.Context, rt *route.Route) error {
	if s.roads == nil {
		return errors.New("dispatch: road graph cache not set (APIService.WithRoads)")
	}
	g, err := s.roads.Get(ctx)
	if err != nil {
		return err
	}
	for _, e := range rt.Edges {
		if edge, ok := g.Edge(e.Edge); ok && edge.Active != nil && !*edge.Active {
			return apperr.New(apperr.CodeRouteRoadInactive,
				i18n.Tr(ctx, "Rute ini melewati ruas nonaktif {0}. Aktifkan ruasnya atau buat rute baru.", e.Edge), nil)
		}
	}
	return nil
}

func routeID(rt *route.Route) *string {
	if rt == nil {
		return nil
	}
	return &rt.ID
}

// buildTarget is the `target` of the order (a JS object: only truthy strings and sent numbers are kept), then the
// Assign keys, then opts.Target (old `Object.assign(target, assign ?? {}, opts.target ?? {})`).
func buildTarget(in CreateOrderInput, rt *route.Route, assign map[string]any, o CreateOrderOpts) map[string]any {
	target := map[string]any{}
	if rt != nil {
		target["routeId"] = rt.ID
		target["label"] = rt.Name
		target["nodeId"] = *rt.ToNode
	}
	if in.NodeID != nil && *in.NodeID != "" {
		target["nodeId"] = *in.NodeID
	}
	if in.Lon != nil {
		target["lon"] = *in.Lon
	}
	if in.Lat != nil {
		target["lat"] = *in.Lat
	}
	if in.Label != nil && *in.Label != "" {
		target["label"] = *in.Label
	}
	if in.ReasonCode != nil && *in.ReasonCode != "" {
		target["reasonCode"] = *in.ReasonCode
	}
	if o.Refresh {
		target["refresh"] = true
	}
	maps.Copy(target, assign)
	maps.Copy(target, o.Target)
	return target
}

// orderUpdate is `{type:'order_updated'}` of a cancelled order (S:ui-events.ts): id, unitId, status.
type orderUpdate struct {
	ID     int64  `json:"id"`
	UnitID string `json:"unitId"`
	Status string `json:"status"`
}

// fleetUpdate is `{type:'order_updated'}` of a fleet switched on or off.
type fleetUpdate struct {
	Kind    string `json:"kind"`
	FleetID string `json:"fleetId"`
	Active  bool   `json:"active"`
}

// suggestionUpdate is `{type:'suggestion'}`.
type suggestionUpdate struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// simFleetCmd is `{cmd:'fleet_active'}` of simCommandSchema (S:events.ts): key order of the schema.
type simFleetCmd struct {
	Cmd     string `json:"cmd"`
	FleetID string `json:"fleetId"`
	Active  bool   `json:"active"`
}

// AnnounceOrder tells everyone about a saved order (old announceOrder): the tablet and the board drop the cards of the
// orders it replaced, the worker gets `order_created`, the tablet and the board get the order, and the simulator the
// command (an operator without a real tablet accepts and runs it). The publishes keep the old order.
func (s *APIService) AnnounceOrder(ctx context.Context, ins InsertedOrder, p PreparedOrder) error {
	in, rt := p.Input, p.Route
	for _, id := range ins.Replaced {
		ev := realtime.Event{Type: eventOrderUpdate, Data: orderUpdate{ID: id, UnitID: in.UnitID, Status: statusCancelled}}
		if err := realtime.Publish(ctx, s.rdb, ev, in.UnitID); err != nil {
			return fmt.Errorf("dispatch: order_updated %d: %w", id, err)
		}
	}
	err := unitops.PublishOps(ctx, s.rdb, realtime.OpsOrderCreated{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(p.Row.At), Actor: p.Row.CreatedBy, Type: opsOrderCreated},
		UnitID:  in.UnitID, OrderID: ins.Order.ID,
	})
	if err != nil {
		return fmt.Errorf("dispatch: order_created %d: %w", ins.Order.ID, err)
	}
	if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: eventOrder, Data: ins.Order}, in.UnitID); err != nil {
		return fmt.Errorf("dispatch: order %d: %w", ins.Order.ID, err)
	}
	cmd := simOrderCmd{
		Cmd: simOrderName, UnitID: in.UnitID, Kind: in.Kind, OrderID: ins.Order.ID, FleetID: in.FleetID,
		NodeID: in.NodeID, Lon: numPtr(in.Lon), Lat: numPtr(in.Lat), ReasonCode: in.ReasonCode, Execute: false,
	}
	if node, ok := p.Row.Target["dumpNode"].(string); ok { // old `order.target?.dumpNode`
		cmd.DumpNode = &node
	}
	if rt != nil {
		edges, err := simEdges(ctx, rt)
		if err != nil {
			return err
		}
		cmd.NodeID, cmd.FromNode, cmd.Edges = rt.ToNode, rt.FromNode, &edges
	}
	if err := unitops.SendSim(ctx, s.rdb, cmd); err != nil {
		return fmt.Errorf("dispatch: cmd:sim order %d: %w", ins.Order.ID, err)
	}
	return nil
}

// simEdges are the edges of the route as the simulator schema keeps them; a direction it would refuse is a validation
// error, like the old zod parse of the command.
func simEdges(ctx context.Context, rt *route.Route) ([]simEdge, error) {
	out := make([]simEdge, len(rt.Edges))
	for i, e := range rt.Edges {
		if e.Dir != edgeForward && e.Dir != edgeReverse {
			return nil, validationError(ctx, fmt.Errorf("edge %q: direction %q", e.Edge, e.Dir))
		}
		out[i] = simEdge{Edge: e.Edge, Dir: string(e.Dir)}
	}
	return out, nil
}

// assignAudit is the `data` of the unit_assign audit row (old `{ unitId, kind, target, replaced }`).
type assignAudit struct {
	UnitID   string         `json:"unitId"`
	Kind     string         `json:"kind"`
	Target   map[string]any `json:"target"`
	Replaced []int64        `json:"replaced"`
}

// ErrOrderNotNeeded is the old null of createOrder with refresh: nothing was saved, the truck keeps what it has.
var ErrOrderNotNeeded = errors.New("dispatch: the truck does not need the renewed order")

// FleetLimitMessage is fleetLimitMessage: waiting is how many trucks outside the request are on their way to the fleet.
// limit is an int, or the text of one.
func FleetLimitMessage(ctx context.Context, limit any, waiting int) string {
	if waiting > 0 {
		return i18n.Tr(ctx, "Satu fleet maksimal {0} hauler, termasuk {1} truk yang sedang menuju fleet ini.", limit, waiting)
	}
	return i18n.Tr(ctx, "Satu fleet maksimal {0} hauler.", limit)
}

// checkFleetLimit is 400 FLEET_LIMIT when the fleet cannot take unitIDs on top of its trucks. The orders are read before
// the content of the fleet: a truck that accepts between the two reads is then in both, not in neither.
func checkFleetLimit(ctx context.Context, db DBTX, fleetID string, unitIDs []string) error {
	limit, err := settings.FleetLimit(ctx, db)
	if err != nil {
		return err
	}
	moves, err := OpenMoves(ctx, db)
	if err != nil {
		return err
	}
	inFleet, err := fleetTrucks(ctx, db, fleetID)
	if err != nil {
		return err
	}
	waiting, over := mining.FleetOverLimit(&fleetID, inFleet, slices.Concat(inFleet, unitIDs), moves, limit)
	if over {
		return apperr.New(apperr.CodeFleetLimit, FleetLimitMessage(ctx, limit, len(waiting)), nil)
	}
	return nil
}

// refreshNeeded says whether the truck still takes the renewed order of its own fleet: not when it waits on another
// order, has a dumping area of its own (read from the assignment, a dump_now order can be stale) or left the fleet.
// The order is read before the content of the fleet, see checkFleetLimit.
func refreshNeeded(ctx context.Context, tx DBTX, fleetID, unitID string) (bool, error) {
	if waiting, err := hasWaitingOrder(ctx, tx, unitID); err != nil || waiting {
		return false, err
	}
	if own, err := hasDumpOverride(ctx, tx, unitID); err != nil || own {
		return false, err
	}
	trucks, err := fleetTrucks(ctx, tx, fleetID)
	return slices.Contains(trucks, unitID), err
}

// guardFleetOrder is the checks of a fleet order inside its transaction.
func guardFleetOrder(ctx context.Context, tx DBTX, in CreateOrderInput, o CreateOrderOpts) error {
	if in.FleetID == nil || *in.FleetID == "" {
		return nil
	}
	if o.Limited {
		// another dispatcher may have filled the fleet after the first check
		if err := lockFleetLimit(ctx, tx, *in.FleetID); err != nil {
			return err
		}
		if err := checkFleetLimit(ctx, tx, *in.FleetID, []string{in.UnitID}); err != nil {
			return err
		}
	}
	if o.Refresh {
		if ok, err := refreshNeeded(ctx, tx, *in.FleetID, in.UnitID); err != nil {
			return err
		} else if !ok {
			return ErrOrderNotNeeded
		}
	}
	return nil
}

// insertOrder saves an order in one transaction, with the unit_assign audit row for the four Assign kinds.
func (s *APIService) insertOrder(ctx context.Context, p PreparedOrder, actor string, o CreateOrderOpts) (InsertedOrder, error) {
	var out InsertedOrder
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := guardFleetOrder(ctx, tx, p.Input, o)
		if err != nil {
			return err
		}
		if out, err = InsertOrder(ctx, tx, p.Row); err != nil {
			return err
		}
		if !slices.Contains(mining.UnitAssignKinds, p.Input.Kind) {
			return nil
		}
		data, err := jsjson.Marshal(assignAudit{UnitID: p.Input.UnitID, Kind: p.Input.Kind, Target: p.Row.Target, Replaced: out.Replaced})
		if err != nil {
			return fmt.Errorf("dispatch: audit data of order %d: %w", out.Order.ID, err)
		}
		return auditOrder(ctx, tx, actor, auditUnitAssign, out.Order.ID, data)
	})
	return out, err
}

// InsertPrepared saves a prepared order inside the caller's transaction (old `insertOrder(p.row, tx)` of Cari
// pengganti); the caller announces it with AnnounceOrder after the commit.
func (s *APIService) InsertPrepared(ctx context.Context, tx pgx.Tx, p PreparedOrder) (InsertedOrder, error) {
	return InsertOrder(ctx, tx, p.Row)
}

// CreateOrder checks, saves and announces an order and returns the saved row (old createOrder); see
// CreateOrderOpts for ErrOrderNotNeeded and the fleet limit.
func (s *APIService) CreateOrder(ctx context.Context, in CreateOrderInput, actor string, opts ...CreateOrderOpts) (OrderDTO, error) {
	p, err := s.PrepareOrder(ctx, in, actor, opts...)
	if err != nil {
		return OrderDTO{}, err
	}
	ins, err := s.insertOrder(ctx, p, actor, optsOf(opts))
	if err != nil {
		return OrderDTO{}, err
	}
	// committed: the announce must not be cut by a client that went away
	if err := s.AnnounceOrder(context.WithoutCancel(ctx), ins, p); err != nil {
		return OrderDTO{}, err
	}
	return ins.Order, nil
}

func (s *APIService) stale(ctx context.Context) *apperr.Error {
	return apperr.Conflict(i18n.Tr(ctx, "Saran ini sudah diputuskan atau kedaluwarsa."))
}

// SuggestionResult is the answer of an approve (`orders` filled) or a reject (`orders` nil: the key is left out).
type SuggestionResult struct {
	ID     int64       `json:"id"`
	Status string      `json:"status"`
	Orders *[]OrderDTO `json:"orders,omitempty"`
}

// ApproveSuggestion approves a suggestion: all trucks or none. Every truck is checked first (breakdown, inactive fleet,
// already in that fleet: 409 and nothing changes), then the decision and the orders are saved in one transaction and
// announced after the commit (old approveSuggestion).
func (s *APIService) ApproveSuggestion(ctx context.Context, id int64, actor string) (SuggestionResult, error) {
	sg, err := openSuggestionByID(ctx, s.db, id)
	if err != nil {
		return SuggestionResult{}, err
	}
	if sg == nil {
		return SuggestionResult{}, s.stale(ctx)
	}
	preps := make([]PreparedOrder, 0, len(sg.UnitIDs))
	for _, unitID := range sg.UnitIDs {
		p, err := s.PrepareOrder(ctx, CreateOrderInput{UnitID: unitID, Kind: kindAssignFleet, FleetID: sg.ToFleetID}, actor,
			CreateOrderOpts{SuggestionID: &id})
		if err != nil {
			return SuggestionResult{}, err
		}
		preps = append(preps, p)
	}
	inserted := make([]InsertedOrder, 0, len(preps))
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		d, err := decideSuggestion(ctx, tx, id, statusApproved, actor, siteclock.Now(ctx, s.rdb))
		if err != nil {
			return err
		}
		if d == nil {
			return s.stale(ctx)
		}
		for _, p := range preps {
			ins, err := InsertOrder(ctx, tx, p.Row)
			if err != nil {
				return err
			}
			inserted = append(inserted, ins)
		}
		return nil
	})
	if err != nil {
		return SuggestionResult{}, err
	}
	orders := make([]OrderDTO, len(inserted))
	for i, ins := range inserted {
		if err := s.AnnounceOrder(ctx, ins, preps[i]); err != nil {
			return SuggestionResult{}, err
		}
		orders[i] = ins.Order
	}
	if err := s.publishSuggestion(ctx, id, statusApproved); err != nil {
		return SuggestionResult{}, err
	}
	return SuggestionResult{ID: id, Status: statusApproved, Orders: &orders}, nil
}

// RejectSuggestion rejects an open suggestion (old rejectSuggestion).
func (s *APIService) RejectSuggestion(ctx context.Context, id int64, actor string) (SuggestionResult, error) {
	d, err := decideSuggestion(ctx, s.db, id, statusRejected, actor, siteclock.Now(ctx, s.rdb))
	if err != nil {
		return SuggestionResult{}, err
	}
	if d == nil {
		return SuggestionResult{}, s.stale(ctx)
	}
	if err := s.publishSuggestion(ctx, id, statusRejected); err != nil {
		return SuggestionResult{}, err
	}
	return SuggestionResult{ID: id, Status: statusRejected}, nil
}

func (s *APIService) publishSuggestion(ctx context.Context, id int64, status string) error {
	ev := realtime.Event{Type: eventSuggestion, Data: suggestionUpdate{ID: id, Status: status}}
	if err := realtime.Publish(ctx, s.rdb, ev, ""); err != nil {
		return fmt.Errorf("dispatch: suggestion %d %s: %w", id, status, err)
	}
	return nil
}

// SkippedOrder is a truck of an activated fleet that got no order, with the reason.
type SkippedOrder struct {
	UnitID string `json:"unitId"`
	Reason string `json:"reason"`
}

// FleetResult is the answer of SetFleet (old `{ id, active, orders, skipped }`).
type FleetResult struct {
	ID      string         `json:"id"`
	Active  bool           `json:"active"`
	Orders  []OrderDTO     `json:"orders"`
	Skipped []SkippedOrder `json:"skipped"`
}

func frontInUse(ctx context.Context, front, other string) *apperr.Error {
	return apperr.New(apperr.CodeFleetFrontInUse,
		i18n.Tr(ctx, "{0} sedang dipakai {1} yang aktif. Nonaktifkan {1} dulu.", front, other), nil)
}

// SetFleet switches a fleet on or off (old setFleet). A fleet with trucks cannot be switched off, and one whose
// loading front another active fleet uses cannot be switched on (the partial unique index also stops two
// dispatchers at once). On `active`, every truck in unitIDs gets an assign_fleet order; a truck the order is refused
// for (breakdown, ...) is skipped with its reason, the others still get theirs.
func (s *APIService) SetFleet(ctx context.Context, fleetID string, active bool, actor string, unitIDs []string) (FleetResult, error) {
	f, err := s.guardFleetSwitch(ctx, fleetID, active, unitIDs)
	if err != nil {
		return FleetResult{}, err
	}
	at := siteclock.Now(ctx, s.rdb)
	if err := setFleetActive(ctx, s.db, fleetID, active, actor, at); err != nil {
		// two dispatchers at once: the partial unique index refuses the second
		if IsUniqueViolation(err) {
			return FleetResult{}, frontInUse(ctx, f.LoadName, i18n.Tr(ctx, "fleet lain"))
		}
		return FleetResult{}, err
	}
	err = unitops.PublishOps(ctx, s.rdb, realtime.OpsFleetChanged{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsFleetChanged}, FleetID: fleetID, Active: active,
	})
	if err != nil {
		return FleetResult{}, fmt.Errorf("dispatch: fleet_changed %s: %w", fleetID, err)
	}
	if err := unitops.SendSim(ctx, s.rdb, simFleetCmd{Cmd: simFleetActive, FleetID: fleetID, Active: active}); err != nil {
		return FleetResult{}, fmt.Errorf("dispatch: cmd:sim fleet_active %s: %w", fleetID, err)
	}
	res := FleetResult{ID: fleetID, Active: active, Orders: []OrderDTO{}, Skipped: []SkippedOrder{}}
	// the fleet is active now: a truck that is refused (breakdown, ...) is skipped with its reason
	for _, unitID := range unitIDs {
		o, err := s.CreateOrder(ctx, CreateOrderInput{UnitID: unitID, Kind: kindAssignFleet, FleetID: &fleetID}, actor, CreateOrderOpts{Limited: true})
		if err == nil {
			res.Orders = append(res.Orders, o)
			continue
		}
		res.Skipped = append(res.Skipped, SkippedOrder{UnitID: unitID, Reason: skipReason(ctx, err, unitID)})
	}
	// the dispatch board (global); the excavator is not tracked, so there is no loader tablet channel
	ev := realtime.Event{Type: eventOrderUpdate, Data: fleetUpdate{Kind: kindFleet, FleetID: fleetID, Active: active}}
	if err := realtime.Publish(ctx, s.rdb, ev, ""); err != nil {
		return FleetResult{}, fmt.Errorf("dispatch: order_updated of fleet %s: %w", fleetID, err)
	}
	return res, nil
}

// skipReason is the old catch of setFleet: the text of a business error (AppError) as is; anything else is logged and
// answered with the generic text. A validation error stands for the old ZodError of a command, which was no AppError.
func skipReason(ctx context.Context, err error, unitID string) string {
	var ae *apperr.Error
	if errors.As(err, &ae) && ae.Code != apperr.CodeValidation {
		return ae.Message
	}
	slog.ErrorContext(ctx, "perintah aktivasi fleet gagal", "unit", unitID, "err", err)
	return i18n.Tr(ctx, "Perintah ke {0} gagal dikirim. Kirim ulang dari papan Dispatch.", unitID)
}

// guardFleetSwitch finds the fleet and refuses a switch off while trucks are in it, trucks over the fleet limit, and a
// switch on while another active fleet uses its loading front.
func (s *APIService) guardFleetSwitch(ctx context.Context, fleetID string, active bool, unitIDs []string) (*fleetBoardRow, error) {
	fleets, err := boardFleets(ctx, s.db)
	if err != nil {
		return nil, err
	}
	var f *fleetBoardRow
	for i := range fleets {
		if fleets[i].ID == fleetID {
			f = &fleets[i]
			break
		}
	}
	if f == nil {
		return nil, apperr.NotFound(ctx, "Fleet")
	}
	if !active {
		trucks, err := fleetTrucks(ctx, s.db, fleetID)
		if err != nil {
			return nil, err
		}
		if len(trucks) > 0 {
			return nil, apperr.Conflict(i18n.Tr(ctx, "Masih ada truk di {0}. Pindahkan truknya dulu sebelum menonaktifkan.", f.Name))
		}
	}
	if len(unitIDs) > 0 {
		if err := checkFleetLimit(ctx, s.db, fleetID, unitIDs); err != nil {
			return nil, err
		}
	}
	if active && !f.IsActive {
		other, err := activeFleetConflict(ctx, s.db, fleetID)
		if err != nil {
			return nil, err
		}
		if other != nil {
			return nil, frontInUse(ctx, f.LoadName, other.Name)
		}
	}
	return f, nil
}
