package road

// The Site Editor for roads (M:roads/roads.service.ts): draw a road between two points (an end that lands on a segment
// splits it), change it, delete it, and the GeoJSON of the whole network for the map and the editor. Writes run in one
// transaction; the worker, the simulator and the browsers are told after the commit, and the cached road graph is
// dropped (Announce).

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Limits and names of the editor.
const (
	editorTxTimeout = 10 * time.Second
	// announceTimeout is afterCommit's `ms`: the rows are saved, so Redis may hold the request for 1 s at most.
	announceTimeout = time.Second
	// snapMaxM is the default `maxM` of snapEndpoint: how far an end of a drawn road reaches a node or a segment.
	snapMaxM = 25
	// minLengthM is MIN_LENGTH_M: the shortest road that can be drawn.
	minLengthM = 20
	// maxCutOffShown is how many cut-off nodes the 409 names (`cut.slice(0, 3)`).
	maxCutOffShown = 3

	auditRoadCreate = "road_create"
	auditRoadUpdate = "road_update"
	auditRoadDelete = "road_delete"
	auditRoadSplit  = "road_split"

	opsRoadChanged  = "road_changed"
	simRoadsChanged = "roads_changed"
	uiSiteChanged   = "site_changed"
	siteKindRoad    = "road"
	directionFwd    = "forward"
	directionRev    = "reverse"
	signSpeedLimit  = "speed_limit"
	carriedFromKey  = "carried_from"
)

// EditorService is the editor of roads and road points. Safe for concurrent use.
type EditorService struct {
	pool  *pgxpool.Pool
	rdb   redis.Cmdable
	roads *GraphCache
	proj  geo.Projection
}

// NewEditorService returns the editor on the pool; roads is the process's road graph cache, dropped after every write.
func NewEditorService(pool *pgxpool.Pool, rdb redis.Cmdable, roads *GraphCache) *EditorService {
	return &EditorService{pool: pool, rdb: rdb, roads: roads, proj: geo.NewProjection(geo.SiteOrigin)}
}

// tx runs fn in one transaction bounded by editorTxTimeout (the old db().begin).
func (s *EditorService) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, editorTxTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// editorSimCmd and editorSiteChanged are the messages of announce, field order as in the old schemas.
type editorSimCmd struct {
	Cmd string `json:"cmd"`
}

type editorSiteChanged struct {
	Kind string `json:"kind"`
}

// Announce is announce(): the roads changed, so this process rebuilds its graph on the next use at once, and after the
// commit the worker (evt:ops road_changed), every screen (ui:events site_changed road) and the simulator (cmd:sim
// roads_changed) reload from the DB. Like afterCommit it waits one second at most and only logs a failure: the data is
// saved, a resend of the form would only double it. The three messages go one after another, the first failure stops
// the rest.
func (s *EditorService) Announce(ctx context.Context, segmentIDs []string, actor string) {
	announceRoads(ctx, s.rdb, s.roads, segmentIDs, actor)
}

// announceRoads is Announce for both services of the editor (roads and points, signs): one body, so the order of the
// three messages cannot drift between them.
func announceRoads(ctx context.Context, rdb redis.Cmdable, roads *GraphCache, segmentIDs []string, actor string) {
	roads.Reset()
	if segmentIDs == nil {
		segmentIDs = []string{}
	}
	_, err := redisx.Race(ctx, announceTimeout, func(ctx context.Context) (struct{}, error) {
		ev := realtime.OpsRoadChanged{
			OpsBase:    realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, rdb)), Actor: actor, Type: opsRoadChanged},
			SegmentIDs: segmentIDs,
		}
		if err := realtime.PublishOps(ctx, rdb, ev); err != nil {
			return struct{}{}, err
		}
		if err := realtime.Publish(ctx, rdb, realtime.Event{Type: uiSiteChanged, Data: editorSiteChanged{Kind: siteKindRoad}}, ""); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, unitops.SendSim(ctx, rdb, editorSimCmd{Cmd: simRoadsChanged})
	})
	if err != nil {
		slog.WarnContext(ctx, "kabar jalan gagal, data sudah tersimpan", "err", err)
	}
}

func notFoundSegment(ctx context.Context) *apperr.Error {
	return apperr.NotFound(ctx, i18n.Tr(ctx, "Ruas jalan"))
}

