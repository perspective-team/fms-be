package road

// The parity cases of parity/cases/roads/ run on the bka seed; this runs the same requests against the seed here, so a
// wrong expectation in a case (a status that the data does not give) shows without the parity stack.

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// edBka is the editor on the bka seed with the site clock pinned.
func edBka(t *testing.T) (*pgxpool.Pool, *EditorService) {
	t.Helper()
	pool := migratetest.Migrated(t)
	loadBka(t, pool)
	rdb := testenv.Redis(t)
	edClearRedis(t, rdb)
	t.Cleanup(func() { edClearRedis(t, rdb) })
	if err := rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", edSimNow).Err(); err != nil {
		t.Fatal(err)
	}
	return pool, NewEditorService(pool, rdb, NewGraphCache(pool))
}

var (
	edWsEnd = geo.LonLat{116.85642, -0.633127} // 3.6 m off the seeded node WS
	edFree  = geo.LonLat{116.8564, -0.6358}    // more than 250 m from any road
)

func TestEditorOnBkaSeed(t *testing.T) {
	pool, svc := edBka(t)
	edBkaRefusals(t, svc)
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM audit_log) + (SELECT count(*) FROM road_point) +
	  (SELECT count(*) FROM road_segment WHERE source = 'editor') + (SELECT count(*) FROM road_node WHERE source = 'editor')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the refusals wrote %d rows (%v)", n, err)
	}
	edBkaLifecycle(t, pool, svc)
	edBkaSta(t, svc)
	edBkaNodes(t, pool, svc)
	edBkaHinges(t, pool, svc)
}

// edBkaNodes is roads-nodes: refusals that move nothing, then a colour set on WS and taken off.
func edBkaNodes(t *testing.T, pool *pgxpool.Pool, svc *EditorService) {
	t.Helper()
	ctx, actor := t.Context(), "dispatcher"
	_, err := svc.CreateNode(ctx, CreateNodeInput{Lon: edFree[0], Lat: edFree[1]}, actor)
	edWant(t, err, apperr.CodeNodeOffRoad, "")
	_, err = svc.CreateNode(ctx, CreateNodeInput{Lon: 116.856384, Lat: -0.633127}, actor)
	edWant(t, err, apperr.CodeNodeExists, "")
	_, err = svc.MoveNode(ctx, "N-999", MoveNodeInput{Color: new("chart-1"), ColorSet: true}, actor)
	edWant(t, err, apperr.CodeNotFound, "")
	_, err = svc.MoveNode(ctx, "J3", MoveNodeInput{Lon: new(116.8), Lat: new(-0.6)}, actor)
	edWant(t, err, apperr.CodeNodeRouteConfirm, "")
	_, err = svc.Update(ctx, "E05", UpdateRoadInput{Coordinates: []geo.LonLat{{116.8, -0.6}, {116.81, -0.61}}}, actor)
	edWant(t, err, apperr.CodeRoadRouteConfirm, "")
	for _, c := range []*string{new("chart-3"), nil} {
		if _, err := svc.MoveNode(ctx, "WS", MoveNodeInput{Color: c, ColorSet: true}, actor); err != nil {
			t.Fatal(err)
		}
	}
	var props string
	if err := pool.QueryRow(ctx, `SELECT props::text FROM road_node WHERE id = 'WS'`).Scan(&props); err != nil || props != `{"facility": "workshop"}` {
		t.Errorf("WS props %s (%v)", props, err)
	}
}

// edBkaHinges is roads-hinges: a bend added in the middle of a new road keeps both ends at their nodes.
func edBkaHinges(t *testing.T, pool *pgxpool.Pool, svc *EditorService) {
	t.Helper()
	ctx, actor := t.Context(), "dispatcher"
	r, err := svc.Create(ctx, edRoad2("JC-02", edWsEnd, edFree), actor)
	if err != nil {
		t.Fatal(err)
	}
	line := []geo.LonLat{{116.8565, -0.6332}, {116.8572, -0.6345}, {116.8563, -0.6359}}
	if _, err := svc.Update(ctx, r.ID, UpdateRoadInput{Coordinates: line}, actor); err != nil {
		t.Fatal(err)
	}
	var n int
	var off float64
	if err := pool.QueryRow(ctx, `SELECT ST_NPoints(s.geom), ST_Distance(ST_StartPoint(s.geom), a.geom) + ST_Distance(ST_EndPoint(s.geom), b.geom)
	  FROM road_segment s JOIN road_node a ON a.id = s.from_node JOIN road_node b ON b.id = s.to_node WHERE s.id = $1`, r.ID).Scan(&n, &off); err != nil {
		t.Fatal(err)
	}
	if n != 3 || off > 1e-9 {
		t.Errorf("points %d, ends %v off their nodes", n, off)
	}
	if _, err := svc.Remove(ctx, r.ID, actor); err != nil {
		t.Fatal(err)
	}
}

