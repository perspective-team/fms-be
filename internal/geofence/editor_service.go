package geofence

// The Site Editor for geofences (M:geofences/geofences.service.ts): draw an area (a work area gets its destination box
// from the road that enters it), change it (stale form, fleet guards, stop point and the fleets whose routes follow
// it), rebuild the destination box from the road, delete an editor area. Writes run in one transaction; the worker and
// every screen are told after the commit (announce). The old code does not reset the road graph here: a geofence edit
// does not change the roads.

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

const (
	editorTxTimeout = 10 * time.Second
	// announceTimeout is afterCommit's `ms`: the rows are saved, so Redis may hold the request for 1 s at most.
	announceTimeout = time.Second
	// destinationMaxGapM is DESTINATION_MAX_GAP_M: the farthest a destination box may lie from its work area (m).
	destinationMaxGapM = 30
	sourceEditor       = "editor"
	nodeManualKey      = "nodeManual"

	// keys of geofence.props for the request material and the loading time of a front
	keyUrgentSince = "urgentSince"
	keyPropTarget  = "target"
	keyClosedBy    = "closedBy"
	keyClosedAt    = "closedAt"
	keyPropLoadMin = "load_min"
	// followMinShift: a centroid shift under ~1 m (degrees; a new shape, a turn) does not move the road
	followMinShift = 1e-5

	auditCreate  = "geofence_create"
	auditUpdate  = "geofence_update"
	auditDelete  = "geofence_delete"
	auditRebuild = "geofence_destination_rebuild"
)

// msgInvalid is INVALID: `localized(...)` of a string returns the string, so the old answer is Indonesian in both
// languages (copied).
const msgInvalid = "Bentuk geofence tidak valid (garisnya saling silang). Geser titik sampai tidak ada yang menyilang."

// workTypes are the areas that may have a destination box (WORK): front and processor.
func isWork(t string) bool { return t == typeLoading || t == typeDumping }

// Fleets is what the editor needs of the Setting fleet (fleet.Service).
type Fleets interface {
	ActiveFleetsAtArea(ctx context.Context, db fleet.DBTX, g *geo.RoadGraph, geofenceID string, nodeID *string) ([]fleet.AreaFleet, error)
	RefreshFleetRoutes(ctx context.Context, fleetIDs []string, actor string) fleet.RefreshResult
}

// EditorService is the geofence editor. Safe for concurrent use.
type EditorService struct {
	pool   *pgxpool.Pool
	rdb    redis.Cmdable
	roads  *road.EditorService
	fleets Fleets
}

// NewEditorService returns the editor on the pool; roads is the road editor (its graph cache, and the road changes a
// work area makes: a stop point that follows its area, a road split under an area placed in the middle of it).
func NewEditorService(pool *pgxpool.Pool, rdb redis.Cmdable, roads *road.EditorService, fleets Fleets) *EditorService {
	return &EditorService{pool: pool, rdb: rdb, roads: roads, fleets: fleets}
}

func (s *EditorService) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, editorTxTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// List is the list of the editor: every geofence, inactive ones too, and the progress of each request material.
func (s *EditorService) List(ctx context.Context) ([]editorRow, map[string]mining.UrgentProgress, error) {
	rows, err := editorList(ctx, s.pool)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, r := range rows {
		if isUrgent(propsOf(r.Props)) {
			ids = append(ids, r.ID)
		}
	}
	progress, err := urgentProgress(ctx, s.pool, ids)
	if err != nil {
		return nil, nil, err
	}
	return rows, progress, nil
}

type siteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// announce tells the worker (evt:ops geofence_changed, reload without restart) and every screen (ui:events
// site_changed geofence). Like afterCommit it waits 1 s at most and only logs a failure: the rows are saved. The
// request ctx is not used for Redis (it may end with the response).
func (s *EditorService) announce(ctx context.Context, id, actor string) {
	ctx = context.WithoutCancel(ctx)
	_, err := redisx.Race(ctx, announceTimeout, func(ctx context.Context) (struct{}, error) {
		ev := realtime.OpsGeofenceChanged{
			OpsBase:    realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: "geofence_changed"},
			GeofenceID: id,
		}
		if err := realtime.PublishOps(ctx, s.rdb, ev); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, realtime.Publish(ctx, s.rdb, realtime.Event{Type: "site_changed", Data: siteChanged{Kind: "geofence", ID: id}}, "")
	})
	if err != nil {
		slog.WarnContext(ctx, "kabar geofence gagal, data sudah tersimpan", "err", err)
	}
}

// checkFields: the linked excavator is for a front only.
func checkFields(ctx context.Context, typ string, loader *string) error {
	if typ != "" && typ != typeLoading && loader != nil && *loader != "" {
		return apperr.BadRequest(i18n.Tr(ctx, "Excavator terkait hanya untuk front loading. Kosongkan excavator atau ganti tipe."))
	}
	return nil
}

// checkMaterial: the material code must be in the material master (otherwise the FK makes a 500).
func checkMaterial(ctx context.Context, tx pgx.Tx, code *string) error {
	if code == nil || *code == "" {
		return nil
	}
	ok, err := materialExists(ctx, tx, *code)
	if err != nil || ok {
		return err
	}
	return apperr.New(apperr.CodeMaterialUnknown,
		i18n.Tr(ctx, "Material {0} tidak ada. Muat ulang halaman lalu pilih material dari daftar.", *code), nil)
}