// splitSegment is splitSegment: the segment is cut atM metres from its from_node. The first piece keeps the id (end
// node, geometry and length are new), the second gets a new id with the same road code and source. Points past the cut,
// the speed limit in force at the cut and the routes that pass the segment follow. It returns the new node and piece.
func (s *EditorService) splitSegment(ctx context.Context, tx pgx.Tx, edgeID string, atM float64, name, actor string) (nodeID, newEdgeID string, err error) {
	return s.SplitSegment(ctx, tx, edgeID, atM, name, actor, nodeKindJunct)
}

// SplitSegment is splitSegment with the kind of the new node (junction by default; a way point, or the loading or dump
// point of a work area placed in the middle of a road). The caller holds LockIDs.
func (s *EditorService) SplitSegment(ctx context.Context, tx pgx.Tx, edgeID string, atM float64, name, actor, kind string) (nodeID, newEdgeID string, err error) {
	seg, err := segmentForUpdate(ctx, tx, edgeID)
	if err != nil {
		return "", "", err
	}
	if seg == nil {
		return "", "", notFoundSegment(ctx)
	}
	a, b := geo.SplitLineAt(seg.Coordinates, atM, s.proj)
	cut := a[len(a)-1]
	if nodeID, err = nextNodeID(ctx, tx); err != nil {
		return "", "", err
	}
	if err = insertNode(ctx, tx, nodeWrite{ID: nodeID, Kind: kind, Name: name, LonLat: cut, Actor: actor}); err != nil {
		return "", "", err
	}
	if newEdgeID, err = nextSegmentID(ctx, tx); err != nil {
		return "", "", err
	}
	cutM, err := shortenSegment(ctx, tx, edgeID, a, nodeID)
	if err != nil {
		return "", "", err
	}
	piece := *seg
	piece.ID, piece.FromNode, piece.Coordinates = newEdgeID, nodeID, b
	if err = insertSegment(ctx, tx, segmentWrite{segmentRow: piece, Actor: actor}); err != nil {
		return "", "", err
	}
	if err = movePoints(ctx, tx, edgeID, newEdgeID, cutM); err != nil {
		return "", "", err
	}
	if err = s.carrySpeedSigns(ctx, tx, edgeID, newEdgeID, cutM, cut, actor); err != nil {
		return "", "", err
	}
	if err = s.rewriteRoutes(ctx, tx, edgeID, newEdgeID); err != nil {
		return "", "", err
	}
	data := struct {
		NewEdgeID string  `json:"newEdgeId"`
		NodeID    string  `json:"nodeId"`
		AtM       float64 `json:"atM"`
	}{newEdgeID, nodeID, jsmath.Round(float64(atM*lengthScale)) / lengthScale}
	if err = audit(ctx, tx, actor, auditRoadSplit, edgeID, data); err != nil {
		return "", "", err
	}
	return nodeID, newEdgeID, nil
}

// rewriteRoutes writes the routes that pass the split segment again (the edge list gets the new piece, node list and
// length are counted again) and builds their geometry again.
func (s *EditorService) rewriteRoutes(ctx context.Context, tx pgx.Tx, edgeID, newEdgeID string) error {
	using, err := routesUsing(ctx, tx, edgeID)
	if err != nil || len(using) == 0 {
		return err
	}
	g, err := buildGraph(ctx, tx)
	if err != nil {
		return err
	}
	ids := make([]string, len(using))
	for i, r := range using {
		edges := geo.SplitEdgeRefs(r.Edges, edgeID, newEdgeID)
		sum := 0.0
		for _, e := range edges {
			if edge, ok := g.Edge(e.Edge); ok {
				sum += edge.LengthM
			}
		}
		lengthM := jsmath.Round(float64(sum*lengthScale)) / lengthScale
		if err := updateRouteEdges(ctx, tx, r.ID, edges, g.NodeSequence(edges, r.FromNode), lengthM); err != nil {
			return err
		}
		ids[i] = r.ID
	}
	broken, err := RebuildRouteGeom(ctx, tx, ids)
	if err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("road: %d rute gagal dibangun ulang setelah ruas %s dipecah", broken, edgeID)
	}
	return nil
}

