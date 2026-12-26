package road

// SQL of the Site Editor for roads (A:modules/roads/roads.repository.ts and DB:fleets.ts rebuildRouteGeom). Only this
// file and points_repository.go import dbgen. Every function runs on a pool or a transaction and has a statement timeout.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// Pad of the ids the editor hands out (E-001, N-001, STA-0001, RS-0001).
const (
	segmentIDPad  = 3
	nodeIDPad     = 3
	pointIDPad    = 4
	prefixSta     = "STA"
	prefixSign    = "RS"
	sourceEditor  = "editor"
	nodeKindJunct = "junction"
)

// lockIDs is lockIds: the ids of segments, nodes and points are handed out one request at a time.
func lockIDs(ctx context.Context, db dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorLockIDs(ctx); err != nil {
		return fmt.Errorf("road: lock ids: %w", err)
	}
	return nil
}

func formatID(prefix string, n int32, pad int) string { return fmt.Sprintf("%s-%0*d", prefix, pad, n) }

func nextSegmentID(ctx context.Context, db dbgen.DBTX) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).RoadEditorNextSegmentID(ctx)
	if err != nil {
		return "", fmt.Errorf("road: next segment id: %w", err)
	}
	return formatID("E", n, segmentIDPad), nil
}

func nextNodeID(ctx context.Context, db dbgen.DBTX) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).RoadEditorNextNodeID(ctx)
	if err != nil {
		return "", fmt.Errorf("road: next node id: %w", err)
	}
	return formatID("N", n, nodeIDPad), nil
}

// nextPointID is nextId for road_point with the prefix of the series (STA or RS).
func nextPointID(ctx context.Context, db dbgen.DBTX, prefix string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).RoadEditorNextPointID(ctx, "^"+prefix+`-(\d+)$`)
	if err != nil {
		return "", fmt.Errorf("road: next %s id: %w", prefix, err)
	}
	return formatID(prefix, n, pointIDPad), nil
}

func nextStaID(ctx context.Context, db dbgen.DBTX) (string, error) {
	return nextPointID(ctx, db, prefixSta)
}

func nextSignID(ctx context.Context, db dbgen.DBTX) (string, error) {
	return nextPointID(ctx, db, prefixSign)
}

func codeExists(ctx context.Context, db dbgen.DBTX, code string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	taken, err := dbgen.New(db).RoadEditorCodeExists(ctx, code)
	if err != nil {
		return false, fmt.Errorf("road: code exists: %w", err)
	}
	return taken, nil
}

// lineJSON is `line(coords)`: the GeoJSON text the SQL reads.
func lineJSON(coords []geo.LonLat) (string, error) {
	b, err := json.Marshal(struct {
		Type        string       `json:"type"`
		Coordinates []geo.LonLat `json:"coordinates"`
	}{"LineString", coords})
	if err != nil {
		return "", fmt.Errorf("road: line json: %w", err)
	}
	return string(b), nil
}

// lengthOf is the geodesic length of a line in metres, the same as the stored length_m before rounding.
func lengthOf(ctx context.Context, db dbgen.DBTX, coords []geo.LonLat) (float64, error) {
	line, err := lineJSON(coords)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	m, err := dbgen.New(db).RoadEditorLengthOf(ctx, line)
	if err != nil {
		return 0, fmt.Errorf("road: length of line: %w", err)
	}
	return m, nil
}

type nodeWrite struct {
	ID, Kind, Name, Actor string
	LonLat                geo.LonLat
}

func insertNode(ctx context.Context, db dbgen.DBTX, n nodeWrite) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorInsertNode(ctx, dbgen.RoadEditorInsertNodeParams{
		ID: n.ID, Kind: n.Kind, Name: n.Name, Actor: &n.Actor, Lon: n.LonLat[0], Lat: n.LonLat[1],
	})
	if err != nil {
		return fmt.Errorf("road: insert node %s: %w", n.ID, err)
	}
	return nil
}

// segmentRow is SegmentRow of the old repository (segmentForUpdate), with the geometry as lon/lat pairs.
type segmentRow struct {
	ID, RoadCode, RoadName, FromNode, ToNode, Kind string
	LengthM                                        float64
	SpeedLimitKmh                                  int16
	WidthM                                         *int16
	GradePct                                       *float64
	TwoWay                                         bool
	Source                                         string
	IsActive                                       bool
	Coordinates                                    []geo.LonLat
}

