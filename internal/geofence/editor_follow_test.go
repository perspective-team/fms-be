package geofence

// Port of the "kotak antrian" cases 1cc71e5/5621bd9 added to geofences.service.test.ts: an area dropped in the middle of a
// road splits it, a moved area carries its queue box (refused when the box lands on another work area), request
// material hides the box and gives it back, and a moved processor drags the road end of its stop point along.

import (
	"math"
	"regexp"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
)

func TestEditorProcessorMidRoadSplits(t *testing.T) {
	e := newEnv(t)
	g := e.geo(t, `(SELECT ST_Buffer(ST_LineInterpolatePoint(geom, 0.5)::geography, 30)::geometry FROM road_segment WHERE id = 'E05')`)
	var before int
	e.scan(t, `SELECT count(*)::int FROM road_segment`, &before)
	in := front(g)
	in.Type, in.Name = typeDumping, "Disposal tengah road"
	r, err := e.svc.Create(t.Context(), in, admin)
	mustOK(t, err)
	var node, kind *string
	if err := e.pool.QueryRow(t.Context(), `SELECT g.node_id, n.kind FROM geofence g LEFT JOIN road_node n ON n.id = g.node_id
		WHERE g.id = $1`, r.ID).Scan(&node, &kind); err != nil {
		t.Fatal(err)
	}
	if node == nil || !regexp.MustCompile(`^N-\d{3}$`).MatchString(*node) || kind == nil || *kind != "dump_point" {
		t.Errorf("node %v kind %v", node, kind)
	}
	var after int
	e.scan(t, `SELECT count(*)::int FROM road_segment`, &after)
	if after != before+1 {
		t.Errorf("segments %d, want %d", after, before+1)
	}
}

func TestEditorMoveBoxOntoOtherAreaRefused(t *testing.T) {
	e := newEnv(t)
	// W moved by the distance from its box centre to the centre of another area, so the box lands on that area
	g := e.geo(t, `(SELECT ST_Translate(w.geom, ST_X(ST_Centroid(o.geom)) - ST_X(ST_Centroid(d.geom)), ST_Y(ST_Centroid(o.geom)) - ST_Y(ST_Centroid(d.geom)))
		FROM geofence w, geofence d, geofence o WHERE w.id = 'GF-LZ-01' AND d.id = 'GF-DS-LZ-01' AND o.id = 'GF-LZ-02')`)
	const shapes = `SELECT string_agg(ST_AsText(geom), '|' ORDER BY id) FROM geofence WHERE id IN ('GF-LZ-01', 'GF-DS-LZ-01')`
	before := *e.text(t, shapes)
	_, err := e.svc.Update(t.Context(), "GF-LZ-01", UpdateInput{Geometry: &g, Keys: []string{keyGeometry}}, admin)
	if ae := appErr(t, err, apperr.CodeDestinationMoveOverlap); ae.GetStatus() != 400 {
		t.Errorf("status %d", ae.GetStatus())
	}
	if after := *e.text(t, shapes); after != before {
		t.Error("a refused move changed the shapes")
	}
}

func TestEditorUrgentHidesAndRestoresBox(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.exec(t, `UPDATE geofence SET material_code = COALESCE(material_code, 'OB') WHERE id = 'GF-DZ-T1'`)
	box := func() (id string, active bool, shape string) {
		e.scan(t, `SELECT id, is_active, ST_AsText(geom) FROM geofence WHERE type = 'destination' AND parent_id = 'GF-DZ-T1'`, &id, &active, &shape)
		return id, active, shape
	}
	_, active, before := box()
	if !active {
		t.Fatal("box of GF-DZ-T1 not active at start")
	}
	_, err := e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{Urgent: new(true), Keys: []string{"urgent"}}, admin)
	mustOK(t, err)
	if _, active, _ := box(); active {
		t.Error("box still active with request material on")
	}
	_, err = e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{Urgent: new(false), Keys: []string{"urgent"}}, admin)
	mustOK(t, err)
	if _, active, shape := box(); !active || shape != before {
		t.Errorf("box active %v, same shape %v", active, shape == before)
	}
}

// stopNode is the stop point of GF-DZ-T1 and where it is.
func (e *env) stopNode(t *testing.T) (id string, lon, lat float64) {
	t.Helper()
	e.scan(t, `SELECT g.node_id, ST_X(n.geom), ST_Y(n.geom) FROM geofence g JOIN road_node n ON n.id = g.node_id
		WHERE g.id = 'GF-DZ-T1'`, &id, &lon, &lat)
	return id, lon, lat
}

