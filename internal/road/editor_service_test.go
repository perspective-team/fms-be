package road

// Port of roads.service.test.ts and road-points.test.ts (the Site Editor service) over the fixture of editor_env_test.go,
// plus what the new code must keep: the graph cache is dropped by every write, nothing is published or written by a
// refused request, ids are handed out one request at a time. Test names of the plan: TestEditResetsRoadGraph,
// TestRoadCutsOff (here TestEditorRoadCutsOff and TestEditorResetsRoadGraph).

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
)

var edRoadDefaults = CreateRoadInput{RoadName: "Jalan Uji", Kind: "access", SpeedLimitKmh: 20, WidthM: 15, TwoWay: true}

func edRoad2(code string, coords ...geo.LonLat) CreateRoadInput {
	in := edRoadDefaults
	in.RoadCode, in.Coordinates = code, coords
	return in
}

// edFail runs err through apperr and returns it, failing when the call did not fail with an apperr.Error.
func edFail(t *testing.T, err error) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want an apperr.Error, got %v", err)
	}
	return ae
}

func edWant(t *testing.T, err error, code apperr.Code, message string) {
	t.Helper()
	ae := edFail(t, err)
	if ae.Code != code || (message != "" && ae.Message != message) {
		t.Errorf("got %s %q\nwant %s %q", ae.Code, ae.Message, code, message)
	}
}