// segmentWrite is the argument of insertSegment.
type segmentWrite struct {
	segmentRow
	Actor string
}

func insertSegment(ctx context.Context, db dbgen.DBTX, s segmentWrite) error {
	line, err := lineJSON(s.Coordinates)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err = dbgen.New(db).RoadEditorInsertSegment(ctx, dbgen.RoadEditorInsertSegmentParams{
		ID: s.ID, RoadCode: s.RoadCode, RoadName: s.RoadName, FromNode: s.FromNode, ToNode: s.ToNode, Kind: s.Kind,
		SpeedLimitKmh: s.SpeedLimitKmh, WidthM: s.WidthM, GradePct: s.GradePct, TwoWay: s.TwoWay, Source: s.Source,
		IsActive: s.IsActive, Actor: &s.Actor, Line: line,
	})
	if err != nil {
		return fmt.Errorf("road: insert segment %s: %w", s.ID, err)
	}
	return nil
}

// segmentForUpdate reads and locks a segment; nil when there is none.
func segmentForUpdate(ctx context.Context, db dbgen.DBTX, id string) (*segmentRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadEditorSegmentForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is the old `null`: no such segment
	}
	if err != nil {
		return nil, fmt.Errorf("road: segment %s: %w", id, err)
	}
	var coords []geo.LonLat
	if err := json.Unmarshal(r.Coordinates, &coords); err != nil {
		return nil, fmt.Errorf("road: coordinates of segment %s: %w", id, err)
	}
	return &segmentRow{
		ID: r.ID, RoadCode: r.RoadCode, RoadName: r.RoadName, FromNode: r.FromNode, ToNode: r.ToNode, Kind: r.Kind,
		LengthM: r.LengthM, SpeedLimitKmh: r.SpeedLimitKmh, WidthM: r.WidthM, GradePct: r.GradePct, TwoWay: r.TwoWay,
		Source: r.Source, IsActive: r.IsActive, Coordinates: coords,
	}, nil
}

// shortenSegment makes a segment its first piece: geometry and new end node. It returns the new length (m).
func shortenSegment(ctx context.Context, db dbgen.DBTX, id string, coords []geo.LonLat, toNode string) (float64, error) {
	line, err := lineJSON(coords)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	m, err := dbgen.New(db).RoadEditorShortenSegment(ctx, dbgen.RoadEditorShortenSegmentParams{ID: id, ToNode: toNode, Line: line})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil // the old `r?.lengthM ?? 0`, unreachable: the row is locked
	}
	if err != nil {
		return 0, fmt.Errorf("road: shorten segment %s: %w", id, err)
	}
	return m, nil
}

// movePoints moves the points of fromID past the cut to toID.
func movePoints(ctx context.Context, db dbgen.DBTX, fromID, toID string, cutM float64) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorMovePoints(ctx, dbgen.RoadEditorMovePointsParams{FromID: fromID, ToID: toID, CutM: cutM})
	if err != nil {
		return fmt.Errorf("road: move points of %s: %w", fromID, err)
	}
	return nil
}

// routeEdges is RouteEdgesRow: a route and its edge list.
type routeEdges struct {
	ID, FromNode, ToNode string
	Edges                []geo.EdgeRef
}

// edgeRefsOf is the jsonb `[{edge}]` the route queries match with `@>`.
func edgeRefsOf(edgeID string) json.RawMessage {
	b, err := json.Marshal([]struct {
		Edge string `json:"edge"`
	}{{edgeID}})
	if err != nil { // a struct of one string cannot fail
		panic(err)
	}
	return b
}

func routesUsing(ctx context.Context, db dbgen.DBTX, edgeID string) ([]routeEdges, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadEditorRoutesUsing(ctx, edgeRefsOf(edgeID))
	if err != nil {
		return nil, fmt.Errorf("road: routes using %s: %w", edgeID, err)
	}
	out := make([]routeEdges, len(rows))
	for i, r := range rows {
		out[i] = routeEdges{ID: r.ID}
		if r.FromNode != nil { // columns are nullable, a route with edges always has both
			out[i].FromNode = *r.FromNode
		}
		if r.ToNode != nil {
			out[i].ToNode = *r.ToNode
		}
		if err := json.Unmarshal(r.Edges, &out[i].Edges); err != nil {
			return nil, fmt.Errorf("road: edges of route %s: %w", r.ID, err)
		}
	}
	return out, nil
}