func checkPolygon(ctx context.Context, tx pgx.Tx, geometry []byte) error {
	ok, err := isValidPolygon(ctx, tx, geometry)
	if err != nil || ok {
		return err
	}
	return apperr.BadRequest(msgInvalid)
}

func destinationParentError(ctx context.Context) error {
	return apperr.New(apperr.CodeDestinationParent,
		i18n.Tr(ctx, "Kotak antrean hanya untuk front loading atau dumping point. Pilih area kerja dulu."), nil)
}

// fit cuts the part of a destination box that covers its work area; refused when nothing is left, it covers another
// work area, or it lies too far.
func fit(ctx context.Context, tx pgx.Tx, geometry []byte, parentID string) (json.RawMessage, error) {
	f, err := fitDestination(ctx, tx, geometry, parentID)
	switch {
	case err != nil:
		return nil, err
	case f.Geometry == nil:
		return nil, apperr.New(apperr.CodeDestinationEmpty,
			i18n.Tr(ctx, "Kotak antrean habis tertimpa area kerja. Gambar kotak di jalan masuk, di luar area."), nil)
	case f.Overlaps:
		return nil, apperr.New(apperr.CodeDestinationOverlap,
			i18n.Tr(ctx, "Kotak antrean menimpa area kerja lain. Perkecil atau geser kotak."), nil)
	case f.GapM > destinationMaxGapM:
		return nil, apperr.New(apperr.CodeDestinationTooFar,
			i18n.Tr(ctx, "Kotak antrean lebih dari 30 m dari area kerjanya. Geser kotak sampai menempel area."), nil)
	}
	return f.Geometry, nil
}

// Created is the answer of create: DestinationID is set (to a box id or JSON null) only for a work area.
type Created struct {
	ID            string
	DestinationID json.RawMessage
}

// Create is create.
func (s *EditorService) Create(ctx context.Context, in CreateInput, actor string) (Created, error) {
	if err := checkFields(ctx, in.Type, in.LoaderUnitID); err != nil {
		return Created{}, err
	}
	geometry, err := json.Marshal(in.Geometry)
	if err != nil {
		return Created{}, err
	}
	var out Created
	var splitRoads []string // segments split because the area sits in the middle of a road (told after the commit)
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := checkMaterial(ctx, tx, in.MaterialCode); err != nil {
			return err
		}
		if err := checkPolygon(ctx, tx, geometry); err != nil {
			return err
		}
		if in.Type == typeDestination {
			r, err := s.createDestination(ctx, tx, in, geometry, actor)
			out = r
			return err
		}
		r, split, err := s.createArea(ctx, tx, in, geometry, actor)
		out, splitRoads = r, split
		return err
	})
	if err != nil {
		return Created{}, err
	}
	if len(splitRoads) > 0 {
		s.roads.Announce(ctx, splitRoads, actor)
	}
	s.announce(ctx, out.ID, actor)
	return out, nil
}

// createProps are the props of a new area: source, shape, the request material and the load time of a front.
func (s *EditorService) createProps(ctx context.Context, in CreateInput) ([]byte, error) {
	pm := map[string]any{"source": sourceEditor, keyShape: in.Shape}
	if in.Urgent {
		pm[keyUrgent], pm[keyUrgentSince] = true, jsjson.ISO(siteclock.Now(ctx, s.rdb))
		if in.UrgentTarget != nil {
			pm[keyPropTarget] = in.UrgentTarget
		}
	}
	if in.Type == typeLoading && in.LoadMin != nil {
		pm[keyPropLoadMin] = in.LoadMin
	}
	return json.Marshal(pm)
}

// createArea is create of every type but a destination box; it also gives the segments split for the area.
func (s *EditorService) createArea(ctx context.Context, tx pgx.Tx, in CreateInput, geometry []byte, actor string) (Created, []string, error) {
	id, err := nextID(ctx, tx, idPrefix[in.Type])
	if err != nil {
		return Created{}, nil, err
	}
	props, err := s.createProps(ctx, in)
	if err != nil {
		return Created{}, nil, err
	}
	if err := insert(ctx, tx, insertParams{
		ID: id, Name: in.Name, Type: in.Type, ParentID: in.ParentID, SpeedLimitKmh: in.SpeedLimitKmh,
		MaterialCode: in.MaterialCode, LoaderUnitID: in.LoaderUnitID, IsActive: in.IsActive, Props: props,
		Geometry: string(geometry), Actor: &actor,
	}); err != nil {
		return Created{}, nil, err
	}
	// loading/dumping area: nearest road node, so the worker can record loads and dumps in the new area. No node
	// but a road runs through the area (placed in the middle of a road): a new node is made there
	auto, err := fillGeofenceNode(ctx, tx, id)
	if err != nil {
		return Created{}, nil, err
	}
	var splitRoads []string
	if isWork(in.Type) && auto == nil {
		made, err := s.ensureRoadNode(ctx, tx, id, in.Type, in.Name, actor)
		if err != nil {
			return Created{}, nil, err
		}
		if made != nil {
			splitRoads = made.segments
		}
	}
	if err := audit(ctx, tx, actor, auditCreate, id, map[string]any{keyName: in.Name, keyType: in.Type}); err != nil {
		return Created{}, nil, err
	}
	out := Created{ID: id}
	// a request material gets no box: no queue, the arrival is read from its circle
	if !isWork(in.Type) || in.Urgent {
		return out, splitRoads, nil
	}
	// a new work area gets its destination box from the road that enters it at once (null: no road crosses it)
	dest, err := upsertDestinationBox(ctx, tx, id)
	if err != nil {
		return Created{}, nil, err
	}
	out.DestinationID, err = json.Marshal(dest)
	return out, splitRoads, err
}