func (e *env) nodeText(t *testing.T, id string) string {
	t.Helper()
	return *e.text(t, `SELECT ST_AsText(geom) FROM road_node WHERE id = $1`, id)
}

func TestEditorProcessorMovedNodeFollows(t *testing.T) {
	e := newEnv(t)
	node, lon, lat := e.stopNode(t)
	const d = 0.0004 // about 45 m east
	g := e.geo(t, `(SELECT ST_Translate(geom, 0.0004, 0) FROM geofence WHERE id = 'GF-DZ-T1')`)
	_, err := e.svc.Update(t.Context(), "GF-DZ-T1", UpdateInput{Geometry: &g, ConfirmRouteChange: true, Keys: []string{keyGeometry}}, admin)
	mustOK(t, err)
	var aLon, aLat float64
	if err := e.pool.QueryRow(t.Context(), `SELECT ST_X(geom), ST_Y(geom) FROM road_node WHERE id = $1`, node).Scan(&aLon, &aLat); err != nil {
		t.Fatal(err)
	}
	if math.Abs(aLon-(lon+d)) > 5e-6 || math.Abs(aLat-lat) > 5e-6 {
		t.Errorf("node at %v %v, want %v %v", aLon, aLat, lon+d, lat)
	}
	rows, err := e.pool.Query(t.Context(), `SELECT ST_Distance(CASE WHEN s.from_node = n.id THEN ST_StartPoint(s.geom) ELSE ST_EndPoint(s.geom) END::geography,
		n.geom::geography) FROM road_segment s JOIN road_node n ON n.id = $1 WHERE s.from_node = n.id OR s.to_node = n.id`, node)
	mustOK(t, err)
	defer rows.Close()
	ends := 0
	for rows.Next() {
		var dist float64
		mustOK(t, rows.Scan(&dist))
		if dist >= 0.5 {
			t.Errorf("segment end %v m from the node", dist)
		}
		ends++
	}
	if ends == 0 {
		t.Error("no segment at the node")
	}
}

func TestEditorShapeOnlyKeepsRoad(t *testing.T) {
	e := newEnv(t)
	node, _, _ := e.stopNode(t)
	before := e.nodeText(t, node)
	g := e.geo(t, `(SELECT ST_Scale(geom, 'POINT(1.02 1.02)'::geometry, ST_Centroid(geom)) FROM geofence WHERE id = 'GF-DZ-T1')`)
	_, err := e.svc.Update(t.Context(), "GF-DZ-T1", UpdateInput{Geometry: &g, ConfirmRouteChange: true, Keys: []string{keyGeometry}}, admin)
	mustOK(t, err)
	if after := e.nodeText(t, node); after != before {
		t.Errorf("node %s moved: %s to %s", node, before, after)
	}
}

func TestEditorRoadEndStaysWhenOffOrOutside(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	// the fleets of this area are switched off: the case is about the road end, not the stop point of a fleet
	e.exec(t, `UPDATE fleet SET is_active = false WHERE dump_geofence_id = 'GF-DZ-T1' OR load_geofence_id = 'GF-DZ-T1'`)
	node, _, _ := e.stopNode(t)
	before := e.nodeText(t, node)
	// about 11 m: the node is still near the area, but the switch is off
	g1 := e.geo(t, `(SELECT ST_Translate(geom, 0.0001, 0) FROM geofence WHERE id = 'GF-DZ-T1')`)
	_, err := e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{Geometry: &g1, MoveRoadEnd: new(false), ConfirmRouteChange: true, Keys: []string{keyGeometry}}, admin)
	mustOK(t, err)
	if got := e.nodeText(t, node); got != before {
		t.Errorf("moveRoadEnd false moved the node: %s", got)
	}
	// the node is already far outside the area (moved by itself): the area moves again, the node stays
	e.exec(t, `UPDATE road_node SET geom = ST_Translate(geom, 0, -0.002) WHERE id = $1`, node)
	e.exec(t, `UPDATE geofence SET node_id = $1 WHERE id = 'GF-DZ-T1'`, node)
	moved := e.nodeText(t, node)
	g2 := e.geo(t, `(SELECT ST_Translate(geom, -0.0001, 0) FROM geofence WHERE id = 'GF-DZ-T1')`)
	_, err = e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{Geometry: &g2, ConfirmRouteChange: true, Keys: []string{keyGeometry}}, admin)
	mustOK(t, err)
	if got := e.nodeText(t, node); got != moved {
		t.Errorf("node outside the area moved: %s", got)
	}
}
