package road

// Port of roads.service.test.ts "way point dari Site Editor" (5621bd9), plus the route guard of moveNode.

import (
	"encoding/json"
	"math"
	"regexp"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
)

func (e *edEnv) nodeRow(t *testing.T, id string) (kind string, props map[string]any) {
	t.Helper()
	var raw []byte
	if err := e.pool.QueryRow(t.Context(), `SELECT kind, props FROM road_node WHERE id = $1`, id).Scan(&kind, &raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		t.Fatal(err)
	}
	return kind, props
}

func TestEditorCreateNodeSplitsSegment(t *testing.T) {
	e := edNewEnv(t)
	before := e.routesWith(t, "E05")
	// the fixture writes 900 m; a rebuilt route has the real length of E02 plus E05
	var want float64
	if err := e.pool.QueryRow(t.Context(), `SELECT sum(length_m)::float8 FROM road_segment WHERE id IN ('E02', 'E05')`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	for i := range before {
		before[i].LengthM = want
	}
	at := edAlong(t, e.graph(t), "E05", 0.5, 3)
	id, err := e.svc.CreateNode(t.Context(), CreateNodeInput{Lon: at[0], Lat: at[1], Color: new("chart-3")}, edActor)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^N-\d{3}$`).MatchString(id) {
		t.Errorf("id %q", id)
	}
	kind, props := e.nodeRow(t, id)
	if kind != "waypoint" || props["color"] != "chart-3" {
		t.Errorf("node %s %v", kind, props)
	}
	if n := e.count(t, `SELECT count(*) FROM road_segment WHERE from_node = $1 OR to_node = $1`, id); n != 2 {
		t.Errorf("segments at node %d, want 2", n)
	}
	for _, b := range before {
		var l float64
		if err := e.pool.QueryRow(t.Context(), `SELECT length_m::float8 FROM route WHERE id = $1`, b.ID).Scan(&l); err != nil {
			t.Fatal(err)
		}
		if math.Abs(l-b.LengthM) >= 1 {
			t.Errorf("route %s length %v, was %v", b.ID, l, b.LengthM)
		}
	}
	found := false
	for _, l := range e.lines() {
		if regexp.MustCompile(`"type":"road_changed"`).MatchString(l) {
			found = true
		}
	}
	if !found {
		t.Error("road_changed not published")
	}
}

func TestEditorCreateNodeRejections(t *testing.T) {
	e := edNewEnv(t)
	_, err := e.svc.CreateNode(t.Context(), CreateNodeInput{Lon: edFreeLon, Lat: edFreeLat}, edActor)
	if ae := edFail(t, err); ae.Code != apperr.CodeNodeOffRoad || ae.GetStatus() != 400 {
		t.Errorf("off road: %s %d", ae.Code, ae.GetStatus())
	}
	ws := e.nodeLonLat(t, "WS")
	_, err = e.svc.CreateNode(t.Context(), CreateNodeInput{Lon: ws[0], Lat: ws[1]}, edActor)
	if ae := edFail(t, err); ae.Code != apperr.CodeNodeExists || ae.GetStatus() != 409 {
		t.Errorf("on node: %s %d", ae.Code, ae.GetStatus())
	}
}

func TestEditorMoveNodeColorOnly(t *testing.T) {
	e := edNewEnv(t)
	at := e.nodeLonLat(t, "WS")
	if _, err := e.svc.MoveNode(t.Context(), "WS", MoveNodeInput{Color: new("chart-6"), ColorSet: true}, edActor); err != nil {
		t.Fatal(err)
	}
	if _, props := e.nodeRow(t, "WS"); props["color"] != "chart-6" {
		t.Errorf("props %v", props)
	}
	if got := e.nodeLonLat(t, "WS"); got != at {
		t.Errorf("node moved to %v from %v", got, at)
	}
	if _, err := e.svc.MoveNode(t.Context(), "WS", MoveNodeInput{ColorSet: true}, edActor); err != nil {
		t.Fatal(err)
	}
	if _, props := e.nodeRow(t, "WS"); props["color"] != nil {
		t.Errorf("color not removed: %v", props)
	}
}

func TestEditorMoveNodeOnFleetRouteNeedsConfirm(t *testing.T) {
	e := edNewEnv(t)
	ja := e.nodeLonLat(t, "JA")
	lon, lat := ja[0]+0.0002, ja[1]
	_, err := e.svc.MoveNode(t.Context(), "JA", MoveNodeInput{Lon: &lon, Lat: &lat}, edActor)
	if ae := edFail(t, err); ae.Code != apperr.CodeNodeRouteConfirm {
		t.Fatalf("got %s", ae.Code)
	}
	if got := e.nodeLonLat(t, "JA"); got != ja {
		t.Errorf("refused move still moved JA to %v", got)
	}
	if _, err := e.svc.MoveNode(t.Context(), "JA", MoveNodeInput{Lon: &lon, Lat: &lat, ConfirmRouteChange: true}, edActor); err != nil {
		t.Fatal(err)
	}
	if got := e.nodeLonLat(t, "JA"); math.Abs(got[0]-lon) > 1e-9 || math.Abs(got[1]-lat) > 1e-9 {
		t.Errorf("JA at %v, want %v %v", got, lon, lat)
	}
	for _, r := range e.routesWith(t, "E05") {
		if r.Type != "LINESTRING" {
			t.Errorf("route %s geometry %s after move", r.ID, r.Type)
		}
	}
}
