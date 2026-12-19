// Package dispatch is the worker side of dispatch (port of W:dispatch.ts): the effect of orders the operator
// accepts (fleet assignment), completing orders (arrival, first cycle, facility), and the automatic rebalance
// suggestions based on the match factor. A Worker is used from the worker goroutine only.
package dispatch

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/dbwriter"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

// PublishFunc sends a UI event; unitID "" means ui:events only.
type PublishFunc func(ev realtime.Event, unitID string)

// StatusFunc is the live status of a unit ("" when unknown).
type StatusFunc func(unitID string) mining.UnitStatus

const (
	evalEveryMs     = 60_000
	shiftHours      = 9.5
	defaultUnit     = "BCM"
	kindAssignFleet = "assign_fleet"
	kindAssignment  = "assignment"
)

var (
	// doneOnAck are orders completed as soon as they are accepted; go_to/follow_route complete on arrival,
	// assign_fleet on the first cycle.
	doneOnAck    = []string{"standby", "resume"}
	arrivalKinds = []string{"go_to", "follow_route"}
	openStatuses = []string{"acknowledged", "in_progress"}
	// assignKinds move the fleet on accept and complete on the first cycle in the new fleet (load_now = move fleet).
	assignKinds = []string{kindAssignFleet, mining.OrderLoadNow}
)

// OrderUpdated is the `order_updated` event data, in the literal order of orderEvent (W:dispatch.ts:47).
type OrderUpdated struct {
	ID             int64        `json:"id"`
	UnitID         string       `json:"unitId"`
	Kind           string       `json:"kind"`
	FleetID        *string      `json:"fleetId"`
	Status         string       `json:"status"`
	CreatedAt      jsjson.Time  `json:"createdAt"`
	AcknowledgedAt *jsjson.Time `json:"acknowledgedAt"`
	CompletedAt    *jsjson.Time `json:"completedAt"`
}

// SuggestionExpired is the `suggestion` event of an expired suggestion (W:dispatch.ts:243).
type SuggestionExpired struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

// Figures is FleetFigures in the literal order of D:match-factor.ts figures (:104).
type Figures struct {
	MF          jsjson.Num `json:"mf"`
	ProdPerHour jsjson.Num `json:"prodPerHour"`
	QueueMin    jsjson.Num `json:"queueMin"`
	HangMin     jsjson.Num `json:"hangMin"`
}

// Expected is the `expected` of a suggestion (W:dispatch.ts:260), stored and published.
type Expected struct {
	Before       jsjson.Object[Figures] `json:"before"`
	After        jsjson.Object[Figures] `json:"after"`
	GainPerHour  jsjson.Num             `json:"gain_per_hour"`
	GainPerShift jsjson.Num             `json:"gain_per_shift"`
	Unit         string                 `json:"unit"`
}

// SuggestionOpen is the `suggestion` event of a new suggestion (W:dispatch.ts:284).
type SuggestionOpen struct {
	ID          int64    `json:"id"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason"`
	UnitIDs     []string `json:"unitIds"`
	FromFleetID string   `json:"fromFleetId"`
	ToFleetID   string   `json:"toFleetId"`
	Expected    Expected `json:"expected"`
}

// AssignmentUpdated is the `order_updated` event that only tells a truck's assignment changed (W:dispatch.ts:225).
type AssignmentUpdated struct {
	Kind   string `json:"kind"`
	UnitID string `json:"unitId"`
}

// Pending is an Assign order waiting for its moment (PendingFor).
type Pending struct {
	OrderID int64
	Kind    string
}

type pendingAssign struct {
	orderID int64
	fleetID *string
}

// deferredOrder is an accepted next_dump/next_load waiting for the next load end / dump end (old Deferred).
type deferredOrder struct {
	orderID int64
	kind    string
	// ackTs (ms): the trigger must come after it
	ackTs          int64
	fleetID        *string
	dumpGeofenceID *string
	createdBy      *string
}

type dumpNowWait struct {
	orderID    int64
	geofenceID string
}

type pendingArrival struct {
	orderID int64
	target  geo.XY
}

