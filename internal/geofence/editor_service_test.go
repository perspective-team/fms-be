package geofence

// Ported one to one from geofences.service.test.ts (each old `it` is a t.Run; the old tests rolled back each case, so
// the cases of one test are ordered not to see each other), plus the named Review Focus tests.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

var square = Geometry{Type: geomPolygon, Coordinates: [][][][2]jsjson.Num{{{
	{116.85, -0.62}, {116.851, -0.62}, {116.851, -0.621}, {116.85, -0.621}, {116.85, -0.62},
}}}}

// geofences service material + fleet guards.
func TestEditorMaterialAndFleetGuard(t *testing.T) {
	e := newEnv(t)
	t.Run("create area muat dengan material tidak dikenal 400 MATERIAL_UNKNOWN", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		in := front(square)
		in.Name, in.MaterialCode = "Area muat uji", strp("GONE")
		_, err := e.svc.Create(ctx, in, admin)
		appErr(t, err, apperr.CodeMaterialUnknown)
	})
	t.Run("update geofence dengan material tidak dikenal 400", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		id := *e.text(t, `SELECT id FROM geofence WHERE type = 'loading' ORDER BY id LIMIT 1`)
		_, err := e.svc.Update(ctx, id, UpdateInput{MaterialCode: Opt[string]{Set: true, Val: strp("GONE")}, Keys: []string{keyMaterial}}, admin)
		appErr(t, err, apperr.CodeMaterialUnknown)
	})
	t.Run("area muat/buang fleet aktif: ganti tipe, excavator, atau nonaktifkan 409, geometri boleh", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		var load, dump, name string
		e.scan(t, `SELECT load_geofence_id, dump_geofence_id, name FROM fleet WHERE is_active AND load_geofence_id IS NOT NULL
			AND dump_geofence_id IS NOT NULL ORDER BY id LIMIT 1`, &load, &dump, &name)
		off := false
		for _, p := range []UpdateInput{
			{Type: strp(typeDumping), Keys: []string{"type"}},
			{LoaderUnitID: Opt[string]{Set: true, Val: strp("EX-05")}, Keys: []string{keyLoader}},
			{IsActive: &off, Keys: []string{keyActive}},
		} {
			_, err := e.svc.Update(ctx, load, p, admin)
			if ae := appErr(t, err, apperr.CodeGeofenceInFleet); !strings.Contains(ae.Message, name) {
				t.Errorf("message %q lacks %s", ae.Message, name)
			}
		}
		_, err := e.svc.Update(ctx, dump, UpdateInput{IsActive: &off, Keys: []string{keyActive}}, admin)
		appErr(t, err, apperr.CodeGeofenceInFleet)
		// name and speed limit stay allowed
		r, err := e.svc.Update(ctx, load, UpdateInput{Name: strp("Area muat uji"), Keys: []string{"name"}}, admin)
		mustOK(t, err)
		if r.ID != load {
			t.Errorf("id %s", r.ID)
		}
	})
}

// Two admins edit the same geofence: the second save with the old updatedAt is 409 GEOFENCE_STALE and writes nothing;
// the matching version saves (#21).
func TestUpdateStaleGeofence(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	var id string
	var at time.Time
	var active bool
	e.scan(t, `SELECT id, updated_at, is_active FROM geofence WHERE type = 'restricted' ORDER BY id LIMIT 1`, &id, &at, &active)
	stale := at.Add(-time.Minute)
	off := false
	e.rec.Reset()
	_, err := e.svc.Update(ctx, id, UpdateInput{IsActive: &off, ExpectUpdatedAt: &stale, Keys: []string{keyActive}}, admin)
	appErr(t, err, apperr.CodeGeofenceStale)
	var at2 time.Time
	var active2 bool
	e.scan(t, `SELECT updated_at, is_active FROM geofence WHERE id = '`+id+`'`, &at2, &active2)
	if !at2.Equal(at) || active2 != active || len(e.rec.Lines()) != 0 {
		t.Errorf("stale save wrote: %v %v, published %q", at2, active2, e.rec.Lines())
	}
	// the form sends the instant in milliseconds (toISOString): the stored microseconds do not matter
	ms := time.UnixMilli(at.UnixMilli()).UTC()
	r, err := e.svc.Update(ctx, id, UpdateInput{Name: strp("Zona uji versi"), ExpectUpdatedAt: &ms, Keys: []string{"name"}}, admin)
	mustOK(t, err)
	if r.ID != id || !r.UpdatedAt.After(at) {
		t.Errorf("saved %+v", r)
	}
	// the version just returned is the one the next save must send
	_, err = e.svc.Update(ctx, id, UpdateInput{Name: strp("Zona uji lagi"), ExpectUpdatedAt: &ms, Keys: []string{"name"}}, admin)
	appErr(t, err, apperr.CodeGeofenceStale)
}