// splitE05 draws the road that splits E05: from a point 150 m beside it to its middle.
func (e *edEnv) splitE05(t *testing.T, code string) CreatedRoad {
	t.Helper()
	g := e.graph(t)
	r, err := e.svc.Create(t.Context(), edRoad2(code, edAlong(t, g, "E05", 0.5, 150), edAlong(t, g, "E05", 0.5, 5)), edActor)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type edRouteRow struct {
	ID      string
	Edges   string
	NodeIDs []string
	LengthM float64
	Type    string
}

func (e *edEnv) routesWith(t *testing.T, edge string) []edRouteRow {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT id, edges::text, node_ids, length_m::float8, GeometryType(geom) FROM route
	  WHERE edges @> $1::jsonb ORDER BY id`, `[{"edge":"`+edge+`"}]`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []edRouteRow
	for rows.Next() {
		var r edRouteRow
		if err := rows.Scan(&r.ID, &r.Edges, &r.NodeIDs, &r.LengthM, &r.Type); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestEditorCreateFromNodeToFreePoint(t *testing.T) {
	e := edNewEnv(t)
	ws := e.nodeLonLat(t, "WS")
	r, err := e.svc.Create(t.Context(), edRoad2("JC-01", geo.LonLat{ws[0] + 0.00004, ws[1]}, edFreeNorthOfWS), edActor)
	if err != nil {
		t.Fatal(err)
	}
	if r.FromNode != "WS" || !regexp.MustCompile(`^N-\d{3}$`).MatchString(r.ToNode) || len(r.Split) != 0 || r.ID != "E-001" || r.RoadCode != "JC-01" {
		t.Errorf("created %+v", r)
	}
	var source, road string
	var first geo.LonLat
	if err := e.pool.QueryRow(t.Context(), `SELECT source, road_code, ST_X(ST_StartPoint(geom)), ST_Y(ST_StartPoint(geom))
	  FROM road_segment WHERE id = $1`, r.ID).Scan(&source, &road, &first[0], &first[1]); err != nil {
		t.Fatal(err)
	}
	if source != "editor" || road != "JC-01" || first != ws {
		t.Errorf("segment source %q road %q first %v, want editor JC-01 %v (the end sticks to the node)", source, road, first, ws)
	}
	edEqualLines(t, e.lines(), edAnnounced(edActor, r.ID))
	var data string
	if err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = 'road_create' AND entity = 'road_segment' AND entity_id = $1`, r.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if want := `{"split": [], "toNode": "` + r.ToNode + `", "fromNode": "WS", "roadCode": "JC-01"}`; data != want {
		t.Errorf("audit data %s, want %s", data, want)
	}
}

type edSeg struct {
	ID, From, To, Road, Source string
	Len                        float64
}

func (e *edEnv) segmentsOf(t *testing.T, ids ...string) map[string]edSeg {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT id, from_node, to_node, road_code, source, length_m::float8 FROM road_segment WHERE id = ANY($1)`, ids)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]edSeg{}
	for rows.Next() {
		var s edSeg
		if err := rows.Scan(&s.ID, &s.From, &s.To, &s.Road, &s.Source, &s.Len); err != nil {
			t.Fatal(err)
		}
		out[s.ID] = s
	}
	return out
}

// edCheckRoutesAfterSplit: the two fleet routes got the new piece in their edge list (reversed for the return route),
// their node list and length are counted again and the geometry is one line.
func edCheckRoutesAfterSplit(t *testing.T, before, after []edRouteRow, newNode string) {
	t.Helper()
	if len(after) != len(before) {
		t.Fatalf("routes on E05 %d, were %d", len(after), len(before))
	}
	for i, a := range after {
		wantEdges := `[{"dir": "reverse", "edge": "E-001"}, {"dir": "reverse", "edge": "E05"}, {"dir": "reverse", "edge": "E02"}]`
		if a.ID == "R-F1-HAUL" {
			wantEdges = `[{"dir": "forward", "edge": "E02"}, {"dir": "forward", "edge": "E05"}, {"dir": "forward", "edge": "E-001"}]`
		}
		if a.Edges != wantEdges {
			t.Errorf("%s edges %s, want %s", a.ID, a.Edges, wantEdges)
		}
		if !slices.Contains(a.NodeIDs, newNode) || len(a.NodeIDs) != 4 {
			t.Errorf("%s node ids %v", a.ID, a.NodeIDs)
		}
		if d := a.LengthM - before[i].LengthM; d > 1000 || a.Type != "LINESTRING" {
			t.Errorf("%s length %v type %s", a.ID, a.LengthM, a.Type)
		}
	}
}

func TestEditorCreateSplitsSegment(t *testing.T) {
	e := edNewEnv(t)
	before := e.routesWith(t, "E05")
	if len(before) != 2 {
		t.Fatalf("fixture: %d routes on E05", len(before))
	}
	old := e.segmentsOf(t, "E05")["E05"]
	r := e.splitE05(t, "JC-01")
	if !slices.Equal(r.Split, []string{"E05", "E-001"}) || r.ID != "E-002" {
		t.Fatalf("created %+v", r)
	}
	segs := e.segmentsOf(t, "E05", "E-001")
	e05, piece := segs["E05"], segs["E-001"]
	if e05.To != r.ToNode {
		t.Errorf("E05 ends at %q, want the new node %q", e05.To, r.ToNode)
	}
	if piece.From != r.ToNode || piece.To != old.To || piece.Road != "HR-01" || piece.Source != "site" {
		t.Errorf("new piece %+v, want from %s to %s road HR-01 source site", piece, r.ToNode, old.To)
	}
	if d := e05.Len + piece.Len - old.Len; d > 1 || d < -1 {
		t.Errorf("lengths %v + %v vs old %v", e05.Len, piece.Len, old.Len)
	}
	edCheckRoutesAfterSplit(t, before, e.routesWith(t, "E05"), r.ToNode)
	if n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'road_split' AND entity_id = 'E05'`); n != 1 {
		t.Errorf("%d road_split rows", n)
	}
	edEqualLines(t, e.lines(), edAnnounced(edActor, "E-002", "E05", "E-001"))
}