// roadNodeMinGapM is ROAD_NODE_MIN_GAP_M: a new loading/dump point closer than this to an end of its segment is not
// made (m).
const roadNodeMinGapM = 5

type madeNode struct {
	nodeID   string
	segments []string
}

// ensureRoadNode: a front or processor placed in the middle of a road (no road node inside or <= 20 m). The segment
// through the area is split at the point nearest the area's centroid, the new node is its loading/dump point and
// becomes the stop point (not pinned: the system chose it). nil when no road runs through the area.
func (s *EditorService) ensureRoadNode(ctx context.Context, tx pgx.Tx, id, typ, name, actor string) (*madeNode, error) {
	r, err := roadThroughArea(ctx, tx, id)
	if err != nil || r == nil || r.AtM < roadNodeMinGapM || r.AtM > r.LengthM-roadNodeMinGapM {
		return nil, err
	}
	if err := s.roads.LockIDs(ctx, tx); err != nil {
		return nil, err
	}
	kind := "dump_point"
	if typ == typeLoading {
		kind = "loading_point"
	}
	nodeID, newEdgeID, err := s.roads.SplitSegment(ctx, tx, r.EdgeID, r.AtM, name, actor, kind)
	if err != nil {
		return nil, err
	}
	ok, err := pinNode(ctx, tx, id, nodeID)
	if err != nil || !ok {
		return nil, err
	}
	if err := unpinNode(ctx, tx, id); err != nil {
		return nil, err
	}
	return &madeNode{nodeID: nodeID, segments: []string{r.EdgeID, newEdgeID}}, nil
}

// createDestination is the destination branch of create: a box drawn by hand for a work area without one.
func (s *EditorService) createDestination(ctx context.Context, tx pgx.Tx, in CreateInput, geometry []byte, actor string) (Created, error) {
	parentID := *in.ParentID // the schema refine: a destination has a parent
	parent, err := parentOf(ctx, tx, parentID)
	if err != nil {
		return Created{}, err
	}
	if parent == nil || !isWork(parent.Type) {
		return Created{}, destinationParentError(ctx)
	}
	has, err := hasDestination(ctx, tx, parentID)
	if err != nil {
		return Created{}, err
	}
	if has {
		return Created{}, apperr.New(apperr.CodeDestinationExists,
			i18n.Tr(ctx, "Area ini sudah punya kotak antrean. Ubah bentuknya atau buat ulang dari jalan masuk."), nil)
	}
	fitted, err := fit(ctx, tx, geometry, parentID)
	if err != nil {
		return Created{}, err
	}
	id := destinationIDFor(parentID)
	if err := insert(ctx, tx, insertParams{
		ID: id, Name: in.Name, Type: in.Type, ParentID: &parentID, IsActive: in.IsActive,
		Props: json.RawMessage(`{"source":"editor"}`), Geometry: string(fitted), Actor: &actor,
	}); err != nil {
		return Created{}, err
	}
	data := map[string]any{keyName: in.Name, keyType: in.Type, "parentId": parentID}
	return Created{ID: id}, audit(ctx, tx, actor, auditCreate, id, data)
}

// RebuildDestination is rebuildDestination ("Buat ulang dari jalan masuk"): the box of a work area from the road again.
func (s *EditorService) RebuildDestination(ctx context.Context, parentID, actor string) (string, error) {
	var id string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		parent, err := parentOf(ctx, tx, parentID)
		switch {
		case err != nil:
			return err
		case parent == nil:
			return apperr.NotFound(ctx, "Geofence")
		case !isWork(parent.Type):
			return destinationParentError(ctx)
		}
		dest, err := upsertDestinationBox(ctx, tx, parentID)
		if err != nil {
			return err
		}
		if dest == nil {
			return apperr.New(apperr.CodeDestinationNoRoad,
				i18n.Tr(ctx, "Belum ada jalan yang memotong batas area ini. Gambar kotak antrean manual."), nil)
		}
		id = *dest
		return audit(ctx, tx, actor, auditRebuild, id, map[string]any{"parentId": parentID})
	})
	if err != nil {
		return "", err
	}
	s.announce(ctx, id, actor)
	return id, nil
}

// Updated is the answer of update; Fleets is nil when no fleet route followed the stop point.
type Updated struct {
	ID        string
	UpdatedAt time.Time
	Fleets    *fleet.RefreshResult
}

func eqPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// jsonTrue is the JSON text of `true` in a props value.
const jsonTrue = "true"

// isUrgent is `props.urgent === true`: the area is a request material.
func isUrgent(props map[string]json.RawMessage) bool { return string(props[keyUrgent]) == jsonTrue }

// loadMinOf is `typeof props.load_min === 'number' ? props.load_min : null`.
func loadMinOf(props map[string]json.RawMessage) *jsjson.Num {
	var f float64
	if json.Unmarshal(props[keyPropLoadMin], &f) != nil {
		return nil
	}
	n := jsjson.Num(f)
	return &n
}