// kotak antrian (was kotak destination before 1cc71e5).
func TestEditorDestinationBoxes(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	destOf := func(parent string) (id string, active bool) {
		_ = e.pool.QueryRow(ctx, `SELECT id, is_active FROM geofence WHERE type = 'destination' AND parent_id = $1`, parent).Scan(&id, &active)
		return id, active
	}
	var created string
	t.Run("buat area front baru di jalan masuk: destination dibuat otomatis", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		r, err := e.svc.Create(ctx, front(e.geo(t, aroundLP05)), admin)
		mustOK(t, err)
		want := destinationIDFor(r.ID)
		if string(r.DestinationID) != `"`+want+`"` {
			t.Fatalf("destinationId %s, want %s", r.DestinationID, want)
		}
		if id, _ := destOf(r.ID); id != want {
			t.Errorf("row %q", id)
		}
		created = r.ID
	})
	t.Run("buat area kerja jauh dari jalan: destinationId null", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		r, err := e.svc.Create(ctx, front(e.geo(t, farW)), admin)
		mustOK(t, err)
		if string(r.DestinationID) != "null" {
			t.Errorf("destinationId %s", r.DestinationID)
		}
	})
	t.Run("simpan D yang menimpa W: bagian dalam dipotong", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		g := e.geo(t, boxAtEdge("GF-LZ-01", 30, 0))
		_, err := e.svc.Update(ctx, "GF-DS-LZ-01", UpdateInput{Geometry: &g, Keys: []string{keyGeometry}}, admin)
		mustOK(t, err)
		var inside float64
		e.scan(t, `SELECT ST_Area(ST_Intersection(d.geom, w.geom)::geography) FROM geofence d, geofence w
			WHERE d.id = 'GF-DS-LZ-01' AND w.id = 'GF-LZ-01'`, &inside)
		if inside >= 1 {
			t.Errorf("inside %v m2", inside)
		}
	})
	t.Run("D lebih dari 30 m dari W ditolak", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		g := e.geo(t, boxAtEdge("GF-LZ-01", 30, 0.001))
		_, err := e.svc.Update(ctx, "GF-DS-LZ-01", UpdateInput{Geometry: &g, Keys: []string{keyGeometry}}, admin)
		appErr(t, err, apperr.CodeDestinationTooFar)
	})
	t.Run("D menimpa area kerja lain ditolak", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		g := e.geo(t, boxAtEdge("GF-LZ-02", 30, 0))
		_, err := e.svc.Update(ctx, "GF-DS-LZ-01", UpdateInput{Geometry: &g, Keys: []string{keyGeometry}}, admin)
		appErr(t, err, apperr.CodeDestinationOverlap)
	})
	t.Run("tipe D tidak bisa diubah", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		_, err := e.svc.Update(ctx, "GF-DS-LZ-01", UpdateInput{MaterialCode: Opt[string]{Set: true, Val: strp("OB")}, Keys: []string{keyMaterial}}, admin)
		appErr(t, err, apperr.CodeDestinationLocked)
	})
	t.Run("hapus D sendiri 409", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		appErr(t, e.svc.Remove(ctx, "GF-DS-LZ-01", admin), apperr.CodeDestinationDelete)
	})
	t.Run("hapus area kerja editor yang D-nya punya geofence_event 409, bukan 500", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		e.exec(t, `INSERT INTO geofence_event (unit_id, geofence_id, entered_at) SELECT id, $1, now() FROM unit LIMIT 1`, destinationIDFor(created))
		ae := appErr(t, e.svc.Remove(ctx, created, admin), apperr.CodeConflict)
		if ae.GetStatus() != 409 {
			t.Errorf("status %d", ae.GetStatus())
		}
	})
	t.Run("buat ulang dari jalan masuk mengganti geom D", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		e.exec(t, `UPDATE geofence SET geom = ST_Multi(`+boxAtEdge("GF-LZ-01", 20, 0)+`) WHERE id = 'GF-DS-LZ-01'`)
		id, err := e.svc.RebuildDestination(ctx, "GF-LZ-01", admin)
		mustOK(t, err)
		var same bool
		e.scan(t, `SELECT ST_Equals(geom, fms_destination_box('GF-LZ-01')) FROM geofence WHERE id = 'GF-DS-LZ-01'`, &same)
		if id != "GF-DS-LZ-01" || !same {
			t.Errorf("id %s same %v", id, same)
		}
	})
	t.Run("buat ulang tanpa jalan 422", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		e.exec(t, `INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-JAUH', 'Jauh', 'loading', ST_Multi(`+farW+`))`)
		_, err := e.svc.RebuildDestination(ctx, "GF-LZ-JAUH", admin)
		if ae := appErr(t, err, apperr.CodeDestinationNoRoad); ae.GetStatus() != 422 {
			t.Errorf("status %d", ae.GetStatus())
		}
	})
	t.Run("ganti tipe W ke restricted: D dinonaktifkan", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		_, err := e.svc.Update(ctx, created, UpdateInput{Type: strp("restricted"), Keys: []string{"type"}}, admin)
		mustOK(t, err)
		if id, active := destOf(created); id == "" || active {
			t.Errorf("destination %q active %v", id, active)
		}
		// the excavator of a front goes with the type, and the audit says so
		var fields string
		e.scan(t, `SELECT data->>'fields' FROM audit_log WHERE action = 'geofence_update' AND entity_id = '`+created+`' ORDER BY id DESC LIMIT 1`, &fields)
		if fields != `["type", "loaderUnitId"]` {
			t.Errorf("audit fields %s", fields)
		}
	})
	t.Run("gambar D manual untuk area tanpa D", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		in := front(e.geo(t, boxAtEdge("GF-LZ-JAUH", 20, 0)))
		in.Name, in.Type, in.ParentID = "Destination Jauh", typeDestination, strp("GF-LZ-JAUH")
		r, err := e.svc.Create(ctx, in, admin)
		mustOK(t, err)
		if r.ID != "GF-DS-LZ-JAUH" || r.DestinationID != nil {
			t.Errorf("created %+v", r)
		}
		_, err = e.svc.Create(ctx, in, admin)
		appErr(t, err, apperr.CodeDestinationExists)
	})
}