// The automatic STA do not move when a segment is split.
func TestEditorStaStayAfterSplit(t *testing.T) {
	e := edNewEnv(t)
	hr01 := func() (labels []string, pts []geo.LonLat) {
		g, err := e.svc.Geo(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range g.Sta {
			if p.Road == "HR-01" && p.Source == "auto" {
				labels = append(labels, *p.Label)
				pts = append(pts, geo.LonLat{p.Lon, p.Lat})
			}
		}
		return
	}
	beforeLabels, beforePts := hr01()
	e.splitE05(t, "JC-01")
	afterLabels, afterPts := hr01()
	if !slices.Equal(beforeLabels, afterLabels) || len(beforeLabels) == 0 {
		t.Fatalf("labels before %v after %v", beforeLabels, afterLabels)
	}
	g := e.graph(t)
	for i := range beforePts {
		if d := edNear(beforePts[i], afterPts[i], g); d > 0.5 {
			t.Errorf("STA %s moved %v m", beforeLabels[i], d)
		}
	}
}

func TestEditorFleetRouteCanUseNewRoad(t *testing.T) {
	e := edNewEnv(t)
	lp := e.nodeLonLat(t, "LP01")
	r, err := e.svc.Create(t.Context(), edRoad2("JC-02", lp, edFreeNorthOfLP), edActor)
	if err != nil {
		t.Fatal(err)
	}
	if r.FromNode != "LP01" {
		t.Fatalf("from %s", r.FromNode)
	}
	rb, ok := RouteBetween(e.graph(t), "LP01", r.ToNode)
	if !ok || !slices.ContainsFunc(rb.Edges, func(x geo.EdgeRef) bool { return x.Edge == r.ID }) {
		t.Errorf("route %+v (%v)", rb, ok)
	}
}

func TestEditorRejections(t *testing.T) {
	e := edNewEnv(t)
	ws := e.nodeLonLat(t, "WS")
	ctx := t.Context()
	_, err := e.svc.Create(ctx, edRoad2("HR-01", ws, edFreeNorthOfWS), edActor)
	edWant(t, err, apperr.CodeRoadCodeExists, "Kode jalan HR-01 sudah dipakai. Pakai kode lain.")
	// 8 m of road
	_, err = e.svc.Create(ctx, edRoad2("JC-09", edFreeNorthOfWS, geo.LonLat{edFreeNorthOfWS[0] + 0.00009, edFreeNorthOfWS[1]}), edActor)
	edWant(t, err, apperr.CodeRoadTooShort, "Jalan terlalu pendek (minimal 20 m). Tambah titik lebih jauh.")
	// both ends on the same node
	_, err = e.svc.Create(ctx, edRoad2("JC-09", ws, edFreeNorthOfWS, geo.LonLat{ws[0] + 0.00005, ws[1]}), edActor)
	edWant(t, err, apperr.CodeRoadSameAnchor, "Kedua ujung jalan menempel ke simpul atau ruas yang sama. Pindahkan salah satu ujung.")
	// both ends on the same segment
	g := e.graph(t)
	_, err = e.svc.Create(ctx, edRoad2("JC-09", edAlong(t, g, "E05", 0.3, 4), edAlong(t, g, "E05", 0.7, 4)), edActor)
	edWant(t, err, apperr.CodeRoadSameAnchor, "")
	// a segment of the active fleet route, and a site road
	closed := false
	_, err = e.svc.Update(ctx, "E02", UpdateRoadInput{IsActive: &closed, Fields: []string{"isActive"}}, edActor)
	edWant(t, err, apperr.CodeRoadInFleet, "Ruas E02 dipakai rute fleet aktif Fleet 1. Ubah fleet di Setting fleet dulu.")
	_, err = e.svc.Remove(ctx, "E18", edActor)
	edWant(t, err, apperr.CodeRoadSite, "Jalan bawaan site tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai.")
	_, err = e.svc.Remove(ctx, "E-999", edActor)
	edWant(t, err, apperr.CodeNotFound, "Ruas jalan tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	_, err = e.svc.Update(ctx, "E-999", UpdateRoadInput{RoadName: new("x"), Fields: []string{"roadName"}}, edActor)
	edWant(t, err, apperr.CodeNotFound, "")
	// the English texts come from the catalogue
	_, err = e.svc.Create(i18n.WithLocale(ctx, i18n.LocaleEN), edRoad2("HR-01", ws, edFreeNorthOfWS), edActor)
	edWant(t, err, apperr.CodeRoadCodeExists, "Road code HR-01 is already used. Use another code.")
	// nothing was written or published by all of that
	if n := e.count(t, `SELECT count(*)::int FROM road_segment WHERE source = 'editor'`) + e.count(t, `SELECT count(*)::int FROM road_node WHERE source = 'editor'`); n != 0 {
		t.Errorf("%d editor rows after refused requests", n)
	}
	if n := e.count(t, `SELECT count(*)::int FROM audit_log`); n != 0 {
		t.Errorf("%d audit rows after refused requests", n)
	}
	edEqualLines(t, e.lines(), nil)
}

// A road drawn in the editor that a route uses cannot be deleted, only deactivated.
func TestEditorRoadUsedByRoute(t *testing.T) {
	e := edNewEnv(t)
	lp := e.nodeLonLat(t, "LP01")
	r, err := e.svc.Create(t.Context(), edRoad2("JC-03", lp, edFreeNorthOfLP), edActor)
	if err != nil {
		t.Fatal(err)
	}
	edExec(t, e.pool, `INSERT INTO route (id, name, kind, from_node, to_node, node_ids, edges, length_m) VALUES
	  ('R-C-01', 'Rute uji', 'custom', 'LP01', '`+r.ToNode+`', '{LP01,`+r.ToNode+`}', '[{"edge":"`+r.ID+`","dir":"forward"}]', 500)`)
	_, err = e.svc.Remove(t.Context(), r.ID, edActor)
	edWant(t, err, apperr.CodeRoadUsed, "Ruas ini sudah pernah dipakai rute, jadi disimpan sebagai riwayat. Nonaktifkan saja.")
	closed := false
	if _, err := e.svc.Update(t.Context(), r.ID, UpdateRoadInput{IsActive: &closed, Fields: []string{"isActive"}}, edActor); err != nil {
		t.Fatal(err)
	}
	var active bool
	if err := e.pool.QueryRow(t.Context(), `SELECT is_active FROM road_segment WHERE id = $1`, r.ID).Scan(&active); err != nil || active {
		t.Errorf("active %v (%v), want false", active, err)
	}
}

func TestEditorRemoveUnusedRoad(t *testing.T) {
	e := edNewEnv(t)
	ws := e.nodeLonLat(t, "WS")
	r, err := e.svc.Create(t.Context(), edRoad2("JC-04", ws, edFreeNorthOfWS), edActor)
	if err != nil {
		t.Fatal(err)
	}
	// a manual STA on it goes with it
	g := e.graph(t)
	if _, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: edAlong(t, g, r.ID, 0.5, 2)[0], Lat: edAlong(t, g, r.ID, 0.5, 2)[1]}, edActor); err != nil {
		t.Fatal(err)
	}
	e.lines()
	if _, err := e.svc.Remove(t.Context(), r.ID, edActor); err != nil {
		t.Fatal(err)
	}
	var seg, end, wsN, pts int
	if err := e.pool.QueryRow(t.Context(), `SELECT (SELECT count(*)::int FROM road_segment WHERE id = $1),
	  (SELECT count(*)::int FROM road_node WHERE id = $2), (SELECT count(*)::int FROM road_node WHERE id = 'WS'),
	  (SELECT count(*)::int FROM road_point)`, r.ID, r.ToNode).Scan(&seg, &end, &wsN, &pts); err != nil {
		t.Fatal(err)
	}
	if seg != 0 || end != 0 || wsN != 1 || pts != 0 {
		t.Errorf("segment %d end node %d WS %d points %d, want 0 0 1 0", seg, end, wsN, pts)
	}
	edEqualLines(t, e.lines(), edAnnounced(edActor, r.ID))
}

