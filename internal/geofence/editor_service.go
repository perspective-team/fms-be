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
	roads  *road.GraphCache
	fleets Fleets
}

// NewEditorService returns the editor on the pool; roads is the process's road graph cache (read only here).
func NewEditorService(pool *pgxpool.Pool, rdb redis.Cmdable, roads *road.GraphCache, fleets Fleets) *EditorService {
	return &EditorService{pool: pool, rdb: rdb, roads: roads, fleets: fleets}
}

func (s *EditorService) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, editorTxTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// List is the list of the editor: every geofence, inactive ones too.
func (s *EditorService) List(ctx context.Context) ([]editorRow, error) {
	return editorList(ctx, s.pool)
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
		return apperr.BadRequest(i18n.Tr(ctx, "Excavator terkait hanya untuk area front. Kosongkan excavator atau ganti tipe."))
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
		i18n.Tr(ctx, "Kotak destination cuma untuk area front atau processor. Pilih area kerja dulu."), nil)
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
			i18n.Tr(ctx, "Kotak destination habis tertimpa area kerja. Gambar kotak di road masuk, di luar area."), nil)
	case f.Overlaps:
		return nil, apperr.New(apperr.CodeDestinationOverlap,
			i18n.Tr(ctx, "Kotak destination menimpa area kerja lain. Perkecil atau geser kotak."), nil)
	case f.GapM > destinationMaxGapM:
		return nil, apperr.New(apperr.CodeDestinationTooFar,
			i18n.Tr(ctx, "Kotak destination lebih dari 30 m dari area kerjanya. Geser kotak sampai menempel area."), nil)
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
		id, err := nextID(ctx, tx, idPrefix[in.Type])
		if err != nil {
			return err
		}
		props, err := json.Marshal(map[string]any{"source": sourceEditor, keyShape: in.Shape})
		if err != nil {
			return err
		}
		if err := insert(ctx, tx, insertParams{
			ID: id, Name: in.Name, Type: in.Type, ParentID: in.ParentID, SpeedLimitKmh: in.SpeedLimitKmh,
			MaterialCode: in.MaterialCode, LoaderUnitID: in.LoaderUnitID, IsActive: in.IsActive, Props: props,
			Geometry: string(geometry), Actor: &actor,
		}); err != nil {
			return err
		}
		// loading/dumping area: nearest road node, so the worker can record loads and dumps in the new area
		if _, err := fillGeofenceNode(ctx, tx, id); err != nil {
			return err
		}
		if err := audit(ctx, tx, actor, auditCreate, id, map[string]any{keyName: in.Name, keyType: in.Type}); err != nil {
			return err
		}
		out = Created{ID: id}
		if !isWork(in.Type) {
			return nil
		}
		// a new work area gets its destination box from the road that enters it at once (null: no road crosses it)
		dest, err := upsertDestinationBox(ctx, tx, id)
		if err != nil {
			return err
		}
		out.DestinationID, err = json.Marshal(dest)
		return err
	})
	if err != nil {
		return Created{}, err
	}
	s.announce(ctx, out.ID, actor)
	return out, nil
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
			i18n.Tr(ctx, "Area ini sudah punya kotak destination. Ubah bentuknya atau buat ulang dari road masuk."), nil)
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
				i18n.Tr(ctx, "Belum ada road yang memotong batas area ini. Gambar kotak destination manual."), nil)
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
		g, err := s.roads.Get(ctx)
		if err != nil {
			return Updated{}, err
		}
		graph = g
	}
	var refresh []string // active fleets whose routes are calculated again after the commit (the stop point moved)
	var updatedAt time.Time
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := s.update(ctx, tx, id, &p, graph, actor)
		updatedAt, refresh = r.at, r.refresh
		return err
	})
	if err != nil {
		return Updated{}, err
	}
	s.announce(ctx, id, actor)
	out := Updated{ID: id, UpdatedAt: updatedAt}
	if len(refresh) > 0 {
		// the fleet routes go the Setting fleet way: worker (fleet_changed), simulator (fleets_changed), truck orders
		// (after the commit: a client that leaves must not stop it half way, like the old awaited call)
		r := s.fleets.RefreshFleetRoutes(context.WithoutCancel(ctx), refresh, actor)
		out.Fleets = &r
	}
	return out, nil
}

type updateResult struct {
	at      time.Time
	refresh []string
}