func updateRouteEdges(ctx context.Context, db dbgen.DBTX, id string, edges []geo.EdgeRef, nodeIDs []string, lengthM float64) error {
	raw, err := json.Marshal(edges)
	if err != nil {
		return fmt.Errorf("road: edges json: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err = dbgen.New(db).RoadEditorUpdateRouteEdges(ctx, dbgen.RoadEditorUpdateRouteEdgesParams{
		ID: id, Edges: raw, NodeIds: nodeIDs, LengthM: lengthM,
	})
	if err != nil {
		return fmt.Errorf("road: update route %s: %w", id, err)
	}
	return nil
}

// activeFleetUsing is the name of an active fleet whose haul or return route passes the edge ("" when none).
func activeFleetUsing(ctx context.Context, db dbgen.DBTX, edgeID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	name, err := dbgen.New(db).RoadEditorActiveFleetUsing(ctx, edgeRefsOf(edgeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("road: fleet using %s: %w", edgeID, err)
	}
	return name, nil
}

func usedByRoute(ctx context.Context, db dbgen.DBTX, edgeID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	used, err := dbgen.New(db).RoadEditorUsedByRoute(ctx, edgeRefsOf(edgeID))
	if err != nil {
		return false, fmt.Errorf("road: used by route %s: %w", edgeID, err)
	}
	return used, nil
}

// segmentPatch is what updateSegment changes; a nil field stays as it is.
type segmentPatch struct {
	RoadName      *string
	Kind          *string
	SpeedLimitKmh *int16
	WidthM        *int16
	TwoWay        *bool
	IsActive      *bool
}

func updateSegment(ctx context.Context, db dbgen.DBTX, id string, p segmentPatch) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorUpdateSegment(ctx, dbgen.RoadEditorUpdateSegmentParams{
		ID: id, RoadName: p.RoadName, Kind: p.Kind, SpeedLimitKmh: p.SpeedLimitKmh, WidthM: p.WidthM, TwoWay: p.TwoWay,
		IsActive: p.IsActive,
	})
	if err != nil {
		return fmt.Errorf("road: update segment %s: %w", id, err)
	}
	return nil
}

// deleteSegment removes an editor segment, its points and the editor nodes that nothing uses any more.
func deleteSegment(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := q.RoadEditorDeletePoints(ctx, id); err != nil {
		return fmt.Errorf("road: delete points of %s: %w", id, err)
	}
	s, err := q.RoadEditorDeleteSegment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("road: delete segment %s: %w", id, err)
	}
	if err := q.RoadEditorDeleteOrphanNodes(ctx, dbgen.RoadEditorDeleteOrphanNodesParams(s)); err != nil {
		return fmt.Errorf("road: delete nodes of %s: %w", id, err)
	}
	return nil
}

// Entities of the audit rows of the editor.
const (
	entitySegment = "road_segment"
	entityNode    = "road_node"
)

// audit writes the audit_log row of a change (entity road_segment, the id of the segment).
func audit(ctx context.Context, db dbgen.DBTX, actor, action, id string, data any) error {
	return auditAs(ctx, db, actor, action, id, data, entitySegment)
}

// auditAs is audit with the entity of the row (road_segment or road_node).
func auditAs(ctx context.Context, db dbgen.DBTX, actor, action, id string, data any, entity string) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("road: audit data: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err = dbgen.New(db).RoadEditorAudit(ctx, dbgen.RoadEditorAuditParams{
		Actor: &actor, Action: action, Entity: entity, EntityID: id, Data: raw,
	})
	if err != nil {
		return fmt.Errorf("road: audit %s %s: %w", action, id, err)
	}
	return nil
}

// NodeRow is a node locked for a change (nodeForUpdate); Props is its props jsonb.
type NodeRow struct {
	ID, Kind, Name, Source string
	Props                  json.RawMessage
}