// carrySpeedSigns: a speed limit sign holds to the end of its segment, so after a split the limit in force at the cut
// is carried on by a copy of the sign at the new node: forward onto the new piece (offset 0), reverse onto the old one
// (offset = cut). Without it part of the road would fall back to the limit of the segment without a word.
func (s *EditorService) carrySpeedSigns(ctx context.Context, tx pgx.Tx, aID, bID string, cutM float64, at geo.LonLat, actor string) error {
	rows, err := speedSignsOn(ctx, tx, []string{aID, bID})
	if err != nil {
		return err
	}
	var onA, onB []geo.SpeedSign
	for _, r := range rows {
		switch r.SegmentID {
		case aID:
			onA = append(onA, r.SpeedSign)
		case bID:
			onB = append(onB, r.SpeedSign)
		}
	}
	carry := []struct {
		from      *geo.SpeedSign
		seg       string
		offsetM   float64
		direction string
	}{
		{geo.SignLimit(onA, aID, cutM, geo.SignForward), bID, 0, directionFwd},
		{geo.SignLimit(onB, bID, 0, geo.SignReverse), aID, cutM, directionRev},
	}
	for _, c := range carry {
		if c.from == nil {
			continue
		}
		var src *speedSign
		for i := range rows {
			if rows[i].ID == c.from.ID {
				src = &rows[i]
				break
			}
		}
		if src == nil {
			continue
		}
		id, err := nextSignID(ctx, tx)
		if err != nil {
			return err
		}
		kmh := int16(src.Kmh)
		props, err := json.Marshal(map[string]string{carriedFromKey: src.ID})
		if err != nil {
			return fmt.Errorf("road: props: %w", err)
		}
		err = insertSign(ctx, tx, signWrite{
			ID: id, SegmentID: c.seg, OffsetM: c.offsetM, SignType: signSpeedLimit, SpeedLimitKmh: &kmh, Label: src.Label,
			Direction: c.direction, Source: src.Source, Props: props, LonLat: at, Actor: actor,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// CreateRoadInput is a road drawn in the editor, after validation: the code upper case, defaults filled.
type CreateRoadInput struct {
	RoadCode, RoadName, Kind string
	SpeedLimitKmh, WidthM    int16
	TwoWay                   bool
	Coordinates              []geo.LonLat
}

// CreatedRoad is what createRoad answers.
type CreatedRoad struct {
	ID, RoadCode, FromNode, ToNode string
	Split                          []string
}

func sameAnchor(a, b geo.Snap) bool {
	return (a.Kind == geo.SnapNode && b.Kind == geo.SnapNode && a.NodeID == b.NodeID) ||
		(a.Kind == geo.SnapSegment && b.Kind == geo.SnapSegment && a.EdgeID == b.EdgeID)
}

// Create is createRoad. The two ends stick to a node (within 25 m), to a segment (which is split there) or stay free
// (a new end node). 409 ROAD_CODE_EXISTS, 400 ROAD_SAME_ANCHOR and ROAD_TOO_SHORT.
func (s *EditorService) Create(ctx context.Context, in CreateRoadInput, actor string) (CreatedRoad, error) {
	var out CreatedRoad
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.create(ctx, tx, in, actor)
		return err
	})
	if err != nil {
		return CreatedRoad{}, err
	}
	s.Announce(ctx, append([]string{out.ID}, out.Split...), actor)
	return out, nil
}

// draft checks a road before anything is written (the code is free, the ends are not on the same node or segment, the
// road is long enough) and returns its coordinates with both ends moved to where they stick.
func (s *EditorService) draft(ctx context.Context, tx pgx.Tx, in CreateRoadInput) (coords []geo.LonLat, start, end geo.Snap, err error) {
	taken, err := codeExists(ctx, tx, in.RoadCode)
	if err != nil {
		return nil, start, end, err
	}
	if taken {
		return nil, start, end, apperr.New(apperr.CodeRoadCodeExists,
			i18n.Tr(ctx, "Kode jalan {0} sudah dipakai. Pakai kode lain.", in.RoadCode), nil)
	}
	g, err := buildGraph(ctx, tx)
	if err != nil {
		return nil, start, end, err
	}
	coords = append([]geo.LonLat(nil), in.Coordinates...)
	start = geo.SnapEndpoint(g, coords[0], snapMaxM)
	end = geo.SnapEndpoint(g, coords[len(coords)-1], snapMaxM)
	if sameAnchor(start, end) {
		return nil, start, end, apperr.New(apperr.CodeRoadSameAnchor,
			i18n.Tr(ctx, "Kedua ujung jalan menempel ke simpul atau ruas yang sama. Pindahkan salah satu ujung."), nil)
	}
	coords[0], coords[len(coords)-1] = start.LonLat, end.LonLat
	length, err := lengthOf(ctx, tx, coords)
	if err != nil {
		return nil, start, end, err
	}
	if length < minLengthM {
		return nil, start, end, apperr.New(apperr.CodeRoadTooShort,
			i18n.Tr(ctx, "Jalan terlalu pendek (minimal 20 m). Tambah titik lebih jauh."), nil)
	}
	return coords, start, end, nil
}

// anchor turns an end of the road into a node: the node it sticks to, a new node in the middle of a segment (which is
// split there; the cut segment and its new piece are added to split), or a new end node.
func (s *EditorService) anchor(ctx context.Context, tx pgx.Tx, sn geo.Snap, code, actor string, split *[]string) (string, error) {
	switch sn.Kind {
	case geo.SnapNode:
		return sn.NodeID, nil
	case geo.SnapSegment:
		nodeID, newEdgeID, err := s.splitSegment(ctx, tx, sn.EdgeID, sn.AtM, "Simpang "+code, actor)
		if err != nil {
			return "", err
		}
		*split = append(*split, sn.EdgeID, newEdgeID)
		return nodeID, nil
	}
	id, err := nextNodeID(ctx, tx)
	if err != nil {
		return "", err
	}
	return id, insertNode(ctx, tx, nodeWrite{ID: id, Kind: nodeKindJunct, Name: "Ujung " + code, LonLat: sn.LonLat, Actor: actor})
}

func (s *EditorService) create(ctx context.Context, tx pgx.Tx, in CreateRoadInput, actor string) (CreatedRoad, error) {
	if err := lockIDs(ctx, tx); err != nil {
		return CreatedRoad{}, err
	}
	coords, start, end, err := s.draft(ctx, tx, in)
	if err != nil {
		return CreatedRoad{}, err
	}
	split := []string{}
	fromNode, err := s.anchor(ctx, tx, start, in.RoadCode, actor, &split)
	if err != nil {
		return CreatedRoad{}, err
	}
	toNode, err := s.anchor(ctx, tx, end, in.RoadCode, actor, &split)
	if err != nil {
		return CreatedRoad{}, err
	}
	id, err := nextSegmentID(ctx, tx)
	if err != nil {
		return CreatedRoad{}, err
	}
	width := in.WidthM
	err = insertSegment(ctx, tx, segmentWrite{Actor: actor, segmentRow: segmentRow{
		ID: id, RoadCode: in.RoadCode, RoadName: in.RoadName, FromNode: fromNode, ToNode: toNode, Kind: in.Kind,
		SpeedLimitKmh: in.SpeedLimitKmh, WidthM: &width, TwoWay: in.TwoWay, Source: sourceEditor, IsActive: true,
		Coordinates: coords,
	}})
	if err != nil {
		return CreatedRoad{}, err
	}
	data := struct {
		RoadCode string   `json:"roadCode"`
		FromNode string   `json:"fromNode"`
		ToNode   string   `json:"toNode"`
		Split    []string `json:"split"`
	}{in.RoadCode, fromNode, toNode, split}
	if err := audit(ctx, tx, actor, auditRoadCreate, id, data); err != nil {
		return CreatedRoad{}, err
	}
	return CreatedRoad{ID: id, RoadCode: in.RoadCode, FromNode: fromNode, ToNode: toNode, Split: split}, nil
}

// UpdateRoadInput is a change of a road: only the fields the body had. Fields lists them in schema order (the old
// `Object.keys(patch)`, which the audit row keeps).
type UpdateRoadInput struct {
	RoadName      *string
	Kind          *string
	SpeedLimitKmh *int16
	WidthM        *int16
	TwoWay        *bool
	IsActive      *bool
	// Coordinates are the hinges moved in the editor (nil: not sent); the server keeps both ends at their nodes.
	Coordinates        []geo.LonLat
	ConfirmRouteChange bool
	Fields             []string // without confirmRouteChange
}

// hasFields is `Object.keys(fields).length > 0`: a column of road_segment besides the line was sent.
func (p UpdateRoadInput) hasFields() bool {
	return p.RoadName != nil || p.Kind != nil || p.SpeedLimitKmh != nil || p.WidthM != nil || p.TwoWay != nil ||
		p.IsActive != nil
}

// closes is true when the patch closes the road or makes it one way: that is checked against the whole network.
func (p UpdateRoadInput) closes() bool {
	return (p.IsActive != nil && !*p.IsActive) || (p.TwoWay != nil && !*p.TwoWay)
}

// Update is updateRoad. Closing a road or making it one way is refused while an active fleet route uses it (409
// ROAD_IN_FLEET) and when it is the only way to an important node (409 ROAD_CUTS_OFF).
func (s *EditorService) Update(ctx context.Context, id string, patch UpdateRoadInput, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// the check reads the whole graph: serialise with other road changes, same lock order as create (ids, then the row)
		if patch.closes() {
			if err := lockIDs(ctx, tx); err != nil {
				return err
			}
		}
		cur, err := segmentForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return notFoundSegment(ctx)
		}
		if patch.closes() {
			if err := s.checkClose(ctx, tx, id, patch); err != nil {
				return err
			}
		}
		if patch.Coordinates != nil {
			if err := s.moveHinges(ctx, tx, id, patch); err != nil {
				return err
			}
		}
		if patch.hasFields() {
			err = updateSegment(ctx, tx, id, segmentPatch{
				RoadName: patch.RoadName, Kind: patch.Kind, SpeedLimitKmh: patch.SpeedLimitKmh, WidthM: patch.WidthM,
				TwoWay: patch.TwoWay, IsActive: patch.IsActive,
			})
			if err != nil {
				return err
			}
		}
		return audit(ctx, tx, actor, auditRoadUpdate, id, struct {
			Fields []string `json:"fields"`
		}{patch.Fields})
	})
	if err != nil {
		return "", err
	}
	s.Announce(ctx, []string{id}, actor)
	return id, nil
}