// props reads the props jsonb as an object (anything else is {} like `{...value}`).
func propsOf(raw []byte) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

// Update is update.
func (s *EditorService) Update(ctx context.Context, id string, p UpdateInput, actor string) (Updated, error) {
	// the road graph before the transaction (the new stop point is checked against it inside)
	var graph *geo.RoadGraph
	if p.NodeID.Set || p.Geometry != nil || p.Type != nil {
		g, err := s.roads.Graph(ctx)
		if err != nil {
			return Updated{}, err
		}
		graph = g
	}
	var r updateResult
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r = updateResult{}
		return s.update(ctx, tx, id, &p, graph, actor, &r)
	})
	if err != nil {
		return Updated{}, err
	}
	s.announce(ctx, id, actor)
	if roads := append(append([]string{}, r.movedRoads...), r.splitRoads...); len(roads) > 0 {
		s.roads.Announce(ctx, roads, actor)
	}
	refresh := r.refresh
	out := Updated{ID: id, UpdatedAt: r.at}
	if len(refresh) > 0 {
		// the fleet routes go the Setting fleet way: worker (fleet_changed), simulator (fleets_changed), truck orders
		// (after the commit: a client that leaves must not stop it half way, like the old awaited call)
		r := s.fleets.RefreshFleetRoutes(context.WithoutCancel(ctx), refresh, actor)
		out.Fleets = &r
	}
	return out, nil
}

type updateResult struct {
	at         time.Time
	refresh    []string // active fleets whose routes or calibration are calculated again after the commit
	movedRoads []string // segments whose end moved with the stop point of the area (told after the commit)
	splitRoads []string // segments split because the area moved to the middle of a road (told after the commit)
}

func (s *EditorService) update(ctx context.Context, tx pgx.Tx, id string, p *UpdateInput, graph *geo.RoadGraph, actor string, r *updateResult) error {
	cur, err := currentFor(ctx, tx, id, p.ExpectUpdatedAt)
	if err != nil {
		return err
	}
	geometry, err := updateGeometry(ctx, tx, cur, p)
	if err != nil {
		return err
	}
	work, err := s.checkUpdate(ctx, tx, cur, p)
	if err != nil {
		return err
	}
	typ := cur.Type
	if p.Type != nil {
		typ = *p.Type
	}
	curProps := propsOf(cur.Props)
	urg, err := checkUrgent(ctx, cur, curProps, p, typ)
	if err != nil {
		return err
	}
	props, loadMinChanged, err := s.newProps(ctx, curProps, p, geometry != nil, typ, urg)
	if err != nil {
		return err
	}
	follow, err := s.followNode(ctx, tx, cur, p, geometry != nil)
	if err != nil {
		return err
	}
	row, err := s.write(ctx, tx, cur, p, geometry, props)
	if err != nil {
		return err
	}
	if err := followDestination(ctx, tx, cur, curProps, typ, urg.on, geometry); err != nil {
		return err
	}
	if follow != nil {
		if r.movedRoads, err = s.followStopPoint(ctx, tx, cur, *follow, p.ConfirmRouteChange, actor); err != nil {
			return err
		}
	}
	r.at = cur.UpdatedAt
	if row != nil {
		r.at = row.UpdatedAt
	}
	return s.updateNode(ctx, tx, cur, p, graph, updateStep{work: work, typ: typ, loadMinChanged: loadMinChanged}, actor, r)
}

// updateStep is what the first half of update found out for the second.
type updateStep struct {
	work           bool
	typ            string
	loadMinChanged bool
}

// updateNode is the second half of update: the stop point, the fleet routes it moves, the fleets whose calibration
// follows the loading time, and the audit row.
func (s *EditorService) updateNode(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, graph *geo.RoadGraph, st updateStep, actor string, r *updateResult) error {
	id, work, loadMinChanged := cur.ID, st.work, st.loadMinChanged
	node, err := s.stopPoint(ctx, tx, cur, p, work, st.typ, actor, r)
	if err != nil {
		return err
	}
	if work && !eqPtr(node, cur.NodeID) && graph != nil {
		if err := s.guardRoutes(ctx, tx, graph, id, node, p.ConfirmRouteChange, r); err != nil {
			return err
		}
	}
	// the loading time changed: the calibration of the active fleets at this front is calculated again (same routes,
	// the trucks get no order)
	if loadMinChanged {
		if err := addFrontFleets(ctx, tx, id, r); err != nil {
			return err
		}
	}
	data := map[string]any{"fields": p.Keys}
	if !eqPtr(node, cur.NodeID) {
		data["node"] = map[string]*string{"from": cur.NodeID, "to": node}
	}
	return audit(ctx, tx, actor, auditUpdate, id, data)
}

// followNode is the stop point that may follow a moved work area (nil: it stays), checked against the OLD shape
// (before the update): not when the area keeps its shape, has no stop point, or moveRoadEnd is false.
func (s *EditorService) followNode(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, geometry bool) (*geo.LonLat, error) {
	if !isWork(cur.Type) || !geometry || !truthy(cur.NodeID) || (p.MoveRoadEnd != nil && !*p.MoveRoadEnd) {
		return nil, nil
	}
	if err := s.roads.LockIDs(ctx, tx); err != nil {
		return nil, err
	}
	lon, lat, ok, err := movableStopNode(ctx, tx, *cur.NodeID, cur.ID)
	if err != nil || !ok {
		return nil, err
	}
	return &geo.LonLat{lon, lat}, nil
}