// nodeForUpdate reads and locks a node; nil when there is none.
func nodeForUpdate(ctx context.Context, db dbgen.DBTX, id string) (*NodeRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadEditorNodeForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is the old `null`: no such node
	}
	if err != nil {
		return nil, fmt.Errorf("road: node %s: %w", id, err)
	}
	return &NodeRow{ID: r.ID, Kind: r.Kind, Name: r.Name, Source: r.Source, Props: r.Props}, nil
}

// setNodeProps changes the props of a node only (the way point colour), its place stays.
func setNodeProps(ctx context.Context, db dbgen.DBTX, id string, props json.RawMessage) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorSetNodeProps(ctx, dbgen.RoadEditorSetNodePropsParams{ID: id, Props: props}); err != nil {
		return fmt.Errorf("road: props of node %s: %w", id, err)
	}
	return nil
}

// segmentIDsAtNode are the segments with an end at the node.
func segmentIDsAtNode(ctx context.Context, db dbgen.DBTX, nodeID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).RoadEditorSegmentIDsAtNode(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("road: segments at node %s: %w", nodeID, err)
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// moveNodeGeom sets the place and props of a node; its segments are bent apart (segmentLinesAtNode, setSegmentLine).
func moveNodeGeom(ctx context.Context, db dbgen.DBTX, id string, at geo.LonLat, props json.RawMessage) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorMoveNodeGeom(ctx, dbgen.RoadEditorMoveNodeGeomParams{ID: id, Lon: at[0], Lat: at[1], Props: props})
	if err != nil {
		return fmt.Errorf("road: move node %s: %w", id, err)
	}
	return nil
}

// segmentLine is a segment at a node with its line, locked.
type segmentLine struct {
	ID, FromNode, ToNode string
	Coordinates          []geo.LonLat
}

func segmentLinesAtNode(ctx context.Context, db dbgen.DBTX, nodeID string) ([]segmentLine, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadEditorSegmentLinesAtNode(ctx, nodeID)
	if err != nil {
		return nil, fmt.Errorf("road: lines at node %s: %w", nodeID, err)
	}
	out := make([]segmentLine, len(rows))
	for i, r := range rows {
		out[i] = segmentLine{ID: r.ID, FromNode: r.FromNode, ToNode: r.ToNode}
		if err := json.Unmarshal(r.Coordinates, &out[i].Coordinates); err != nil {
			return nil, fmt.Errorf("road: coordinates of segment %s: %w", r.ID, err)
		}
	}
	return out, nil
}

// segmentEnds are the places of the two end nodes of a segment (ok false when there is no such segment).
func segmentEnds(ctx context.Context, db dbgen.DBTX, id string) (from, to geo.LonLat, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadEditorSegmentEnds(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return from, to, false, nil
	}
	if err != nil {
		return from, to, false, fmt.Errorf("road: ends of segment %s: %w", id, err)
	}
	return geo.LonLat{r.Fx, r.Fy}, geo.LonLat{r.Tx, r.Ty}, true, nil
}

// replacePointsOnSegment puts the manual STA and signs of a segment on its new line again.
func replacePointsOnSegment(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorReplacePointsOnSegment(ctx, id); err != nil {
		return fmt.Errorf("road: points of segment %s: %w", id, err)
	}
	return nil
}

// replacePointsAtNode puts the manual STA and signs of the segments at a node on their new lines again.
func replacePointsAtNode(ctx context.Context, db dbgen.DBTX, nodeID string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorReplacePointsAtNode(ctx, nodeID); err != nil {
		return fmt.Errorf("road: points at node %s: %w", nodeID, err)
	}
	return nil
}

// setSegmentLine replaces the line of a segment, its length counted again.
func setSegmentLine(ctx context.Context, db dbgen.DBTX, id string, coords []geo.LonLat) error {
	line, err := lineJSON(coords)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorSetSegmentLine(ctx, dbgen.RoadEditorSetSegmentLineParams{ID: id, Line: line}); err != nil {
		return fmt.Errorf("road: line of segment %s: %w", id, err)
	}
	return nil
}

// keyNodeIDs are the nodes that must stay reachable: the site nodes plus the nodes of the active geofences.
func keyNodeIDs(ctx context.Context, db dbgen.DBTX) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).RoadEditorKeyNodeIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: key nodes: %w", err)
	}
	return ids, nil
}