// checkClose refuses a road that an active fleet uses, then one that is the only way to an important node (the site
// network is a tree: the simulator and the routes could not reach that node any more).
func (s *EditorService) checkClose(ctx context.Context, tx pgx.Tx, id string, patch UpdateRoadInput) error {
	fleet, err := activeFleetUsing(ctx, tx, id)
	if err != nil {
		return err
	}
	if fleet != "" {
		return apperr.New(apperr.CodeRoadInFleet,
			i18n.Tr(ctx, "Ruas {0} dipakai rute fleet aktif {1}. Ubah fleet di Setting fleet dulu.", id, fleet), nil)
	}
	var change geo.EdgePatch
	if patch.IsActive != nil && !*patch.IsActive {
		off := false
		change.Active = &off
	}
	if patch.TwoWay != nil && !*patch.TwoWay {
		off := false
		change.TwoWay = &off
	}
	g, err := buildGraph(ctx, tx)
	if err != nil {
		return err
	}
	key, err := keyNodeIDs(ctx, tx)
	if err != nil {
		return err
	}
	cut := geo.CutOffBy(g, id, change, key)
	if len(cut) > 0 {
		return apperr.New(apperr.CodeRoadCutsOff,
			i18n.Tr(ctx, "Ruas {0} satu-satunya jalan ke {1}. Buat jalan pengganti dulu.", id, strings.Join(cut[:min(len(cut), maxCutOffShown)], ", ")), nil)
	}
	return nil
}

// Remove is removeRoad: only a road drawn in the editor, and only when no route ever passed it (409 ROAD_SITE,
// ROAD_USED: the history keeps it, deactivate instead).
func (s *EditorService) Remove(ctx context.Context, id, actor string) (string, error) {
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := segmentForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return notFoundSegment(ctx)
		}
		if cur.Source != sourceEditor {
			return apperr.New(apperr.CodeRoadSite,
				i18n.Tr(ctx, "Jalan bawaan site tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai."), nil)
		}
		used, err := usedByRoute(ctx, tx, id)
		if err != nil {
			return err
		}
		if used {
			return apperr.New(apperr.CodeRoadUsed,
				i18n.Tr(ctx, "Ruas ini sudah pernah dipakai rute, jadi disimpan sebagai riwayat. Nonaktifkan saja."), nil)
		}
		if err := deleteSegment(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditRoadDelete, id, struct {
			RoadCode string `json:"roadCode"`
		}{cur.RoadCode})
	})
	if err != nil {
		return "", err
	}
	s.Announce(ctx, []string{id}, actor)
	return id, nil
}