// The schema side of the destination cases (no database): the type of a box cannot be set by a save, and a box needs
// a work area while a work area takes none.
func TestEditorDestinationSchema(t *testing.T) {
	z := zod{ctx: t.Context()}
	if _, errs := z.updateGeofence([]byte(`{"type":"destination"}`)); errs == nil {
		t.Error("type destination parsed")
	}
	for _, body := range []string{
		`{"name":"Abc","type":"destination","geometry":{"type":"Polygon","coordinates":[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}`,
		`{"name":"Abc","type":"loading","parentId":"GF-LZ-01","geometry":{"type":"Polygon","coordinates":[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}`,
	} {
		if _, errs := z.createGeofence([]byte(body)); errs == nil {
			t.Errorf("parsed %s", body)
		}
	}
}

// wantRoute fails t unless column col (to_node or from_node) of route id is want.
func (e *env) wantRoute(t *testing.T, id, col, want string) {
	t.Helper()
	if got := *e.text(t, `SELECT `+col+` FROM route WHERE id = $1`, id); got != want {
		t.Errorf("%s %s = %s, want %s", id, col, got, want)
	}
}

// Every DESTINATION_* code the service raises (TOO_FAR, OVERLAP, LOCKED, DELETE, EXISTS, NO_ROAD are in
// TestEditorDestinationBoxes): a box for an area that is not a work area or does not exist, and a box drawn inside its
// work area.
func TestDestinationErrors(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	box := func(parent string) CreateInput {
		in := front(e.geo(t, boxAtEdge("GF-LZ-01", 20, 0)))
		in.Type, in.ParentID = typeDestination, strp(parent)
		return in
	}
	restricted := *e.text(t, `SELECT id FROM geofence WHERE type = 'restricted' ORDER BY id LIMIT 1`)
	for _, parent := range []string{restricted, "GF-NONE"} {
		_, err := e.svc.Create(ctx, box(parent), admin)
		appErr(t, err, apperr.CodeDestinationParent)
	}
	_, err := e.svc.RebuildDestination(ctx, restricted, admin)
	appErr(t, err, apperr.CodeDestinationParent)
	_, err = e.svc.RebuildDestination(ctx, "GF-NONE", admin)
	appErr(t, err, apperr.CodeNotFound)
	// a box wholly inside its work area: nothing is left
	inside := e.geo(t, `ST_Buffer(ST_PointOnSurface((SELECT geom FROM geofence WHERE id = 'GF-LZ-01'))::geography, 3)::geometry`)
	_, err = e.svc.Update(ctx, "GF-DS-LZ-01", UpdateInput{Geometry: &inside, Keys: []string{keyGeometry}}, admin)
	appErr(t, err, apperr.CodeDestinationEmpty)
	// a polygon that crosses itself: the old text, Indonesian in both languages
	bow := Geometry{Type: geomPolygon, Coordinates: [][][][2]jsjson.Num{{{
		{116.85, -0.62}, {116.851, -0.621}, {116.851, -0.62}, {116.85, -0.621}, {116.85, -0.62},
	}}}}
	_, err = e.svc.Create(ctx, front(bow), admin)
	if ae := appErr(t, err, apperr.CodeBadRequest); ae.Message != msgInvalid {
		t.Errorf("message %q", ae.Message)
	}
}