// Node is a road_node as the map shows it; Lon and Lat are the stored coordinates, not rounded. Color is props.color
// when it is a string (the way point colour token), else nil.
type Node struct {
	ID, Kind, Name, Source string
	Lon, Lat               float64
	Color                  *string
	Degree                 int // segments with an end here (roadsGeo only): >= 3 a junction, 1 the end of a road
}

// colorOf is `typeof props.color === 'string' ? props.color : null`.
func colorOf(props []byte) *string {
	var p map[string]any
	if json.Unmarshal(props, &p) != nil {
		return nil
	}
	if c, ok := p[keyColor].(string); ok {
		return &c
	}
	return nil
}

// nodes is loadRoadNodes.
func nodes(ctx context.Context, db dbgen.DBTX) ([]Node, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadGraphNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: nodes: %w", err)
	}
	out := make([]Node, len(rows))
	for i, r := range rows {
		var pt struct {
			Coordinates geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(r.Geometry, &pt); err != nil {
			return nil, fmt.Errorf("road: geometry of node %s: %w", r.ID, err)
		}
		out[i] = Node{
			ID: r.ID, Kind: r.Kind, Name: r.Name, Source: r.Source, Lon: pt.Coordinates[0], Lat: pt.Coordinates[1],
			Color: colorOf(r.Props),
		}
	}
	return out, nil
}

// speedSign is a speed limit sign as the split needs it: the domain SpeedSign plus what a copy keeps.
type speedSign struct {
	geo.SpeedSign
	Label  *string
	Source string
}

// speedSignsOn are the active speed limit signs on the segments.
func speedSignsOn(ctx context.Context, db dbgen.DBTX, segmentIDs []string) ([]speedSign, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadEditorSpeedSignsOn(ctx, segmentIDs)
	if err != nil {
		return nil, fmt.Errorf("road: speed signs: %w", err)
	}
	out := make([]speedSign, len(rows))
	for i, r := range rows {
		out[i] = speedSign{
			SpeedSign: geo.SpeedSign{
				ID: r.ID, SegmentID: r.SegmentID, OffsetM: r.OffsetM, Direction: geo.SignDirection(r.Direction), Kmh: float64(r.Kmh),
			},
			Label: r.Label, Source: r.Source,
		}
	}
	return out, nil
}

// signWrite is the argument of insertSign.
type signWrite struct {
	ID, SegmentID, SignType, Direction, Source, Actor string
	OffsetM                                           float64
	SpeedLimitKmh                                     *int16
	Label                                             *string
	Props                                             json.RawMessage
	LonLat                                            geo.LonLat
}

func insertSign(ctx context.Context, db dbgen.DBTX, p signWrite) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorInsertSign(ctx, dbgen.RoadEditorInsertSignParams{
		ID: p.ID, SegmentID: p.SegmentID, OffsetM: p.OffsetM, Direction: p.Direction, SignType: p.SignType,
		SpeedLimitKmh: p.SpeedLimitKmh, Label: p.Label, Source: p.Source, Props: p.Props, Actor: &p.Actor,
		Lon: p.LonLat[0], Lat: p.LonLat[1],
	})
	if err != nil {
		return fmt.Errorf("road: insert sign %s: %w", p.ID, err)
	}
	return nil
}

// rebuildRouteGeom is rebuildRouteGeom: route.geom from the segments of route.edges, for the given routes (all
// routes when ids is nil). It returns how many of them are not a whole LineString afterwards.
func rebuildRouteGeom(ctx context.Context, db DBTX, ids []string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	all := ids == nil
	if ids == nil {
		ids = []string{}
	}
	if err := q.RoadEditorRebuildRouteGeom(ctx, dbgen.RoadEditorRebuildRouteGeomParams{AllRoutes: all, Ids: ids}); err != nil {
		return 0, fmt.Errorf("road: rebuild route geometry: %w", err)
	}
	n, err := q.RoadEditorBrokenRoutes(ctx, dbgen.RoadEditorBrokenRoutesParams{AllRoutes: all, Ids: ids})
	if err != nil {
		return 0, fmt.Errorf("road: count broken routes: %w", err)
	}
	return int(n), nil
}
