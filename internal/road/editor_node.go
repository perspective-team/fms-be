package road

// Way points and hinges of the Site Editor (M:roads/roads.service.ts moveNodeTx, rebuildRoutesThrough, nodeRouteUse,
// moveNode, createNode, and the coordinates branch of updateRoad; old 1cc71e5, 5621bd9). A node moved bends the segments
// at it (fully at the node, fading along the line); the routes through those segments keep their edge list and get a
// new length and line.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	// nodeMinGapM is NODE_MIN_GAP_M: a new way point closer than this to an end of its segment is refused (m).
	nodeMinGapM = 5

	nodeKindWaypoint = "waypoint"

	auditNodeColor  = "road_node_color"
	auditNodeMove   = "road_node_move"
	auditNodeCreate = "road_node_create"
)

// LockIDs is lockIds for a caller outside the package (the geofence editor): road ids handed out one request at a time.
func (s *EditorService) LockIDs(ctx context.Context, tx pgx.Tx) error { return lockIDs(ctx, tx) }

// NodeForUpdate is nodeForUpdate for the geofence editor: the node locked, nil when there is none.
func (s *EditorService) NodeForUpdate(ctx context.Context, tx pgx.Tx, id string) (*NodeRow, error) {
	return nodeForUpdate(ctx, tx, id)
}

// AuditNode is `repo.audit(..., 'road_node')`: an audit row of a node.
func (s *EditorService) AuditNode(ctx context.Context, tx pgx.Tx, actor, action, id string, data any) error {
	return auditAs(ctx, tx, actor, action, id, data, entityNode)
}

// BuildGraph is buildRoadGraph(tx): the graph as the transaction sees it (not the cache).
func (s *EditorService) BuildGraph(ctx context.Context, tx pgx.Tx) (*geo.RoadGraph, error) {
	return buildGraph(ctx, tx)
}

// Graph is the cached road graph of the process (roadGraph()).
func (s *EditorService) Graph(ctx context.Context) (*geo.RoadGraph, error) { return s.roads.Get(ctx) }

// moveHinges is the coordinates branch of updateRoad: an active fleet route through the segment needs
// confirmRouteChange (409), both ends stay at their nodes, then points and routes follow the new line.
func (s *EditorService) moveHinges(ctx context.Context, tx pgx.Tx, id string, patch UpdateRoadInput) error {
	if !patch.ConfirmRouteChange {
		fleet, err := activeFleetUsing(ctx, tx, id)
		if err != nil {
			return err
		}
		if fleet != "" {
			return apperr.New(apperr.CodeRoadRouteConfirm, i18n.Tr(ctx,
				"Ruas {0} dipakai rute fleet aktif {1}. Rute ikut dihitung ulang. Konfirmasi dulu sebelum menyimpan.", id, fleet), nil)
		}
	}
	from, to, ok, err := segmentEnds(ctx, tx, id)
	if err != nil {
		return err
	}
	line := append([]geo.LonLat(nil), patch.Coordinates...)
	if ok {
		line[0], line[len(line)-1] = from, to
	}
	if err := setSegmentLine(ctx, tx, id, line); err != nil {
		return err
	}
	if err := replacePointsOnSegment(ctx, tx, id); err != nil {
		return err
	}
	return s.rebuildRoutesThrough(ctx, tx, []string{id}, "engsel ruas "+id+" diubah")
}