// Worker is the old Dispatch class.
type Worker struct {
	sc       *sitectx.Ctx
	pool     *pgxpool.Pool
	writer   *dbwriter.Writer
	publish  PublishFunc
	statusOf StatusFunc
	log      *slog.Logger

	// fleet orders waiting for the first cycle in the new fleet
	pendingAssign map[string]pendingAssign
	// go_to/follow_route orders waiting for the unit to arrive (one per unit)
	pendingArrival map[string]pendingArrival
	// last accepted order per unit (set at once on ack), so an older order is not tracked
	lastAcked map[string]int64
	// next_dump/next_load waiting for their moment (one per unit, the newest order wins)
	deferred map[string]deferredOrder
	// dump_now waiting for the first cycle at the target dump area
	dumpNow map[string]dumpNowWait
	// last load state per unit from telemetry (missing = unknown, e.g. after a restart)
	lastLoaded map[string]bool
	lastEval   int64
}

// NewWorker returns a Worker. statusOf nil means every status is unknown (the old default).
func NewWorker(sc *sitectx.Ctx, pool *pgxpool.Pool, w *dbwriter.Writer, publish PublishFunc, statusOf StatusFunc, log *slog.Logger) *Worker {
	if statusOf == nil {
		statusOf = func(string) mining.UnitStatus { return "" }
	}
	return &Worker{
		sc: sc, pool: pool, writer: w, publish: publish, statusOf: statusOf, log: log,
		pendingAssign: map[string]pendingAssign{}, pendingArrival: map[string]pendingArrival{}, lastAcked: map[string]int64{},
		deferred: map[string]deferredOrder{}, dumpNow: map[string]dumpNowWait{}, lastLoaded: map[string]bool{},
	}
}

// Init loads the accepted fleet orders and, per unit, the last accepted order when it is an unfinished go_to/follow_route.
func (w *Worker) Init(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := openAssignOrders(ctx, w.pool)
	if err != nil {
		return err
	}
	for _, o := range rows {
		w.pendingAssign[o.UnitID] = pendingAssign{o.ID, o.FleetID}
	}
	// Assign orders accepted but not in effect yet (worker restart mid-cycle): the newest per unit
	waiting, err := waitingOrders(ctx, w.pool)
	if err != nil {
		return err
	}
	for _, o := range waiting {
		ackTs := o.CreatedAt.UnixMilli()
		if o.AcknowledgedAt != nil {
			ackTs = o.AcknowledgedAt.UnixMilli()
		}
		w.track(o, ackTs)
	}
	last, err := lastAckedOrders(ctx, w.pool)
	if err != nil {
		return err
	}
	for _, o := range last {
		if !slices.Contains(arrivalKinds, o.Kind) || !slices.Contains(openStatuses, o.Status) {
			continue
		}
		if target, ok := w.targetXY(o.Target); ok {
			w.TrackArrival(o.UnitID, o.ID, target)
		}
	}
	return nil
}

// targetXY is the target point of an order: a road node, else lon/lat. false = cannot be tracked.
func (w *Worker) targetXY(raw json.RawMessage) (geo.XY, bool) {
	var t struct {
		NodeID any `json:"nodeId"`
		Lon    any `json:"lon"`
		Lat    any `json:"lat"`
	}
	if json.Unmarshal(raw, &t) != nil { // not an object: t?.nodeId and the lon/lat checks are all false in TS
		return geo.XY{}, false
	}
	if truthy(t.NodeID) {
		id, ok := t.NodeID.(string) // a truthy non-string id finds no node (Map.get), like TS
		if !ok {
			return geo.XY{}, false
		}
		return w.sc.Nodes.Get(id)
	}
	lon, okLon := t.Lon.(float64)
	lat, okLat := t.Lat.(float64)
	if okLon && okLat {
		return w.sc.Proj.ToXY(lon, lat), true
	}
	return geo.XY{}, false
}

// truthy is JS truthiness of a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	}
	return true
}