// The site network is a tree: a road that is the only way to FS cannot be closed or made one way.
func TestEditorRoadCutsOff(t *testing.T) {
	e := edNewEnv(t)
	closed := false
	_, err := e.svc.Update(t.Context(), "E21", UpdateRoadInput{IsActive: &closed, Fields: []string{"isActive"}}, edActor)
	edWant(t, err, apperr.CodeRoadCutsOff, "Ruas E21 satu-satunya jalan ke FS. Buat jalan pengganti dulu.")
	_, err = e.svc.Update(t.Context(), "E21", UpdateRoadInput{TwoWay: &closed, Fields: []string{"twoWay"}}, edActor)
	edWant(t, err, apperr.CodeRoadCutsOff, "")
	_, err = e.svc.Update(i18n.WithLocale(t.Context(), i18n.LocaleEN), "E21", UpdateRoadInput{IsActive: &closed, Fields: []string{"isActive"}}, edActor)
	edWant(t, err, apperr.CodeRoadCutsOff, "Segment E21 is the only road to FS. Build an alternative road first.")
	// a change that does not close anything is not checked at all
	if _, err := e.svc.Update(t.Context(), "E21", UpdateRoadInput{RoadName: new("Akses BBM baru"), Fields: []string{"roadName"}}, edActor); err != nil {
		t.Fatal(err)
	}
	// with a second road to FS, E21 may be closed
	fs := e.nodeLonLat(t, "FS")
	g := e.graph(t)
	if _, err := e.svc.Create(t.Context(), edRoad2("JC-05", fs, edAlong(t, g, "E18", 0.5, 4)), edActor); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(t.Context(), "E21", UpdateRoadInput{IsActive: &closed, Fields: []string{"isActive"}}, edActor); err != nil {
		t.Fatalf("closing E21 with a second way to FS: %v", err)
	}
	var fields string
	if err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = 'road_update' AND entity_id = 'E21' ORDER BY id DESC LIMIT 1`).Scan(&fields); err != nil || fields != `{"fields": ["isActive"]}` {
		t.Errorf("audit %s (%v)", fields, err)
	}
}

// Every write drops the cached graph at once: the next Get builds one with the new road, though the 5 s check has not
// run. A refused write keeps it.
func TestEditorResetsRoadGraph(t *testing.T) {
	e := edNewEnv(t)
	g1, err := e.roads.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := e.roads.Get(t.Context()); g != g1 {
		t.Fatal("the graph is not cached (the test would prove nothing)")
	}
	ws := e.nodeLonLat(t, "WS")
	if _, err := e.svc.Create(t.Context(), edRoad2("HR-01", ws, edFreeNorthOfWS), edActor); err == nil {
		t.Fatal("create with a used code did not fail")
	}
	if g, _ := e.roads.Get(t.Context()); g != g1 {
		t.Error("a refused create dropped the cached graph")
	}
	r, err := e.svc.Create(t.Context(), edRoad2("JC-06", ws, edFreeNorthOfWS), edActor)
	if err != nil {
		t.Fatal(err)
	}
	g2, err := e.roads.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g2.Edge(r.ID); g2 == g1 || !ok {
		t.Fatalf("after create: same graph %v, new edge known %v", g2 == g1, ok)
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"update", func() error {
			_, err := e.svc.Update(t.Context(), r.ID, UpdateRoadInput{RoadName: new("Baru"), Fields: []string{"roadName"}}, edActor)
			return err
		}},
		{"sta create", func() error {
			p := edAlong(t, e.graph(t), r.ID, 0.5, 3)
			_, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1]}, edActor)
			return err
		}},
		{"sta update", func() error {
			_, err := e.svc.UpdateSta(t.Context(), "STA-0001", UpdateStaInput{Label: new("A"), Fields: []string{"label"}}, edActor)
			return err
		}},
		{"sta delete", func() error { _, err := e.svc.RemoveSta(t.Context(), "STA-0001", edActor); return err }},
		{"delete", func() error { _, err := e.svc.Remove(t.Context(), r.ID, edActor); return err }},
	}
	prev := g2
	for _, st := range steps {
		if _, err := e.roads.Get(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		g, err := e.roads.Get(t.Context())
		if err != nil || g == prev {
			t.Fatalf("%s: graph not rebuilt (%v)", st.name, err)
		}
		prev = g
	}
	if _, ok := prev.Edge(r.ID); ok {
		t.Error("the deleted road is still in the graph")
	}
}

// A refused or failed write publishes nothing; ids are handed out one request at a time.
func TestEditorConcurrentCreate(t *testing.T) {
	e := edNewEnv(t)
	// four roads between free points far apart (a split of one segment would make them wait for each other's rows)
	type spec struct {
		code string
		a, b geo.LonLat
	}
	specs := []spec{
		{"JC-11", edFreeNorthOfWS, geo.LonLat{edFreeNorthOfWS[0] - 0.003, edFreeNorthOfWS[1]}},
		{"JC-12", geo.LonLat{116.862, -0.62}, geo.LonLat{116.866, -0.62}},
		{"JC-13", geo.LonLat{116.862, -0.63}, geo.LonLat{116.866, -0.63}},
		{"JC-14", geo.LonLat{116.862, -0.64}, geo.LonLat{116.866, -0.64}},
	}
	var wg sync.WaitGroup
	results := make([]CreatedRoad, len(specs))
	errs := make([]error, len(specs))
	for i, s := range specs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = e.svc.Create(context.WithoutCancel(t.Context()), edRoad2(s.code, s.a, s.b), edActor)
		}()
	}
	wg.Wait()
	seenSeg, seenNode := map[string]bool{}, map[string]bool{}
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("create %d: %v", i, errs[i])
		}
		if seenSeg[r.ID] || seenNode[r.FromNode] || seenNode[r.ToNode] {
			t.Errorf("an id was handed out twice: %+v", r)
		}
		seenSeg[r.ID], seenNode[r.FromNode], seenNode[r.ToNode] = true, true, true
	}
}

type edSign struct {
	ID, Seg, Dir string
	Off          float64
	Kmh          int
	Label, Src   *string
	Props        string
}

func (e *edEnv) signs(t *testing.T) []edSign {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT id, segment_id, direction, offset_m::float8, coalesce(speed_limit_kmh, 0)::int, label, source, props::text
	  FROM road_point WHERE kind = 'sign' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []edSign
	for rows.Next() {
		var p edSign
		if err := rows.Scan(&p.ID, &p.Seg, &p.Dir, &p.Off, &p.Kmh, &p.Label, &p.Src, &p.Props); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

// flat is a sign with the nullable columns as text ("" for null), to compare in one go.
func (p edSign) flat() [8]string {
	str := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	return [8]string{p.ID, p.Seg, p.Dir, strconv.FormatFloat(p.Off, 'f', -1, 64), strconv.Itoa(p.Kmh), str(p.Label), str(p.Src), p.Props}
}

// edCheckCarriedSigns: the two originals (RS-0002 past the cut moved to the new piece) and the two copies of the limit in
// force at the cut: forward 30 onto the new piece at offset 0, reverse 20 onto E05 at the cut. The copies take id, label
// and source from the sign they carry on; their offset is the cut (the reverse one) so it is not compared.
func edCheckCarriedSigns(t *testing.T, got []edSign, newPiece string) {
	t.Helper()
	if len(got) != 4 {
		t.Fatalf("%d signs, want the 2 originals and 2 copies: %+v", len(got), got)
	}
	if got[0].Seg != "E05" || got[1].Seg != newPiece {
		t.Errorf("RS-0001 on %s, RS-0002 on %s", got[0].Seg, got[1].Seg)
	}
	fwd, rev := got[2], got[3]
	fwd.ID, rev.ID, rev.Off = "", "", 0
	wantFwd := [8]string{"", newPiece, "forward", "0", "30", "Batas 30", "editor", `{"carried_from": "RS-0001"}`}
	wantRev := [8]string{"", "E05", "reverse", "0", "20", "", "dxf", `{"carried_from": "RS-0002"}`}
	if fwd.flat() != wantFwd || rev.flat() != wantRev {
		t.Errorf("copies %v and %v, want %v and %v", fwd.flat(), rev.flat(), wantFwd, wantRev)
	}
}

// Points past the cut and the speed limit in force at the cut follow a split (carrySpeedSigns).
func TestEditorSplitCarriesPointsAndSpeedSigns(t *testing.T) {
	e := edNewEnv(t)
	g := e.graph(t)
	pt := edAlong(t, g, "E05", 0.8, 3)
	sta, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: pt[0], Lat: pt[1]}, edActor)
	if err != nil {
		t.Fatal(err)
	}
	// a 30 km/h sign forward near the start and a 20 km/h reverse sign near the end of E05
	p1, p2 := edAlong(t, g, "E05", 0.1, 0), edAlong(t, g, "E05", 0.9, 0)
	edExec(t, e.pool, `INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, label, source, geom) VALUES
	  ('RS-0001', 'sign', 'E05', 60, 'forward', 'speed_limit', 30, 'Batas 30', 'editor', ST_SetSRID(ST_MakePoint(`+ftoa(p1[0])+`, `+ftoa(p1[1])+`), 4326)),
	  ('RS-0002', 'sign', 'E05', 540, 'reverse', 'speed_limit', 20, NULL, 'dxf', ST_SetSRID(ST_MakePoint(`+ftoa(p2[0])+`, `+ftoa(p2[1])+`), 4326))`)
	r := e.splitE05(t, "JC-07")
	edCheckCarriedSigns(t, e.signs(t), r.Split[1])
	// the STA past the cut moved to the new piece, same place
	var seg string
	if err := e.pool.QueryRow(t.Context(), `SELECT segment_id FROM road_point WHERE id = $1`, sta.ID).Scan(&seg); err != nil || seg != r.Split[1] {
		t.Errorf("STA on %q (%v), want %s", seg, err, r.Split[1])
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func TestEditorStaOnRoad(t *testing.T) {
	e := edNewEnv(t)
	g := e.graph(t)
	p := edAlong(t, g, "E02", 0.3, 8)
	r, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1]}, edActor)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "STA-0001" || r.SegmentID != "E02" || !regexp.MustCompile(`^STA \d+\+\d{3}$`).MatchString(r.Label) {
		t.Errorf("created %+v", r)
	}
	var dist float64
	if err := e.pool.QueryRow(t.Context(), `SELECT ST_Distance(p.geom::geography, s.geom::geography) FROM road_point p
	  JOIN road_segment s ON s.id = p.segment_id WHERE p.id = $1`, r.ID).Scan(&dist); err != nil || dist >= 0.5 {
		t.Errorf("the STA is %v m off the road (%v)", dist, err)
	}
	edEqualLines(t, e.lines(), edAnnounced(edActor, "E02"))
	edCheckManualSta(t, e, r)
	// a second click on the same point (and a retry) gives the same STA and tells nobody
	again, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1]}, edActor)
	if err != nil || !reflect.DeepEqual(again, r) {
		t.Errorf("second click %+v (%v), want %+v", again, err, r)
	}
	edEqualLines(t, e.lines(), nil)
	if n := e.count(t, `SELECT count(*)::int FROM road_point WHERE kind = 'sta'`); n != 1 {
		t.Errorf("%d STA rows", n)
	}
}

// edCheckManualSta: the manual STA is on the map as a manual feature with its label, road and no label angle.
func edCheckManualSta(t *testing.T, e *edEnv, r CreatedSta) {
	t.Helper()
	geoRes, err := e.svc.Geo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(geoRes.Sta, func(s StaItem) bool { return s.ID == r.ID })
	if i < 0 {
		t.Fatal("the STA is not on the map")
	}
	f := geoRes.Sta[i]
	if f.Source != "manual" || *f.Label != r.Label || f.Road != "HR-01" || f.Rot != nil || f.M100 {
		t.Errorf("sta feature %+v", f)
	}
}

func TestEditorStaNoRoadAndLifecycle(t *testing.T) {
	e := edNewEnv(t)
	_, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: 116.8564, Lat: -0.6358}, edActor)
	edWant(t, err, apperr.CodeStaNoRoad, "Titik STA lebih dari 30 m dari jalan. Klik lebih dekat ke jalan.")
	_, err = e.svc.UpdateSta(t.Context(), "STA-0001", UpdateStaInput{Label: new("x"), Fields: []string{"label"}}, edActor)
	edWant(t, err, apperr.CodeNotFound, "STA tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	_, err = e.svc.RemoveSta(t.Context(), "STA-0001", edActor)
	edWant(t, err, apperr.CodeNotFound, "")
	edEqualLines(t, e.lines(), nil)

	g := e.graph(t)
	p := edAlong(t, g, "E02", 0.5, 5)
	r, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1], Label: new("STA Pos Jaga")}, edActor)
	if err != nil || r.Label != "STA Pos Jaga" {
		t.Fatalf("created %+v (%v)", r, err)
	}
	inactive := false
	if _, err := e.svc.UpdateSta(t.Context(), r.ID, UpdateStaInput{Label: new("STA Pos Baru"), IsActive: &inactive, Fields: []string{"label", "isActive"}}, edActor); err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.ListSta(t.Context())
	if err != nil || len(rows) != 1 || *rows[0].Label != "STA Pos Baru" || rows[0].IsActive || rows[0].Road != "HR-01" {
		t.Fatalf("list %+v (%v)", rows, err)
	}
	// an inactive STA is listed but not on the map
	if geoRes, err := e.svc.Geo(t.Context()); err != nil || slices.ContainsFunc(geoRes.Sta, func(s StaItem) bool { return s.ID == r.ID }) {
		t.Errorf("inactive STA on the map (%v)", err)
	}
	if _, err := e.svc.RemoveSta(t.Context(), r.ID, edActor); err != nil {
		t.Fatal(err)
	}
	if rows, _ := e.svc.ListSta(t.Context()); len(rows) != 0 {
		t.Errorf("list after delete %+v", rows)
	}
	edCheckStaAudit(t, e)
}

// edCheckStaAudit: audit rows of the STA are entity road_segment with the id of the segment.
func edCheckStaAudit(t *testing.T, e *edEnv) {
	t.Helper()
	for action, want := range map[string]string{
		"road_sta_create": `{"id": "STA-0001", "label": "STA Pos Jaga"}`,
		"road_sta_update": `{"id": "STA-0001", "fields": ["label", "isActive"]}`,
		"road_sta_delete": `{"id": "STA-0001"}`,
	} {
		var data string
		if err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = $1 AND entity = 'road_segment' AND entity_id = 'E02'`, action).Scan(&data); err != nil || data != want {
			t.Errorf("%s audit %q (%v), want %q", action, data, err, want)
		}
	}
}