// guardRoutes is the route check of a new stop point; a segment split on the way means the old graph does not know the
// new node, so it is read again inside the transaction.
func (s *EditorService) guardRoutes(ctx context.Context, tx pgx.Tx, graph *geo.RoadGraph, id string, node *string, confirm bool, r *updateResult) error {
	if len(r.splitRoads) > 0 {
		g, err := s.roads.BuildGraph(ctx, tx)
		if err != nil {
			return err
		}
		graph = g
	}
	refresh, err := s.routeGuard(ctx, tx, graph, id, node, confirm)
	r.refresh = refresh
	return err
}

// addFrontFleets adds the active fleets at front id to the fleets refreshed after the commit (`new Set`, in order).
func addFrontFleets(ctx context.Context, tx pgx.Tx, id string, r *updateResult) error {
	ids, err := activeFleetIDsAtFront(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, f := range ids {
		if !slices.Contains(r.refresh, f) {
			r.refresh = append(r.refresh, f)
		}
	}
	return nil
}

// truthy is a JS truthy string pointer (not null, not "").
func truthy(s *string) bool { return s != nil && *s != "" }

// urgentState is the request material after the patch: on, changed (switched on or off), restart (the target count
// starts from zero again: switched on, or active again after a close).
type urgentState struct{ on, changed, restart bool }

// checkUrgent: a request material is a processor only, needs a material (its trips count in the normal production),
// and only a request material has a target.
func checkUrgent(ctx context.Context, cur *current, curProps map[string]json.RawMessage, p *UpdateInput, typ string) (urgentState, error) {
	was := isUrgent(curProps)
	st := urgentState{on: was}
	if p.Urgent != nil {
		st.on = *p.Urgent
	}
	material := cur.MaterialCode // `patch.materialCode ?? cur.materialCode`: a sent null keeps the current one
	if p.MaterialCode.Val != nil {
		material = p.MaterialCode.Val
	}
	switch {
	case st.on && typ != typeDumping:
		return st, apperr.New(apperr.CodeUrgentType,
			i18n.Tr(ctx, "Request material hanya untuk dumping point. Ganti tipe area dulu."), nil)
	case st.on && material == nil:
		return st, apperr.New(apperr.CodeUrgentMaterial,
			i18n.Tr(ctx, "Request material wajib punya material. Pilih material dulu."), nil)
	case !st.on && p.UrgentTarget.Val != nil:
		return st, apperr.New(apperr.CodeUrgentTarget,
			i18n.Tr(ctx, "Target hanya untuk request material. Nyalakan Request material dulu."), nil)
	}
	st.changed = p.Urgent != nil && *p.Urgent != was
	st.restart = st.on && (st.changed || (p.IsActive != nil && *p.IsActive && !cur.IsActive))
	return st, nil
}

// jsTruthy is the JS truthiness of a JSON value (a missing key is undefined).
func jsTruthy(raw json.RawMessage) bool {
	switch string(raw) {
	case "", jsonNull, "false", `""`:
		return false
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f != 0
	}
	return true
}

// urgentPropsOf is urgentPropsOf: switched off drops the target, the start time and the close mark; switched on (or
// active again) gets a new start time; a sent target replaces (or, null, removes) the old one.
func urgentPropsOf(props map[string]json.RawMessage, st urgentState, target Opt[Target], now string) (map[string]json.RawMessage, error) {
	out := maps.Clone(props)
	for _, k := range []string{keyPropTarget, keyUrgentSince, keyClosedBy, keyClosedAt} {
		delete(out, k)
	}
	if !st.on {
		return out, nil
	}
	if since := props[keyUrgentSince]; st.restart || !jsTruthy(since) {
		out[keyUrgentSince] = jsonString(now)
	} else {
		out[keyUrgentSince] = since
	}
	t := props[keyPropTarget]
	if target.Set {
		t = nil
		if target.Val != nil {
			raw, err := json.Marshal(target.Val)
			if err != nil {
				return nil, err
			}
			t = raw
		}
	}
	if jsTruthy(t) {
		out[keyPropTarget] = t
	}
	if !st.restart { // `{closedBy: props.closedBy, ...}`: an undefined value is not written
		for _, k := range []string{keyClosedBy, keyClosedAt} {
			if v, ok := props[k]; ok {
				out[k] = v
			}
		}
	}
	return out, nil
}

func jsonString(s string) json.RawMessage {
	raw, _ := json.Marshal(s) //nolint:errchkjson // a string always marshals
	return raw
}

// newProps is the props the update writes (nil: keep them) and whether the loading time of a front changed. Shape and
// request material are rewritten when the shape, the request or its target changed; the loading time of a front (null:
// back to the default).
func (s *EditorService) newProps(ctx context.Context, curProps map[string]json.RawMessage, p *UpdateInput, geometry bool, typ string, st urgentState) (map[string]json.RawMessage, bool, error) {
	shapeChanged := geometry || p.Shape != nil
	var props map[string]json.RawMessage
	if shapeChanged || st.changed || st.restart || p.UrgentTarget.Set {
		base := maps.Clone(curProps)
		if shapeChanged {
			sh := Shape{Kind: shapePoly}
			if p.Shape != nil {
				sh = *p.Shape
			}
			raw, err := json.Marshal(sh)
			if err != nil {
				return nil, false, err
			}
			base[keyShape] = raw
		}
		if p.Urgent != nil {
			base[keyUrgent] = json.RawMessage(strconv.FormatBool(*p.Urgent))
		}
		var err error
		if props, err = urgentPropsOf(base, st, p.UrgentTarget, jsjson.ISO(siteclock.Now(ctx, s.rdb))); err != nil {
			return nil, false, err
		}
	}
	changed := typ == typeLoading && p.LoadMin.Set && !sameLoadMin(curProps[keyPropLoadMin], p.LoadMin.Val)
	if !changed {
		return props, false, nil
	}
	props, err := withLoadMin(props, curProps, p.LoadMin.Val)
	return props, true, err
}

// withLoadMin is props (curProps when nil) with load_min set to v, or removed for null.
func withLoadMin(props, curProps map[string]json.RawMessage, v *jsjson.Num) (map[string]json.RawMessage, error) {
	if props == nil {
		props = maps.Clone(curProps)
	}
	delete(props, keyPropLoadMin)
	if v == nil {
		return props, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	props[keyPropLoadMin] = raw
	return props, nil
}

// sameLoadMin is `(cur.props.load_min ?? null) === patch.loadMin`.
func sameLoadMin(stored json.RawMessage, sent *jsjson.Num) bool {
	if len(stored) == 0 || string(stored) == jsonNull {
		return sent == nil
	}
	var f float64
	if sent == nil || json.Unmarshal(stored, &f) != nil {
		return false
	}
	return f == float64(*sent)
}

// followStopPoint: a work area moved, so the loading/dump point at the end of its road moves as far as the centroid
// (like dragging a way point). Under ~1 m (a new shape, a turn) the road stays. An active fleet route through it needs
// confirmRouteChange (409). It returns the segments that changed.
func (s *EditorService) followStopPoint(ctx context.Context, tx pgx.Tx, cur *current, from geo.LonLat, confirm bool, actor string) ([]string, error) {
	lon, lat, ok, err := centroidOf(ctx, tx, cur.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		lon, lat = cur.CentroidLon, cur.CentroidLat
	}
	dLon, dLat := lon-cur.CentroidLon, lat-cur.CentroidLat
	if jsmath.Hypot(dLon, dLat) <= followMinShift {
		return nil, nil
	}
	nodeID := *cur.NodeID
	node, err := s.roads.NodeForUpdate(ctx, tx, nodeID)
	if err != nil || node == nil {
		return nil, err
	}
	segs, fleet, err := s.roads.NodeRouteUse(ctx, tx, nodeID)
	if err != nil {
		return nil, err
	}
	if fleet != "" && !confirm {
		return nil, apperr.New(apperr.CodeGeofenceRouteConfirm, i18n.Tr(ctx,
			"Ujung jalan di titik {0} ikut digeser bersama area, dan dipakai rute fleet aktif {1}. Konfirmasi dulu sebelum menyimpan.",
			nodeID, fleet), nil)
	}
	to := geo.LonLat{from[0] + dLon, from[1] + dLat}
	if err := s.roads.MoveNodeTx(ctx, tx, nodeID, to, node.Props, segs); err != nil {
		return nil, err
	}
	data := struct {
		Lon          float64  `json:"lon"`
		Lat          float64  `json:"lat"`
		Segments     []string `json:"segments"`
		WithGeofence string   `json:"withGeofence"`
	}{to[0], to[1], segs, cur.ID}
	if err := s.roads.AuditNode(ctx, tx, actor, "road_node_move", nodeID, data); err != nil {
		return nil, err
	}
	return segs, nil
}

// currentFor locks the geofence; 404 when it does not exist, 409 when the form was opened before another admin saved
// (refuse, do not overwrite: e.g. a blast zone off again).
func currentFor(ctx context.Context, tx pgx.Tx, id string, expect *time.Time) (*current, error) {
	cur, err := findForUpdate(ctx, tx, id)
	switch {
	case err != nil:
		return nil, err
	case cur == nil:
		return nil, apperr.NotFound(ctx, "Geofence")
	case expect != nil && cur.UpdatedAt.UnixMilli() != expect.UnixMilli():
		return nil, apperr.New(apperr.CodeGeofenceStale,
			i18n.Tr(ctx, "Geofence ini baru diubah pengguna lain. Muat ulang lalu ulangi perubahan."), nil)
	}
	return cur, nil
}

// updateGeometry is the new shape as GeoJSON (nil when not sent): a valid polygon, and for a destination box cut to
// fit its work area. A destination box keeps its type, work area, material and excavator.
func updateGeometry(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput) ([]byte, error) {
	var geometry []byte
	if p.Geometry != nil {
		var err error
		if geometry, err = json.Marshal(p.Geometry); err != nil {
			return nil, err
		}
		if err := checkPolygon(ctx, tx, geometry); err != nil {
			return nil, err
		}
	}
	if cur.Type != typeDestination {
		return geometry, nil
	}
	if p.Type != nil || p.MaterialCode.Set || p.LoaderUnitID.Set {
		return nil, apperr.New(apperr.CodeDestinationLocked,
			i18n.Tr(ctx, "Tipe, area kerja, material, dan excavator kotak antrean tidak bisa diubah."), nil)
	}
	if geometry == nil {
		return nil, nil
	}
	parent := ""
	if cur.ParentID != nil {
		parent = *cur.ParentID
	}
	return fit(ctx, tx, geometry, parent)
}

// checkUpdate runs the guards that depend on the type after the save; it clears the excavator of an area that is no
// front (old behaviour: on every such save) and says whether the area is a work area.
func (s *EditorService) checkUpdate(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput) (bool, error) {
	if err := s.fleetGuard(ctx, tx, cur, p); err != nil {
		return false, err
	}
	typ := cur.Type
	if p.Type != nil {
		typ = *p.Type
	}
	if err := checkFields(ctx, typ, p.LoaderUnitID.Val); err != nil {
		return false, err
	}
	// the type changes away from a front: the linked excavator goes too
	if typ != typeLoading && !p.LoaderUnitID.Set {
		p.LoaderUnitID = Opt[string]{Set: true}
		p.Keys = append(p.Keys, keyLoader)
	}
	if err := checkMaterial(ctx, tx, p.MaterialCode.Val); err != nil {
		return false, err
	}
	work := isWork(typ)
	if p.NodeID.Set && !work {
		return false, apperr.New(apperr.CodeGeofenceNodeType,
			i18n.Tr(ctx, "Titik henti hanya untuk front loading atau dumping point. Ganti tipe area dulu."), nil)
	}
	return work, nil
}

// followDestination: a work area that becomes another type or a request material has its destination box off; a
// request material switched off gets its old box back (moved first when the area moved), or a box from the road when
// it was born a request material; a moved work area moves and cuts its box, refused when the box then covers another
// work area. Runs before the stop point and the routes, so this error comes before the route confirmation.
func followDestination(ctx context.Context, tx pgx.Tx, cur *current, curProps map[string]json.RawMessage, typ string, urgentOn bool, geometry []byte) error {
	off := isWork(typ) && isUrgent(curProps) && !urgentOn
	switch {
	case isWork(cur.Type) && (!isWork(typ) || urgentOn):
		return deactivateDestination(ctx, tx, cur.ID)
	case off:
		if geometry != nil {
			if _, err := moveDestination(ctx, tx, cur.ID, cur.CentroidLon, cur.CentroidLat); err != nil {
				return err
			}
		}
		got, err := reactivateDestination(ctx, tx, cur.ID)
		if err != nil || got != reactNone {
			return err
		}
		_, err = upsertDestinationBox(ctx, tx, cur.ID)
		return err
	case isWork(cur.Type) && geometry != nil:
		hit, err := moveDestination(ctx, tx, cur.ID, cur.CentroidLon, cur.CentroidLat)
		if err != nil || hit == "" {
			return err
		}
		return apperr.New(apperr.CodeDestinationMoveOverlap, i18n.Tr(ctx,
			"Kotak antrean ikut tergeser dan menimpa {0}. Geser area lebih sedikit atau edit kotaknya dulu.", hit), nil)
	}
	return nil
}

// fleetGuard: the type, excavator and active state of an area of an active fleet are set from Setting fleet (the
// geometry may change, the stop point moves with it).
func (s *EditorService) fleetGuard(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput) error {
	changes := (p.Type != nil && *p.Type != cur.Type) ||
		(p.LoaderUnitID.Set && !eqPtr(p.LoaderUnitID.Val, cur.LoaderUnitID)) ||
		(p.IsActive != nil && !*p.IsActive)
	if !changes {
		return nil
	}
	name, err := activeFleetUsing(ctx, tx, cur.ID)
	if err != nil || name == "" {
		return err
	}
	return apperr.New(apperr.CodeGeofenceInFleet, i18n.Tr(ctx,
		"Area ini dipakai fleet aktif {0}. Ubah tipe, excavator, atau status aktifnya lewat Setting fleet.", name), nil)
}

// write is repo.update: the sent fields (not shape, urgent, target, loading time), and props when newProps made them.
func (s *EditorService) write(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, geometry []byte, props map[string]json.RawMessage) (*updatedRow, error) {
	params := updateParams{
		ID: cur.ID, Name: p.Name, Type: p.Type, IsActive: p.IsActive,
		KeepSpeed: !p.SpeedLimitKmh.Set, SpeedLimitKmh: p.SpeedLimitKmh.Val,
		KeepMaterial: !p.MaterialCode.Set, MaterialCode: p.MaterialCode.Val,
		KeepLoader: !p.LoaderUnitID.Set, LoaderUnitID: p.LoaderUnitID.Val,
		KeepProps: true, Props: json.RawMessage(`{}`),
		KeepGeom: geometry == nil, Geometry: jsonNull, // JSON.stringify(undefined ?? null)
	}
	if geometry != nil {
		params.Geometry = string(geometry)
	}
	if props != nil {
		var err error
		if params.Props, err = json.Marshal(props); err != nil {
			return nil, err
		}
		params.KeepProps = false
	}
	return update(ctx, tx, params)
}

// stopPoint applies nodeId: a chosen node is pinned (400 when it does not exist or is too far); null, a new shape, a
// new type or a work area still without one picks the node again automatically, unless the admin's own node still
// fits; a work area in the middle of a road without a node gets one (the segment is split, r.splitRoads). It returns
// the stop point now.
func (s *EditorService) stopPoint(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, work bool, typ, actor string, r *updateResult) (*string, error) {
	node := cur.NodeID
	if p.NodeID.Val != nil {
		ok, err := pinNode(ctx, tx, cur.ID, *p.NodeID.Val)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.New(apperr.CodeGeofenceNodeFar, i18n.Tr(ctx,
				"Titik {0} tidak ada atau lebih dari 20 m dari area. Pilih titik jalan di dalam atau dekat area.", *p.NodeID.Val), nil)
		}
		return p.NodeID.Val, nil
	}
	if nodeStays(cur, p, work) {
		return node, nil
	}
	keep, err := keepManualNode(ctx, tx, cur, p, work)
	if err != nil {
		return nil, err
	}
	if keep {
		return node, nil
	}
	return s.autoNode(ctx, tx, cur, p, work, typ, actor, r)
}

// nodeStays: no nodeId sent, same shape, same type, and a work area that already has a stop point.
func nodeStays(cur *current, p *UpdateInput, work bool) bool {
	return !p.NodeID.Set && p.Geometry == nil && (p.Type == nil || *p.Type == cur.Type) && (!work || truthy(cur.NodeID))
}

// autoNode picks the stop point again automatically; a work area in the middle of a road without a node gets one.
func (s *EditorService) autoNode(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, work bool, typ, actor string, r *updateResult) (*string, error) {
	node := cur.NodeID
	if err := unpinNode(ctx, tx, cur.ID); err != nil {
		return nil, err
	}
	auto, err := fillGeofenceNode(ctx, tx, cur.ID)
	if err != nil {
		return nil, err
	}
	if !work {
		return node, nil
	}
	if auto == nil { // moved to the middle of a road without a node: one is made on the segment through the area
		name := cur.Name
		if p.Name != nil {
			name = *p.Name
		}
		made, err := s.ensureRoadNode(ctx, tx, cur.ID, typ, name, actor)
		if err != nil {
			return nil, err
		}
		if made != nil {
			r.splitRoads = made.segments
			return &made.nodeID, nil
		}
	}
	return auto, nil
}

// keepManualNode: the admin's node stays while it is still inside or near the new shape (pinned again).
func keepManualNode(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, work bool) (bool, error) {
	if p.NodeID.Set || !work || string(propsOf(cur.Props)[nodeManualKey]) != jsonTrue || cur.NodeID == nil || *cur.NodeID == "" {
		return false, nil
	}
	return pinNode(ctx, tx, cur.ID, *cur.NodeID)
}

// routeGuard: the stop point of an active fleet's area moved. Every such fleet must still connect by road (422), and
// a fleet with trucks needs confirmRouteChange (409). It returns the fleets whose routes follow.
func (s *EditorService) routeGuard(ctx context.Context, tx pgx.Tx, graph *geo.RoadGraph, id string, node *string, confirm bool) ([]string, error) {
	fleets, err := s.fleets.ActiveFleetsAtArea(ctx, tx, graph, id, node)
	if err != nil {
		return nil, err
	}
	for _, f := range fleets {
		if f.Connected {
			continue
		}
		msg := i18n.Tr(ctx, "Area ini dipakai fleet aktif {0} dan harus punya titik henti di jalan. Perluas area sampai mencakup simpul jalan.", f.Name)
		if node != nil && *node != "" {
			msg = i18n.Tr(ctx, "Titik {0} tidak tersambung lewat jalan ke pasangan fleet aktif {1}. Pilih titik lain.", *node, f.Name)
		}
		return nil, apperr.New(apperr.CodeGeofenceNodeNoRoute, msg, nil)
	}
	var names []string
	trucks := 0
	for _, f := range fleets {
		if f.Trucks > 0 {
			names = append(names, f.Name)
			trucks += f.Trucks
		}
	}
	if len(names) > 0 && !confirm {
		return nil, apperr.New(apperr.CodeGeofenceRouteConfirm, i18n.Tr(ctx,
			"Rute {0} ikut dihitung ulang dan sampai {1} truk menerima perintah baru. Konfirmasi dulu sebelum menyimpan.",
			strings.Join(names, ", "), itoa(trucks)), nil)
	}
	ids := make([]string, len(fleets))
	for i, f := range fleets {
		ids[i] = f.ID
	}
	return ids, nil
}

// Remove is remove: only an editor area without history; a destination box goes with its work area.
func (s *EditorService) Remove(ctx context.Context, id, actor string) error {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := findForUpdate(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case cur == nil:
			return apperr.NotFound(ctx, "Geofence")
		case cur.Type == typeDestination:
			return apperr.New(apperr.CodeDestinationDelete, i18n.Tr(ctx,
				"Kotak antrean ikut area kerjanya, tidak bisa dihapus sendiri. Buat ulang dari jalan masuk atau ubah bentuknya."), nil)
		}
		if string(propsOf(cur.Props)["source"]) != `"editor"` {
			return apperr.Conflict(i18n.Tr(ctx, "Geofence bawaan peta site tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai."))
		}
		used, err := isReferenced(ctx, tx, id)
		if err != nil {
			return err
		}
		if used {
			return apperr.Conflict(i18n.Tr(ctx, "Geofence ini sudah punya riwayat ritase atau keluar-masuk unit. Nonaktifkan saja."))
		}
		if err := remove(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDelete, id, map[string]any{})
	})
	if err != nil {
		return err
	}
	s.announce(ctx, id, actor)
	return nil
}