// MoveNodeTx is moveNodeTx: inside an open transaction that holds LockIDs, the node moves, the segments at it bend,
// their points follow, and the routes through segmentIDs are written again. Confirming the fleet routes is the
// caller's job (a dragged way point, or the stop point that follows its work area).
func (s *EditorService) MoveNodeTx(ctx context.Context, tx pgx.Tx, id string, to geo.LonLat, props json.RawMessage, segmentIDs []string) error {
	if err := moveNodeGeom(ctx, tx, id, to, props); err != nil {
		return err
	}
	lines, err := segmentLinesAtNode(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, sg := range lines {
		end := geo.WarpEnd
		switch {
		case sg.FromNode == id && sg.ToNode == id:
			end = geo.WarpBoth
		case sg.FromNode == id:
			end = geo.WarpStart
		}
		if err := setSegmentLine(ctx, tx, sg.ID, geo.WarpLineEnd(sg.Coordinates, to, end, s.proj, geo.NodeWarpM)); err != nil {
			return err
		}
	}
	if err := replacePointsAtNode(ctx, tx, id); err != nil {
		return err
	}
	return s.rebuildRoutesThrough(ctx, tx, segmentIDs, "simpul "+id+" digeser")
}

// rebuildRoutesThrough: the line of a segment changed, so the routes through it get a new length and line (their edge
// list stays: the segment ids do not change).
func (s *EditorService) rebuildRoutesThrough(ctx context.Context, tx pgx.Tx, segmentIDs []string, why string) error {
	var routes []routeEdges
	seen := map[string]int{}
	for _, edgeID := range segmentIDs {
		using, err := routesUsing(ctx, tx, edgeID)
		if err != nil {
			return err
		}
		for _, r := range using {
			if i, ok := seen[r.ID]; ok { // Map.set keeps the first place, the last value
				routes[i] = r
				continue
			}
			seen[r.ID] = len(routes)
			routes = append(routes, r)
		}
	}
	if len(routes) == 0 {
		return nil
	}
	g, err := buildGraph(ctx, tx)
	if err != nil {
		return err
	}
	ids := make([]string, len(routes))
	for i, r := range routes {
		sum := 0.0
		for _, e := range r.Edges {
			if edge, ok := g.Edge(e.Edge); ok {
				sum += edge.LengthM
			}
		}
		lengthM := jsmath.Round(float64(sum*lengthScale)) / lengthScale
		if err := updateRouteEdges(ctx, tx, r.ID, r.Edges, g.NodeSequence(r.Edges, r.FromNode), lengthM); err != nil {
			return err
		}
		ids[i] = r.ID
	}
	broken, err := RebuildRouteGeom(ctx, tx, ids)
	if err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("road: %d rute gagal dibangun ulang setelah %s", broken, why)
	}
	return nil
}

// NodeRouteUse is nodeRouteUse: the segments at the node and the name of the first active fleet whose route passes one
// of them ("" when none).
func (s *EditorService) NodeRouteUse(ctx context.Context, tx pgx.Tx, id string) (segmentIDs []string, fleet string, err error) {
	if segmentIDs, err = segmentIDsAtNode(ctx, tx, id); err != nil {
		return nil, "", err
	}
	for _, edgeID := range segmentIDs {
		if fleet, err = activeFleetUsing(ctx, tx, edgeID); err != nil || fleet != "" {
			return segmentIDs, fleet, err
		}
	}
	return segmentIDs, "", nil
}

// withColor is `{...props}` with color set, or deleted for null; unchanged when the colour was not sent.
func withColor(raw json.RawMessage, in MoveNodeInput) (json.RawMessage, error) {
	props := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &props) != nil || props == nil {
		props = map[string]json.RawMessage{}
	}
	if in.ColorSet {
		if in.Color == nil {
			delete(props, keyColor)
		} else {
			c, err := json.Marshal(*in.Color)
			if err != nil {
				return nil, err
			}
			props[keyColor] = c
		}
	}
	return json.Marshal(props)
}

// checkNodeRoutes: 409 NODE_ROUTE_CONFIRM when a segment at node id is on the route of an active fleet.
func checkNodeRoutes(ctx context.Context, tx pgx.Tx, id string, segs []string) error {
	for _, edgeID := range segs {
		fleet, err := activeFleetUsing(ctx, tx, edgeID)
		if err != nil {
			return err
		}
		if fleet != "" {
			return apperr.New(apperr.CodeNodeRouteConfirm, i18n.Tr(ctx,
				"Simpul {0} dipakai rute fleet aktif {1}. Rute ikut dihitung ulang. Konfirmasi dulu sebelum menggeser.", id, fleet), nil)
		}
	}
	return nil
}