// titik henti truk pilihan admin (G-9).
func TestEditorStopPoint(t *testing.T) {
	e := newEnv(t)
	nodeOf := func() (node string, manual *bool) {
		e.scan(t, `SELECT node_id, (props->>'nodeManual')::boolean FROM geofence WHERE id = 'GF-DZ-T1'`, &node, &manual)
		return node, manual
	}
	t.Run("pilih simpul lain: konfirmasi dulu, lalu titik tersimpan dan rute F1 dihitung ulang", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		// the dumping area of F1 (GF-DZ-T1, node DP_T1) grows over node DT_IN (on the road)
		e.exec(t, `UPDATE geofence g SET geom = ST_Multi(ST_Union(g.geom, ST_Buffer(n.geom::geography, 10)::geometry))
			FROM road_node n WHERE g.id = 'GF-DZ-T1' AND n.id = 'DT_IN'`)
		pick := func(node *string, confirm bool) (Updated, error) {
			return e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{NodeID: Opt[string]{Set: true, Val: node}, ConfirmRouteChange: confirm}, admin)
		}
		_, err := pick(strp("DT_IN"), false)
		if ae := appErr(t, err, apperr.CodeGeofenceRouteConfirm); !strings.Contains(ae.Message, "Fleet") {
			t.Errorf("message %q", ae.Message)
		}
		e.wantRoute(t, "R-F1-HAUL", "to_node", "DP_T1") // not moved before the confirm
		r, err := pick(strp("DT_IN"), true)
		mustOK(t, err)
		if r.Fleets == nil || !slices.Contains(r.Fleets.Updated, "F1") || len(r.Fleets.Failed) != 0 {
			t.Fatalf("fleets %+v", r.Fleets)
		}
		if node, manual := nodeOf(); node != "DT_IN" || manual == nil || !*manual {
			t.Errorf("node %s manual %v", node, manual)
		}
		e.wantRoute(t, "R-F1-HAUL", "to_node", "DT_IN")
		e.wantRoute(t, "R-F1-RETURN", "from_node", "DT_IN")
		var n int
		e.scan(t, `SELECT count(*)::int FROM dispatch_order WHERE fleet_id = 'F1' AND status = 'sent' AND (target->>'refresh')::boolean`, &n)
		if n == 0 {
			t.Error("no refreshed orders")
		}
		// back to automatic: the dump_point node inside the area is chosen again, the route follows
		_, err = pick(nil, true)
		mustOK(t, err)
		if node, manual := nodeOf(); node != "DP_T1" || manual != nil {
			t.Errorf("back: node %s manual %v", node, manual)
		}
		e.wantRoute(t, "R-F1-HAUL", "to_node", "DP_T1")
	})
	t.Run("simpul jauh dari area 400, simpul tidak tersambung road 422, tipe lain 400", func(t *testing.T) {
		ctx := t.Context() // the subtest's own (contextcheck)
		_, err := e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{NodeID: Opt[string]{Set: true, Val: strp("ROM")}}, admin)
		appErr(t, err, apperr.CodeGeofenceNodeFar)
		e.exec(t, `INSERT INTO road_node (id, kind, name, geom)
			SELECT 'ZZ01', 'junction', 'Pulau', ST_Translate(geom, 0.00005, 0) FROM road_node WHERE id = 'DP_T1'`)
		e.roads.Reset() // the old test ran each case on a fresh graph read
		_, err = e.svc.Update(ctx, "GF-DZ-T1", UpdateInput{NodeID: Opt[string]{Set: true, Val: strp("ZZ01")}, ConfirmRouteChange: true}, admin)
		if ae := appErr(t, err, apperr.CodeGeofenceNodeNoRoute); ae.GetStatus() != 422 {
			t.Errorf("status %d", ae.GetStatus())
		}
		restricted := *e.text(t, `SELECT id FROM geofence WHERE type = 'restricted' ORDER BY id LIMIT 1`)
		_, err = e.svc.Update(ctx, restricted, UpdateInput{NodeID: Opt[string]{Set: true, Val: strp("DP_T1")}}, admin)
		appErr(t, err, apperr.CodeGeofenceNodeType)
	})
}