// edBkaRefusals are the requests of roads-guards.
func edBkaRefusals(t *testing.T, svc *EditorService) {
	t.Helper()
	ctx, actor := t.Context(), "dispatcher"
	_, err := svc.Create(ctx, edRoad2("HR-01", edWsEnd, edFree), actor)
	edWant(t, err, apperr.CodeRoadCodeExists, "")
	_, err = svc.Create(ctx, edRoad2("JC-09", edFree, geo.LonLat{116.85649, -0.6358}), actor)
	edWant(t, err, apperr.CodeRoadTooShort, "")
	_, err = svc.Create(ctx, edRoad2("JC-09", edWsEnd, edFree, geo.LonLat{116.8564, -0.63312}), actor)
	edWant(t, err, apperr.CodeRoadSameAnchor, "")
	off := false
	for _, c := range []struct {
		id    string
		patch UpdateRoadInput
		code  apperr.Code
		msg   string
	}{
		{"E05", UpdateRoadInput{IsActive: &off, Fields: []string{"isActive"}}, apperr.CodeRoadInFleet, "Ruas E05 dipakai rute fleet aktif Fleet EX-01. Ubah fleet di Setting fleet dulu."},
		{"E05", UpdateRoadInput{TwoWay: &off, Fields: []string{"twoWay"}}, apperr.CodeRoadInFleet, ""},
		{"E21", UpdateRoadInput{IsActive: &off, Fields: []string{"isActive"}}, apperr.CodeRoadCutsOff, "Ruas E21 satu-satunya jalan ke FS. Buat jalan pengganti dulu."},
		{"E21", UpdateRoadInput{TwoWay: &off, Fields: []string{"twoWay"}}, apperr.CodeRoadCutsOff, ""},
		{"E-404", UpdateRoadInput{RoadName: new("Baru"), Fields: []string{"roadName"}}, apperr.CodeNotFound, ""},
	} {
		_, err := svc.Update(ctx, c.id, c.patch, actor)
		edWant(t, err, c.code, c.msg)
	}
	_, err = svc.Remove(ctx, "E18", actor)
	edWant(t, err, apperr.CodeRoadSite, "")
	_, err = svc.Remove(ctx, "E-404", actor)
	edWant(t, err, apperr.CodeNotFound, "")
	_, err = svc.CreateSta(ctx, CreateStaInput{Lon: edFree[0], Lat: edFree[1]}, actor)
	edWant(t, err, apperr.CodeStaNoRoad, "")
}

// edBkaLifecycle is roads-lifecycle: drawn from WS, closed, opened, deleted.
func edBkaLifecycle(t *testing.T, pool *pgxpool.Pool, svc *EditorService) {
	t.Helper()
	ctx, actor := t.Context(), "dispatcher"
	r, err := svc.Create(ctx, edRoad2("JC-01", edWsEnd, edFree), actor)
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "E-001" || r.FromNode != "WS" || r.ToNode != "N-001" || len(r.Split) != 0 {
		t.Fatalf("created %+v", r)
	}
	off := false
	if _, err := svc.Update(ctx, r.ID, UpdateRoadInput{IsActive: &off, Fields: []string{"isActive"}}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, r.ID, UpdateRoadInput{TwoWay: &off, IsActive: new(true), Fields: []string{"twoWay", "isActive"}}, actor); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Geo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Remove(ctx, r.ID, actor); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM road_segment WHERE source = 'editor') + (SELECT count(*) FROM road_node WHERE source = 'editor')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d editor rows after the delete (%v)", n, err)
	}
}

// edBkaSta is roads-sta: 4 m off the fuel station end of E21.
func edBkaSta(t *testing.T, svc *EditorService) {
	t.Helper()
	ctx, actor := t.Context(), "dispatcher"
	sta, err := svc.CreateSta(ctx, CreateStaInput{Lon: 116.854358, Lat: -0.627474}, actor)
	if err != nil {
		t.Fatal(err)
	}
	if sta.ID != "STA-0001" || sta.SegmentID != "E21" {
		t.Errorf("sta %+v, want STA-0001 on E21", sta)
	}
	if again, err := svc.CreateSta(ctx, CreateStaInput{Lon: 116.854358, Lat: -0.627474}, actor); err != nil || again != sta {
		t.Errorf("second click %+v (%v), want %+v", again, err, sta)
	}
	if _, err := svc.RemoveSta(ctx, sta.ID, actor); err != nil {
		t.Fatal(err)
	}
}