func eqPtr(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

func atMs(ts int64) time.Time { return time.UnixMilli(ts).UTC() }

// publishAfterCommit publishes ev once the running writer job commits (dropped on rollback). Every publish of the
// old dispatch runs inside a writer job; the old writer autocommitted, so its events always followed committed data.
func (w *Worker) publishAfterCommit(ctx context.Context, ev realtime.Event, unitID string) {
	dbwriter.Defer(ctx, func() { w.publish(ev, unitID) })
}

func orderEvent(o orderRow) realtime.Event {
	return realtime.Event{Type: "order_updated", Data: OrderUpdated{
		ID: o.ID, UnitID: o.UnitID, Kind: o.Kind, FleetID: o.FleetID, Status: o.Status, CreatedAt: jsjson.Time(o.CreatedAt),
		AcknowledgedAt: (*jsjson.Time)(o.AcknowledgedAt), CompletedAt: (*jsjson.Time)(o.CompletedAt),
	}}
}

// OnOrderAcked is the operator pressing "Terima" (real tablet or simulated operator).
func (w *Worker) OnOrderAcked(orderID int64, unitID string, tsMs int64, operatorID *string) {
	// a new order replaces the arrival tracking of the previous one at once, before the next telemetry
	delete(w.pendingArrival, unitID)
	w.lastAcked[unitID] = orderID
	w.writer.Enqueue("order-ack", func(ctx context.Context, db dbwriter.DB) error {
		at := atMs(tsMs)
		o, err := ackOrder(ctx, db, orderID, unitID, at)
		if err != nil || o == nil {
			return err
		}
		if slices.Contains(assignKinds, o.Kind) {
			if err := reassign(ctx, db, *o, at, operatorID); err != nil {
				return err
			}
			w.setFleet(unitID, o.FleetID)
			w.pendingAssign[unitID] = pendingAssign{o.ID, o.FleetID}
		}
		if gf := targetDump(o.Target); o.Kind == mining.OrderDumpNow && gf != nil && *gf != "" {
			// Dumping langsung: the truck's own dump area holds for the current load (cleared again in OnDumped)
			if err := setDumpOverride(ctx, db, unitID, gf); err != nil {
				return err
			}
			w.setDump(unitID, gf)
		}
		w.track(*o, tsMs)
		if last, ok := w.lastAcked[unitID]; ok && slices.Contains(arrivalKinds, o.Kind) && last == o.ID {
			if target, ok := w.targetXY(o.Target); ok {
				w.TrackArrival(unitID, o.ID, target)
			}
		}
		w.publishAfterCommit(ctx, orderEvent(*o), unitID)
		return nil
	})
}

// TrackArrival watches for the unit reaching the target of an order.
func (w *Worker) TrackArrival(unitID string, orderID int64, target geo.XY) {
	w.pendingArrival[unitID] = pendingArrival{orderID, target}
}

// OnPosition is a new unit position: true when it arrived at a tracked order target (the order completes).
func (w *Worker) OnPosition(unitID string, pos geo.XY, spdKmh float64, tsMs int64) bool {
	p, ok := w.pendingArrival[unitID]
	if !ok || !mining.ArrivedAt(pos, p.target, spdKmh) {
		return false
	}
	delete(w.pendingArrival, unitID)
	w.complete(p.orderID, unitID, tsMs)
	return true
}

// OnCycle is a valid cycle: a fleet order completes when the cycle is in the new fleet, a dump_now when the truck
// dumped at its target, and a next_load takes effect on the first dump end after it was accepted.
func (w *Worker) OnCycle(unitID string, fleetID *string, tsMs int64, dumpGeofenceID *string) {
	if p, ok := w.pendingAssign[unitID]; ok && eqPtr(p.fleetID, fleetID) {
		delete(w.pendingAssign, unitID)
		w.complete(p.orderID, unitID, tsMs)
	}
	if n, ok := w.dumpNow[unitID]; ok && dumpGeofenceID != nil && *dumpGeofenceID == n.geofenceID {
		delete(w.dumpNow, unitID)
		w.complete(n.orderID, unitID, tsMs)
	}
	if d, ok := w.deferred[unitID]; ok && d.kind == mining.OrderNextLoad && tsMs > d.ackTs {
		delete(w.deferred, unitID)
		w.applyNextLoad(unitID, d, tsMs)
	}
}

// OnDumped is a truck that finished dumping (a cycle booked, valid or not): its own dump area (next_dump, dump_now)
// holds for one load only, so it goes back to the fleet's.
func (w *Worker) OnDumped(unitID string) {
	info, ok := w.sc.Units.Get(unitID)
	if !ok || info.DumpGeofenceID == nil || *info.DumpGeofenceID == "" {
		return
	}
	gf := *info.DumpGeofenceID
	w.setDump(unitID, nil)
	w.writer.Enqueue("dump-override-clear", func(ctx context.Context, db dbwriter.DB) error {
		// only while it is still the same area (a later next_dump that took effect is kept)
		if err := clearDumpOverride(ctx, db, unitID, gf); err != nil {
			return err
		}
		w.publishAfterCommit(ctx, assignmentEvent(unitID), unitID)
		return nil
	})
}

// OnLoadState is the unit's load from telemetry. next_dump takes effect at the next load end: empty to loaded after
// it was accepted. A truck loaded when it accepted dumps at the old area first. The first load after a restart is only
// recorded (unknown whether it was empty before).
func (w *Worker) OnLoadState(unitID string, loaded bool, tsMs int64) {
	prev, known := w.lastLoaded[unitID]
	w.lastLoaded[unitID] = loaded
	if !known || prev || !loaded {
		return
	}
	d, ok := w.deferred[unitID]
	if !ok || d.kind != mining.OrderNextDump || tsMs <= d.ackTs {
		return
	}
	delete(w.deferred, unitID)
	w.applyNextDump(unitID, d, tsMs)
}

// OnOrderGone is an order cancelled by the dispatcher (orderID) or replaced by a new order (orderID nil, keep = the
// new order): a waiting next_dump/next_load is dropped. A dump_now whose dump area is already in effect stays tracked
// until the truck dumps there, unless it is cancelled itself.
func (w *Worker) OnOrderGone(unitID string, orderID, keep *int64) {
	if d, ok := w.deferred[unitID]; ok && (keep == nil || d.orderID != *keep) && (orderID == nil || d.orderID == *orderID) {
		delete(w.deferred, unitID)
	}
	if n, ok := w.dumpNow[unitID]; ok && orderID != nil && n.orderID == *orderID {
		delete(w.dumpNow, unitID)
	}
}

// PendingFor is the Assign order of the unit that waits for its moment, ok false when there is none.
func (w *Worker) PendingFor(unitID string) (Pending, bool) {
	if d, ok := w.deferred[unitID]; ok {
		return Pending{d.orderID, d.kind}, true
	}
	if n, ok := w.dumpNow[unitID]; ok {
		return Pending{n.orderID, mining.OrderDumpNow}, true
	}
	return Pending{}, false
}

// track watches an accepted next_dump/next_load/dump_now, unless another order was accepted after it.
func (w *Worker) track(o orderRow, ackTs int64) {
	if last, ok := w.lastAcked[o.UnitID]; ok && last != o.ID {
		return
	}
	gf := targetDump(o.Target)
	switch {
	case o.Kind == mining.OrderNextDump || o.Kind == mining.OrderNextLoad:
		w.deferred[o.UnitID] = deferredOrder{
			orderID: o.ID, kind: o.Kind, ackTs: ackTs, fleetID: o.FleetID, dumpGeofenceID: gf, createdBy: o.CreatedBy,
		}
	case o.Kind == mining.OrderDumpNow && gf != nil && *gf != "":
		w.dumpNow[o.UnitID] = dumpNowWait{o.ID, *gf}
	}
}

// targetDump is `target?.dumpGeofenceId` of an order; nil when missing or not a string.
// shortcut: a non-string value (never written by the api) is treated as missing, where JS would keep it.
func targetDump(raw json.RawMessage) *string {
	var t struct {
		DumpGeofenceID any `json:"dumpGeofenceId"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return nil
	}
	if s, ok := t.DumpGeofenceID.(string); ok {
		return &s
	}
	return nil
}

// setFleet moves the truck to another fleet in memory: its own dump area goes back to the fleet's.
func (w *Worker) setFleet(unitID string, fleetID *string) {
	if info, ok := w.sc.Units.Get(unitID); ok { // Ordered holds values: Get, modify, Set
		info.FleetID, info.DumpGeofenceID = fleetID, nil
		w.sc.Units.Set(unitID, info)
	}
	delete(w.dumpNow, unitID)
}

func (w *Worker) setDump(unitID string, gf *string) {
	if info, ok := w.sc.Units.Get(unitID); ok {
		info.DumpGeofenceID = gf
		w.sc.Units.Set(unitID, info)
	}
}

func assignmentEvent(unitID string) realtime.Event {
	return realtime.Event{Type: "order_updated", Data: AssignmentUpdated{Kind: kindAssignment, UnitID: unitID}}
}

// applyNextDump: the order completes only while still in progress (a cancel that came first wins), in the same
// transaction as the dump area.
func (w *Worker) applyNextDump(unitID string, d deferredOrder, tsMs int64) {
	w.writer.Enqueue("order-next-dump", func(ctx context.Context, db dbwriter.DB) error {
		o, err := completeInProgress(ctx, db, d.orderID, atMs(tsMs))
		if err != nil || o == nil {
			return err
		}
		if err := setDumpOverride(ctx, db, unitID, d.dumpGeofenceID); err != nil {
			return err
		}
		w.setDump(unitID, d.dumpGeofenceID)
		w.publishAfterCommit(ctx, orderEvent(*o), unitID)
		return nil
	})
}

// applyNextLoad is like assign_fleet: the old assignment ends and the new one (fleet dump area) opens.
func (w *Worker) applyNextLoad(unitID string, d deferredOrder, tsMs int64) {
	w.writer.Enqueue("order-next-load", func(ctx context.Context, db dbwriter.DB) error {
		at := atMs(tsMs)
		o, err := completeInProgress(ctx, db, d.orderID, at)
		if err != nil || o == nil {
			return err
		}
		next := orderRow{ID: d.orderID, UnitID: unitID, FleetID: d.fleetID, CreatedBy: d.createdBy}
		if err := reassign(ctx, db, next, at, nil); err != nil {
			return err
		}
		w.setFleet(unitID, d.fleetID)
		w.publishAfterCommit(ctx, orderEvent(*o), unitID)
		w.publishAfterCommit(ctx, assignmentEvent(unitID), unitID)
		return nil
	})
}

// OnFacility is the unit reaching a facility of an order (workshop, fuel station).
func (w *Worker) OnFacility(unitID, facility string, tsMs int64) {
	var kind string
	switch facility {
	case "workshop":
		kind = "go_to_workshop"
	case "fuel_station":
		kind = "refuel"
	default:
		return
	}
	w.writer.Enqueue("order-facility", func(ctx context.Context, db dbwriter.DB) error {
		id, err := facilityOrderID(ctx, db, unitID, kind)
		if err != nil || id == nil {
			return err
		}
		w.complete(*id, unitID, tsMs)
		return nil
	})
}

func (w *Worker) complete(orderID int64, unitID string, tsMs int64) {
	w.writer.Enqueue("order-complete", func(ctx context.Context, db dbwriter.DB) error {
		o, err := completeOrder(ctx, db, orderID, atMs(tsMs))
		if err != nil || o == nil {
			return err
		}
		w.publishAfterCommit(ctx, orderEvent(*o), unitID)
		return nil
	})
}

// ReloadFleets re-reads the fleets (activated or deactivated from the web): a full sync, deleted fleets leave the map.
func (w *Worker) ReloadFleets(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := sitectx.LoadFleets(ctx, w.pool)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, f := range rows {
		ids[f.ID] = true
	}
	w.sc.Fleets.Each(func(id string, _ sitectx.FleetInfo) { // Each walks a key snapshot, like [...keys()]
		if !ids[id] {
			w.sc.Fleets.Delete(id)
		}
	})
	for _, f := range rows {
		w.sc.Fleets.Set(f.ID, f)
	}
	return nil
}

// Snapshots are the fleets for the suggestion: actual trucks without those waiting to move and without broken-down
// or maintenance ones (not counted, not suggested). A fleet whose loader is broken down or in maintenance is inactive.
func (w *Worker) Snapshots() []mining.FleetSnapshot {
	trucksBy := map[string][]string{}
	w.sc.Units.Each(func(_ string, u sitectx.UnitInfo) {
		if !mining.IsHauler(u.Cls) || u.FleetID == nil || *u.FleetID == "" {
			return
		}
		// a truck that still has a fleet order is not counted yet
		if p, ok := w.pendingAssign[u.ID]; ok && !eqPtr(p.fleetID, u.FleetID) {
			return
		}
		trucksBy[*u.FleetID] = append(trucksBy[*u.FleetID], u.ID)
	})
	snapshots := []mining.FleetSnapshot{}
	w.sc.Fleets.Each(func(_ string, f sitectx.FleetInfo) {
		ids := slices.Clone(trucksBy[f.ID])
		slices.Sort(ids) // shortcut: byte order equals JS sort (UTF-16) for the ASCII unit ids
		working, _ := mining.SplitWorkingTrucks(ids, w.statusOf)
		truckModel := f.Calibration.TruckModel
		// fleet keyed on a front (no excavator): every truck model may move here as long as the material matches
		var accepts []string
		if f.LoaderUnitID != nil {
			if loader, ok := w.sc.Units.Get(*f.LoaderUnitID); ok {
				accepts = passModels(loader.Specs.Passes)
			}
		}
		movable := slices.Clone(working)
		slices.Reverse(movable) // the last truck by code moves first (dispatch board convention)
		snapshots = append(snapshots, mining.FleetSnapshot{
			FleetLoadParams: mining.FleetLoadParams{
				Trucks: float64(len(working)), LoadMin: f.Calibration.LoadMin, CycleMinNoQueue: f.Calibration.CycleTimeMinNoQueue,
				Payload: w.sc.PayloadFor(truckModel, f.MaterialCode, w.log),
			},
			ID:                 f.ID,
			MovableTruckIDs:    movable,
			TruckModel:         truckModel,
			AcceptsTruckModels: accepts,
			Material:           f.MaterialCode,
			Active:             f.IsActive && (f.LoaderUnitID == nil || !mining.IsOutOfService(w.statusOf(*f.LoaderUnitID))),
		})
	})
	return snapshots
}

// passModels is Object.keys(specs.passes ?? {}): the truck models a loader accepts (order does not matter, only includes).
// shortcut: a non-object passes (array, string) gives no models where JS lists its indices; specs.passes is always an object.
func passModels(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return []string{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func figures(f mining.FleetFigures) Figures {
	return Figures{jsjson.Num(f.MF), jsjson.Num(f.ProdPerHour), jsjson.Num(f.QueueMin), jsjson.Num(f.HangMin)}
}

// Evaluate runs the dispatch suggestion at most every 60 s of site time. The planning figures use the fleet calibration
// (load time and cycle time without queue) with the actual truck count. The same suggestion is not made twice.
func (w *Worker) Evaluate(nowMs int64) {
	if nowMs-w.lastEval < evalEveryMs {
		return
	}
	w.lastEval = nowMs
	s := mining.SuggestRebalance(w.Snapshots(), mining.DefaultRebalanceOptions)
	w.writer.Enqueue("suggestion", func(ctx context.Context, db dbwriter.DB) error {
		return w.suggest(ctx, db, s, nowMs)
	})
}

func sortedJoin(ids []string) string {
	c := slices.Clone(ids)
	slices.Sort(c)
	return strings.Join(c, ",")
}

// sameOpen is the open suggestion equal to s (same fleets and units), nil when there is none.
func sameOpen(open []openSuggestion, s *mining.RebalanceSuggestion, units []string) *int64 {
	if s == nil {
		return nil
	}
	for _, o := range open {
		if eqPtr(o.FromFleetID, &s.FromFleetID) && eqPtr(o.ToFleetID, &s.ToFleetID) &&
			sortedJoin(o.UnitIDs) == strings.Join(units, ",") {
			return &o.ID
		}
	}
	return nil
}

func (w *Worker) suggest(ctx context.Context, db dbwriter.DB, s *mining.RebalanceSuggestion, nowMs int64) error {
	now := atMs(nowMs)
	open, err := openSuggestions(ctx, db)
	if err != nil {
		return err
	}
	units := []string{}
	if s != nil {
		units = slices.Clone(s.UnitIDs)
		slices.Sort(units)
	}
	same := sameOpen(open, s, units)
	// old suggestions that no longer apply expire
	for _, o := range open {
		if same != nil && o.ID == *same {
			continue
		}
		// only while still open: the dispatcher may approve between the SELECT and this UPDATE
		ok, err := expireSuggestion(ctx, db, o.ID, now)
		if err != nil {
			return err
		}
		if ok {
			w.publishAfterCommit(ctx, realtime.Event{Type: "suggestion", Data: SuggestionExpired{ID: o.ID, Status: "expired"}}, "")
		}
	}
	if s == nil || same != nil {
		return nil
	}
	return w.create(ctx, db, s, units, now)
}

// create stores a new suggestion with its alert and publishes both (alert first).
func (w *Worker) create(ctx context.Context, db dbwriter.DB, s *mining.RebalanceSuggestion, units []string, now time.Time) error {
	fromName, toName := s.FromFleetID, s.ToFleetID
	if from, ok := w.sc.Fleets.Get(s.FromFleetID); ok {
		fromName = from.Name
	}
	unit := defaultUnit
	if to, ok := w.sc.Fleets.Get(s.ToFleetID); ok {
		toName = to.Name
		if m, ok := w.sc.Materials.Get(to.MaterialCode); ok {
			unit = mining.UnitLabel(m.Unit)
		}
	}
	moved := strings.Join(units, " & ")
	reason := "Pindahkan " + moved + " dari " + fromName + " ke " + toName + ". " +
		"Antri " + fromName + " " + format.Number(i18n.LocaleID, s.Before.From.QueueMin, 1) + " jadi " +
		format.Number(i18n.LocaleID, s.After.From.QueueMin, 1) + " mnt/rit, " +
		"produksi naik ~" + format.Number(i18n.LocaleID, s.GainPerHour, 0) + " " + unit + "/jam."
	expected := Expected{
		GainPerHour: jsjson.Num(s.GainPerHour), GainPerShift: jsjson.Num(s.GainPerHour * shiftHours), Unit: unit,
	}
	expected.Before.Set(s.FromFleetID, figures(s.Before.From))
	expected.Before.Set(s.ToFleetID, figures(s.Before.To))
	expected.After.Set(s.FromFleetID, figures(s.After.From))
	expected.After.Set(s.ToFleetID, figures(s.After.To))
	body, err := jsjson.Marshal(expected) // sql.json is JSON.stringify
	if err != nil {
		return err
	}
	id, err := insertSuggestion(ctx, db, now, s, units, reason, body)
	if err != nil {
		return err
	}
	refTable := "dispatch_suggestion"
	a, err := alert.Insert(ctx, db, alert.New{
		Type: "dispatch_suggestion", Severity: "info", RefTable: &refTable, RefID: &id,
		Title: "Saran dispatch: " + moved + " ke " + toName, Message: &reason, TargetRoles: []string{"dispatcher"}, CreatedAt: now,
	})
	if err != nil {
		return err
	}
	w.publishAfterCommit(ctx, realtime.Event{Type: "alert", Data: a}, "")
	w.publishAfterCommit(ctx, realtime.Event{Type: "suggestion", Data: SuggestionOpen{
		ID: id, Status: "open", Reason: reason, UnitIDs: units, FromFleetID: s.FromFleetID, ToFleetID: s.ToFleetID, Expected: expected,
	}}, "")
	return nil
}

// ResetFromDB is the demo reset: reload the truck assignments from the database and forget waiting orders.
func (w *Worker) ResetFromDB(ctx context.Context) error {
	clear(w.pendingAssign)
	clear(w.pendingArrival)
	clear(w.lastAcked)
	clear(w.deferred)
	clear(w.dumpNow)
	clear(w.lastLoaded)
	if err := w.ReloadFleets(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := openAssignments(ctx, w.pool)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if u, ok := w.sc.Units.Get(r.UnitID); ok {
			u.FleetID, u.DumpGeofenceID = r.FleetID, r.DumpGeofenceID
			w.sc.Units.Set(r.UnitID, u)
		}
	}
	return nil
}

// ForceEvaluate makes the next Evaluate run at once (scenario SCN-05).
func (w *Worker) ForceEvaluate() { w.lastEval = 0 }