// A geofence edit does not touch the roads, so the old code keeps the cached road graph (no resetRoadGraph); after the
// commit it tells the worker (evt:ops geofence_changed) and every screen (site_changed geofence), and nothing else.
func TestEditKeepsRoadGraphAndAnnounces(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	g1, err := e.roads.Get(ctx)
	mustOK(t, err)
	e.rec.Reset()
	// a restricted zone: since 1cc71e5 a work area moved onto a road splits it (TestEditorProcessorMidRoadSplits)
	zone := front(e.geo(t, farW))
	zone.Type = "restricted"
	r, err := e.svc.Create(ctx, zone, admin)
	mustOK(t, err)
	_, err = e.svc.Update(ctx, r.ID, UpdateInput{Geometry: &square, Keys: []string{keyGeometry}}, admin)
	mustOK(t, err)
	mustOK(t, e.svc.Remove(ctx, r.ID, admin))
	g2, err := e.roads.Get(ctx)
	mustOK(t, err)
	if g1 != g2 {
		t.Error("road graph rebuilt after a geofence edit")
	}
	one := func(id string) []string {
		return []string{
			`XADD evt:ops {"ts":"` + simNow + `","actor":"admin","type":"geofence_changed","geofenceId":"` + id + `"}`,
			`PUBLISH ui:events {"type":"site_changed","data":{"kind":"geofence","id":"` + id + `"}}`,
		}
	}
	want := slices.Concat(one(r.ID), one(r.ID), one(r.ID))
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
	var actions []string
	rows, err := e.pool.Query(ctx, `SELECT action FROM audit_log WHERE entity = 'geofence' AND entity_id = $1 ORDER BY id`, r.ID)
	mustOK(t, err)
	for rows.Next() {
		var a string
		mustOK(t, rows.Scan(&a))
		actions = append(actions, a)
	}
	rows.Close()
	if !slices.Equal(actions, []string{auditCreate, auditUpdate, auditDelete}) {
		t.Errorf("audit %v", actions)
	}
}