// MoveNode is moveNode:a way point dragged (and/or a new colour). Only a colour: the place, segments and routes stay.
// A move through an active fleet route needs confirmRouteChange (409 NODE_ROUTE_CONFIRM).
func (s *EditorService) MoveNode(ctx context.Context, id string, in MoveNodeInput, actor string) (string, error) {
	var affected []string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// lock order as createRoad: the ids first, then the node row
		if err := lockIDs(ctx, tx); err != nil {
			return err
		}
		cur, err := nodeForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur == nil {
			return apperr.NotFound(ctx, i18n.Tr(ctx, "Simpul jalan"))
		}
		props, err := withColor(cur.Props, in)
		if err != nil {
			return err
		}
		if in.Lon == nil || in.Lat == nil {
			if err := setNodeProps(ctx, tx, id, props); err != nil {
				return err
			}
			return auditAs(ctx, tx, actor, auditNodeColor, id, map[string]*string{keyColor: in.Color}, entityNode)
		}
		segs, err := segmentIDsAtNode(ctx, tx, id)
		if err != nil {
			return err
		}
		if !in.ConfirmRouteChange {
			if err := checkNodeRoutes(ctx, tx, id, segs); err != nil {
				return err
			}
		}
		to := geo.LonLat{*in.Lon, *in.Lat}
		if err := s.MoveNodeTx(ctx, tx, id, to, props, segs); err != nil {
			return err
		}
		data := map[string]any{"lon": *in.Lon, "lat": *in.Lat, "segments": segs}
		if in.ColorSet {
			data[keyColor] = in.Color
		}
		affected = segs
		return auditAs(ctx, tx, actor, auditNodeMove, id, data, entityNode)
	})
	if err != nil {
		return "", err
	}
	if affected == nil {
		affected = []string{}
	}
	s.Announce(ctx, affected, actor)
	return id, nil
}

// CreateNode is createNode: the clicked point sticks to the nearest active segment (25 m at most), which is split
// there; the node is a `waypoint`. 409 NODE_EXISTS near a node or an end of the segment, 400 NODE_OFF_ROAD off the road.
func (s *EditorService) CreateNode(ctx context.Context, in CreateNodeInput, actor string) (string, error) {
	var nodeID string
	var segs []string
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockIDs(ctx, tx); err != nil {
			return err
		}
		g, err := buildGraph(ctx, tx)
		if err != nil {
			return err
		}
		snap := geo.SnapEndpoint(g, geo.LonLat{in.Lon, in.Lat}, snapMaxM)
		switch snap.Kind {
		case geo.SnapNode:
			return apperr.New(apperr.CodeNodeExists, i18n.Tr(ctx,
				"Sudah ada simpul {0} di dekat titik ini. Klik lebih jauh dari simpul itu.", snap.NodeID), nil)
		case geo.SnapFree:
			return apperr.New(apperr.CodeNodeOffRoad,
				i18n.Tr(ctx, "Way point harus di atas jalan. Klik di garis jalan, maksimal 25 m darinya."), nil)
		}
		length := 0.0
		if e, ok := g.Edge(snap.EdgeID); ok {
			length = e.LengthM
		}
		if snap.AtM < nodeMinGapM || snap.AtM > length-nodeMinGapM {
			return apperr.New(apperr.CodeNodeExists, i18n.Tr(ctx,
				"Titik ini terlalu dekat ujung ruas {0}. Klik lebih ke tengah ruas.", snap.EdgeID), nil)
		}
		id, newEdgeID, err := s.SplitSegment(ctx, tx, snap.EdgeID, snap.AtM, i18n.Tr(ctx, "Way point"), actor, nodeKindWaypoint)
		if err != nil {
			return err
		}
		if in.Color != nil && *in.Color != "" {
			props, err := json.Marshal(map[string]string{keyColor: *in.Color})
			if err != nil {
				return err
			}
			if err := setNodeProps(ctx, tx, id, props); err != nil {
				return err
			}
		}
		nodeID, segs = id, []string{snap.EdgeID, newEdgeID}
		data := struct {
			Segment    string  `json:"segment"`
			NewSegment string  `json:"newSegment"`
			Color      *string `json:"color"`
		}{snap.EdgeID, newEdgeID, in.Color}
		return auditAs(ctx, tx, actor, auditNodeCreate, id, data, entityNode)
	})
	if err != nil {
		return "", err
	}
	s.Announce(ctx, segs, actor)
	return nodeID, nil
}