func (s *EditorService) update(ctx context.Context, tx pgx.Tx, id string, p *UpdateInput, graph *geo.RoadGraph, actor string) (updateResult, error) {
	cur, err := currentFor(ctx, tx, id, p.ExpectUpdatedAt)
	if err != nil {
		return updateResult{}, err
	}
	geometry, err := updateGeometry(ctx, tx, cur, p)
	if err != nil {
		return updateResult{}, err
	}
	work, err := s.checkUpdate(ctx, tx, cur, p)
	if err != nil {
		return updateResult{}, err
	}
	row, err := s.write(ctx, tx, cur, p, geometry)
	if err != nil {
		return updateResult{}, err
	}
	node, err := s.stopPoint(ctx, tx, cur, p, work)
	if err != nil {
		return updateResult{}, err
	}
	var refresh []string
	if work && !eqPtr(node, cur.NodeID) && graph != nil {
		if refresh, err = s.routeGuard(ctx, tx, graph, id, node, p.ConfirmRouteChange); err != nil {
			return updateResult{}, err
		}
	}
	if err := followDestination(ctx, tx, cur, work, geometry); err != nil {
		return updateResult{}, err
	}
	data := map[string]any{"fields": p.Keys}
	if !eqPtr(node, cur.NodeID) {
		data["node"] = map[string]*string{"from": cur.NodeID, "to": node}
	}
	if err := audit(ctx, tx, actor, auditUpdate, id, data); err != nil {
		return updateResult{}, err
	}
	at := cur.UpdatedAt
	if row != nil {
		at = row.UpdatedAt
	}
	return updateResult{at: at, refresh: refresh}, nil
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
			i18n.Tr(ctx, "Tipe, area kerja, material, dan excavator kotak destination tidak bisa diubah."), nil)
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
			i18n.Tr(ctx, "Titik henti cuma untuk area front atau processor. Ganti tipe area dulu."), nil)
	}
	return work, nil
}

// followDestination: a work area becomes another type, its destination box goes off; its shape changes, the box is
// cut again.
func followDestination(ctx context.Context, tx pgx.Tx, cur *current, work bool, geometry []byte) error {
	switch {
	case isWork(cur.Type) && !work:
		return deactivateDestination(ctx, tx, cur.ID)
	case isWork(cur.Type) && geometry != nil:
		return reclipDestination(ctx, tx, cur.ID)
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

// write is repo.update: the sent fields (not shape), and props with the shape when the geometry or the shape changed.
func (s *EditorService) write(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, geometry []byte) (*updatedRow, error) {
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
	if geometry != nil || p.Shape != nil {
		props := propsOf(cur.Props)
		sh := Shape{Kind: shapePoly}
		if p.Shape != nil {
			sh = *p.Shape
		}
		raw, err := json.Marshal(sh)
		if err != nil {
			return nil, err
		}
		props[keyShape] = raw
		if params.Props, err = json.Marshal(props); err != nil {
			return nil, err
		}
		params.KeepProps = false
	}
	return update(ctx, tx, params)
}

// stopPoint applies nodeId: a chosen node is pinned (400 when it does not exist or is too far); null, a new shape or a
// new type picks the node again automatically, unless the admin's own node still fits. It returns the stop point now.
func (s *EditorService) stopPoint(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, work bool) (*string, error) {
	node := cur.NodeID
	if p.NodeID.Val != nil {
		ok, err := pinNode(ctx, tx, cur.ID, *p.NodeID.Val)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.New(apperr.CodeGeofenceNodeFar, i18n.Tr(ctx,
				"Titik {0} tidak ada atau lebih dari 20 m dari area. Pilih titik road di dalam atau dekat area.", *p.NodeID.Val), nil)
		}
		return p.NodeID.Val, nil
	}
	if !p.NodeID.Set && p.Geometry == nil && (p.Type == nil || *p.Type == cur.Type) {
		return node, nil
	}
	keep, err := keepManualNode(ctx, tx, cur, p, work)
	if err != nil {
		return nil, err
	}
	if keep {
		return node, nil
	}
	if err := unpinNode(ctx, tx, cur.ID); err != nil {
		return nil, err
	}
	auto, err := fillGeofenceNode(ctx, tx, cur.ID)
	if err != nil {
		return nil, err
	}
	if work {
		node = auto
	}
	return node, nil
}

// keepManualNode: the admin's node stays while it is still inside or near the new shape (pinned again).
func keepManualNode(ctx context.Context, tx pgx.Tx, cur *current, p *UpdateInput, work bool) (bool, error) {
	if p.NodeID.Set || !work || string(propsOf(cur.Props)[nodeManualKey]) != "true" || cur.NodeID == nil || *cur.NodeID == "" {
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
		msg := i18n.Tr(ctx, "Area ini dipakai fleet aktif {0} dan harus punya titik henti di road. Perluas area sampai mencakup simpul road.", f.Name)
		if node != nil && *node != "" {
			msg = i18n.Tr(ctx, "Titik {0} tidak tersambung lewat road ke pasangan fleet aktif {1}. Pilih titik lain.", *node, f.Name)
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
			"Rute {0} ikut dihitung ulang dan {1} truk menerima perintah baru. Konfirmasi dulu sebelum menyimpan.",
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
				"Kotak destination ikut area kerjanya, tidak bisa dihapus sendiri. Buat ulang dari road masuk atau ubah bentuknya."), nil)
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