// The segment a STA sits on is split: the STA moves to the new piece at the same place.
func TestEditorStaMovesWhenSegmentSplits(t *testing.T) {
	e := edNewEnv(t)
	g := e.graph(t)
	p := edAlong(t, g, "E02", 0.8, 3)
	r, err := e.svc.CreateSta(t.Context(), CreateStaInput{Lon: p[0], Lat: p[1]}, edActor)
	if err != nil {
		t.Fatal(err)
	}
	pos := func() (seg string, c geo.LonLat, off float64) {
		if err := e.pool.QueryRow(t.Context(), `SELECT segment_id, ST_X(geom), ST_Y(geom), offset_m::float8 FROM road_point WHERE id = $1`, r.ID).Scan(&seg, &c[0], &c[1], &off); err != nil {
			t.Fatal(err)
		}
		return
	}
	_, beforeC, beforeOff := pos()
	if _, err := e.svc.Create(t.Context(), edRoad2("JC-01", edAlong(t, g, "E02", 0.5, 150), edAlong(t, g, "E02", 0.5, 2)), edActor); err != nil {
		t.Fatal(err)
	}
	seg, c, off := pos()
	if seg == "E02" || !regexp.MustCompile(`^E-\d{3}$`).MatchString(seg) || c != beforeC || off >= beforeOff {
		t.Errorf("after the split: segment %s coordinates %v (was %v) offset %v (was %v)", seg, c, beforeC, off, beforeOff)
	}
}

// A body the schema accepts but whose road is invalid for the database state never leaves half a write: the node a failed
// create made is rolled back with the rest.
func TestEditorFailedCreateRollsBack(t *testing.T) {
	e := edNewEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.svc.Create(ctx, edRoad2("JC-01", edFreeNorthOfWS, edFreeNorthOfLP), edActor); err == nil {
		t.Fatal("create with a cancelled context did not fail")
	}
	if n := e.count(t, `SELECT count(*)::int FROM road_node WHERE source = 'editor'`); n != 0 {
		t.Errorf("%d editor nodes left", n)
	}
	edEqualLines(t, e.lines(), nil)
}
