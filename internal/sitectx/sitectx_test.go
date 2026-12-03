package sitectx

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/testvec"
)

const payloadWarning = "payload model + material belum diisi"

func mat(code, kind string, sort int) MaterialInfo {
	return MaterialInfo{Code: code, Name: code, Kind: kind, Unit: "BCM", Sort: sort, IsActive: true}
}

func withMaterials(ms ...MaterialInfo) *Ctx {
	c := &Ctx{Materials: NewOrdered[MaterialInfo]()}
	for _, m := range ms {
		c.Materials.Set(m.Code, m)
	}
	return c
}

func keys[V any](o *Ordered[V]) []string {
	var out []string
	o.Each(func(id string, _ V) { out = append(out, id) })
	return out
}

func TestOrderedKeepsJSMapOrder(t *testing.T) {
	o := NewOrdered[int]()
	for i, k := range []string{"a", "b", "c"} {
		o.Set(k, i)
	}
	o.Set("a", 9) // re-set keeps the place
	if got := keys(o); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("after re-set: %v", got)
	}
	if v, ok := o.Get("a"); !ok || v != 9 {
		t.Fatalf("Get(a) = %v, %v", v, ok)
	}
	o.Delete("a")
	o.Delete("zz") // missing: ignored
	o.Set("a", 1)  // delete then set appends
	if got := keys(o); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("after delete and set: %v", got)
	}
	var seen []string
	o.Each(func(id string, _ int) {
		seen = append(seen, id)
		o.Delete("c") // a deleted entry not reached yet is skipped
	})
	if !slices.Equal(seen, []string{"b", "a"}) || o.Len() != 2 {
		t.Fatalf("Each with delete: seen %v, len %d", seen, o.Len())
	}
	o.Clear()
	if _, ok := o.Get("b"); ok || o.Len() != 0 || len(keys(o)) != 0 {
		t.Fatal("Clear left entries")
	}
	o.Set("x", 1)
	if got := keys(o); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("after clear and set: %v", got)
	}
}

func TestPayloadForWarnsOnce(t *testing.T) {
	c := &Ctx{Payloads: []mining.PayloadRow{{ModelID: "HD785-7", MaterialCode: "OB", Payload: 40}}}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	for _, mc := range []string{"OB", "COAL", "COAL"} {
		if got := c.PayloadFor("HD785-7", mc, log); got != 40 {
			t.Fatalf("PayloadFor(%s) = %v, want 40", mc, got)
		}
	}
	if n := strings.Count(buf.String(), payloadWarning); n != 1 {
		t.Fatalf("warned %d times, want 1:\n%s", n, buf.String())
	}
	if !strings.Contains(buf.String(), "level=WARN") || !strings.Contains(buf.String(), "modelId=HD785-7 materialCode=COAL source=model_first") {
		t.Fatalf("warning = %s", buf.String())
	}
	// no logger: still the fallback, still no panic, and a model without payload gives 0
	if c.PayloadFor("HD785-7", "COAL", nil) != 40 || c.PayloadFor("UNKNOWN", "OB", nil) != 0 {
		t.Fatal("PayloadFor without logger")
	}
}

func TestDefaultMaterialCode(t *testing.T) {
	cases := []struct {
		name string
		ctx  *Ctx
		want string
	}{
		{"primary waste", withMaterials(mat("COAL", "product", 1), mat("OB", "waste", 2)), "OB"},
		{"no waste: first by sort", withMaterials(mat("SAP", "product", 3), mat("LIM", "product", 2)), "LIM"},
		{"inactive waste is skipped", withMaterials(MaterialInfo{Code: "OB", Kind: "waste", Sort: 1}, mat("COAL", "product", 2)), "OB"}, // falls to the sort fallback, which takes inactive ones too
		{"none at all", withMaterials(), "OB"},
		// Same sort: the old fallback uses localeCompare (A_B before AB, "_" sorts below letters); byte order says AB.
		{"locale order, not byte order", withMaterials(mat("AB", "product", 1), mat("A_B", "product", 1)), "A_B"},
		{"locale order, digit before letter", withMaterials(mat("AB", "product", 1), mat("A1", "product", 1)), "A1"},
		{"sort wins over code", withMaterials(mat("A", "product", 2), mat("Z", "product", 1)), "Z"},
		{"equal sort and code order keeps insertion", withMaterials(mat("B", "product", 1), mat("A", "product", 1)), "A"},
	}
	for _, c := range cases {
		if got := c.ctx.DefaultMaterialCode(); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if "A_B" < "AB" {
		t.Fatal("the locale case would not tell the two orders apart")
	}
}

// want is JS ['AB','A_B','A1','A_','a','B','A','ab','A-B','a_b'].sort((a, b) => a.localeCompare(b)) on node v24 (ICU 78).
func TestLocaleCompareMatchesNode(t *testing.T) {
	got := []string{"AB", "A_B", "A1", "A_", "a", "B", "A", "ab", "A-B", "a_b"}
	slices.SortStableFunc(got, localeCompare)
	want := []string{"a", "A", "A_", "a_b", "A_B", "A-B", "A1", "ab", "AB", "B"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func gf(id string, typ geo.GeofenceType, node string) GeofenceRow {
	g := GeofenceRow{ID: id, Name: id, Type: typ, IsActive: true}
	if node != "" {
		g.NodeID = &node
	}
	return g
}

func TestRebuildDumpPoints(t *testing.T) {
	c := &Ctx{
		Nodes:      NewOrdered[geo.XY](),
		DumpPoints: NewOrdered[geo.XY](),
		GeofenceRows: []GeofenceRow{
			gf("GF-DZ-T1", geo.GeofenceDumping, "DP_T1"),
			gf("GF-DZ-X", geo.GeofenceDumping, "DP_T2"),
			gf("GF-LZ-01", geo.GeofenceLoading, "LP01"),
			gf("GF-DZ-NONODE", geo.GeofenceDumping, ""),
			gf("GF-DZ-GONE", geo.GeofenceDumping, "NO_SUCH_NODE"),
		},
	}
	c.Nodes.Set("DP_T1", geo.XY{X: 1, Y: 1})
	c.Nodes.Set("DP_T2", geo.XY{X: 2, Y: 2})
	c.Nodes.Set("LP01", geo.XY{X: 3, Y: 3})
	dump := c.DumpPoints
	c.DumpPoints.Set("LAMA", geo.XY{X: 9, Y: 9})
	c.rebuildDumpPoints()
	if c.DumpPoints != dump {
		t.Fatal("DumpPoints was replaced, holders would not see the change")
	}
	if got := keys(dump); !slices.Equal(got, []string{"GF-DZ-T1", "GF-DZ-X"}) {
		t.Fatalf("dump points = %v", got)
	}
	if p, _ := dump.Get("GF-DZ-X"); p != (geo.XY{X: 2, Y: 2}) {
		t.Fatalf("GF-DZ-X point = %v", p)
	}
	c.GeofenceRows[1].NodeID = nil
	c.rebuildDumpPoints()
	if got := keys(dump); !slices.Equal(got, []string{"GF-DZ-T1"}) {
		t.Fatalf("after dropping the node: %v", got)
	}
}

func TestActiveProfileEnv(t *testing.T) {
	// env decides before the database is read, so no database is needed here
	for env, want := range map[string]string{"wbn": "wbn", " bka\n": "bka"} {
		if got, err := ActiveProfile(t.Context(), nil, env); err != nil || got != want {
			t.Errorf("ActiveProfile(%q) = %q, %v", env, got, err)
		}
	}
	// byte-identical to resolveSiteProfileId (S:site-profile.ts), the env is trimmed and not escaped
	_, err := ActiveProfile(t.Context(), nil, " ni\"kel ")
	if want := `SITE_PROFILE "ni"kel" tidak dikenal. Pilihan: bka, wbn.`; err == nil || err.Error() != want {
		t.Errorf("unknown env: %v, want %s", err, want)
	}
}

// loadBka returns a migrated database with the bka fixture loaded. One database is shared by the subtests below;
// the ones that change rows do it inside a transaction that is rolled back.
func loadBka(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	f, err := os.Open("../../db/fixtures/bka.sql.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Load(t.Context(), pool, gz, time.Now()); err != nil {
		t.Fatalf("load bka fixture: %v", err)
	}
	return pool
}

func begin(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
	return tx
}

func exec(t *testing.T, db dbgen.DBTX, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func count(t *testing.T, db dbgen.DBTX, from string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM "+from).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func strs(t *testing.T, db dbgen.DBTX, sql string) []string {
	t.Helper()
	rows, err := db.Query(t.Context(), sql)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestWithBkaFixture holds every test that needs the loaded database, so the fixture is loaded once.
func TestWithBkaFixture(t *testing.T) {
	pool := loadBka(t)
	t.Run("Load", func(t *testing.T) { testLoadBka(t, pool) })
	t.Run("ReloadKeepsIdentity", func(t *testing.T) { testReloadKeepsIdentity(t, pool) })
	t.Run("ReloadMaterials", func(t *testing.T) { testReloadMaterials(t, pool) })
	t.Run("ReloadRoads", func(t *testing.T) { testReloadRoads(t, pool) })
	t.Run("ReloadRoadsPartial", func(t *testing.T) { testReloadRoadsPartial(t, pool) })
	t.Run("ReloadSigns", func(t *testing.T) { testReloadSigns(t, pool) })
	t.Run("ReloadGeofences", func(t *testing.T) { testReloadGeofences(t, pool) })
	t.Run("ReloadRules", func(t *testing.T) { testReloadRules(t, pool) })
	t.Run("ActiveProfile", func(t *testing.T) { testActiveProfile(t, pool) })
}

func testLoadBka(t *testing.T, pool *pgxpool.Pool) {
	c, err := Load(t.Context(), pool, "bka")
	if err != nil {
		t.Fatal(err)
	}
	checkCounts(t, pool, c)
	checkDumpPoints(t, pool, c)
	checkInitialStatus(t, c)
	checkSamples(t, c)
	checkConfig(t, c)
	checkLocatorAgainstVectors(t, pool, c)
}

func checkCounts(t *testing.T, pool *pgxpool.Pool, c *Ctx) {
	t.Helper()
	// units: active rows only; fleets and materials: every row (the old queries have no filter, the fixture has no inactive ones)
	if got, want := c.Units.Len(), count(t, pool, "unit WHERE is_active"); got != want || want == 0 {
		t.Errorf("units = %d, table %d", got, want)
	}
	if got, want := c.Fleets.Len(), count(t, pool, "fleet"); got != want || want == 0 {
		t.Errorf("fleets = %d, table %d", got, want)
	}
	if got, want := c.Materials.Len(), count(t, pool, "material"); got != want || want == 0 {
		t.Errorf("materials = %d, table %d", got, want)
	}
	if got, want := len(c.Payloads), count(t, pool, "model_payload"); got != want || want == 0 {
		t.Errorf("payloads = %d, table %d", got, want)
	}
	if got, want := len(c.GeofenceRows), count(t, pool, "geofence"); got != want {
		t.Errorf("geofences = %d, table %d", got, want)
	}
	if got, want := len(c.Roads), count(t, pool, "road_segment"); got != want {
		t.Errorf("roads = %d, table %d", got, want)
	}
	if got, want := c.Nodes.Len(), count(t, pool, "road_node"); got != want || want == 0 {
		t.Errorf("nodes = %d, table %d", got, want)
	}
	if got, want := keys(c.Units), strs(t, pool, "SELECT id FROM unit WHERE is_active ORDER BY id"); !slices.Equal(got, want) {
		t.Errorf("unit order = %v, want %v", got, want)
	}
}

func checkDumpPoints(t *testing.T, pool *pgxpool.Pool, c *Ctx) {
	t.Helper()
	// dump points: exactly the dumping geofences that have a road node
	want := strs(t, pool, "SELECT id FROM geofence WHERE type = 'dumping' AND node_id IS NOT NULL ORDER BY id")
	got := keys(c.DumpPoints)
	slices.Sort(got)
	if !slices.Equal(got, want) || len(want) == 0 {
		t.Errorf("dump points = %v, want %v", got, want)
	}
}

func checkInitialStatus(t *testing.T, c *Ctx) {
	t.Helper()
	// the initial status comes from units.json, `operating` for a unit that is not in it
	initial, err := siteconfig.InitialStatus("bka")
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	c.Units.Each(func(id string, u UnitInfo) {
		in, ok := initial[id]
		switch {
		case ok && (u.InitialStatus != in.Status || !equalPtr(u.InitialReason, in.ReasonCode)):
			t.Errorf("unit %s initial = %q %v, units.json %q %v", id, u.InitialStatus, u.InitialReason, in.Status, in.ReasonCode)
		case !ok && (u.InitialStatus != "operating" || u.InitialReason != nil):
			t.Errorf("unit %s not in units.json: initial = %q %v", id, u.InitialStatus, u.InitialReason)
		}
		if ok {
			listed++
		}
	})
	if listed == 0 {
		t.Error("no unit matched units.json")
	}
}

func checkSamples(t *testing.T, c *Ctx) {
	t.Helper()
	// a hauler has a model with fuel and payload specs, a roster and a fleet
	u, ok := c.Units.Get("DT-101")
	if !ok || u.Cls != "dump_truck" || u.Specs.Fuel == nil || u.Specs.Fuel.WorkingLph <= 0 || len(u.Specs.Payload) == 0 || u.Specs.PayloadSource == "" {
		t.Errorf("DT-101 = %+v", u)
	}
	if u.Roster.A == nil || u.Roster.B == nil || u.FleetID == nil {
		t.Errorf("DT-101 roster/fleet = %+v %v", u.Roster, u.FleetID)
	}
	if f, ok := c.Fleets.Get("F1"); !ok || f.Calibration.TruckModel == "" || f.Calibration.LoadMin <= 0 || f.LoaderUnitID == "" {
		t.Errorf("F1 = %+v", f)
	}
}

func checkConfig(t *testing.T, c *Ctx) {
	t.Helper()
	// the base rules are the file's own and the effective ones equal them without overrides
	file, err := siteconfig.Load("bka")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Cfg.Rules, file.Rules) || c.Cfg.Site.Timezone != file.Site.Timezone || !slices.Equal(c.Cfg.Targets.PerShift, file.Targets.PerShift) {
		t.Errorf("cfg without overrides differs from site.json: %+v", c.Cfg)
	}
}

func equalPtr(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// checkLocatorAgainstVectors: Describe of the first node gives the label the old locator gave
// (testdata/vectors/sta-location.json). The first node with a vector case is used, the case file only has
// a few hundred positions.
func checkLocatorAgainstVectors(t *testing.T, db dbgen.DBTX, c *Ctx) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/vectors/sta-location.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Fn  string          `json:"fn"`
			In  json.RawMessage `json:"in"`
			Out json.RawMessage `json:"out"`
		}
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	type described struct {
		Lon, Lat float64
		Label    string
	}
	var vec []described
	for _, cs := range f.Cases {
		var in struct {
			Fixture  string
			Lon, Lat testvec.Num
		}
		var out struct{ Label string }
		if cs.Fn != "describe" || json.Unmarshal(cs.In, &in) != nil || in.Fixture != "site" || json.Unmarshal(cs.Out, &out) != nil {
			continue
		}
		vec = append(vec, described{float64(in.Lon), float64(in.Lat), out.Label})
	}
	checked := 0
	for _, n := range dbNodes(t, db) {
		for _, v := range vec {
			if v.Lon != n.Coordinates[0] || v.Lat != n.Coordinates[1] {
				continue
			}
			if got := c.Locator.Describe(n.Coordinates[0], n.Coordinates[1]).Label; got != v.Label {
				t.Errorf("Describe(node %s) = %q, vector %q", n.ID, got, v.Label)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Error("no node coordinate has a describe vector")
	}
}

// dbNodes lists the road nodes (id order) with their stored coordinates.
func dbNodes(t *testing.T, db dbgen.DBTX) []geo.RoadNode {
	t.Helper()
	rows, err := db.Query(t.Context(), "SELECT id, ST_X(geom), ST_Y(geom) FROM road_node ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []geo.RoadNode
	for rows.Next() {
		var n geo.RoadNode
		if err := rows.Scan(&n.ID, &n.Coordinates[0], &n.Coordinates[1]); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func testReloadKeepsIdentity(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	units, fleets, mats, nodes, dumps := c.Units, c.Fleets, c.Materials, c.Nodes, c.DumpPoints
	before := c.Units.Len()
	gone := keys(c.Units)[0]
	exec(t, tx, "UPDATE unit SET is_active = false WHERE id = $1", gone)
	exec(t, tx, "UPDATE fleet SET name = 'Berubah' WHERE id = 'F1'")
	if err := c.ReloadUnits(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if err := c.ReloadRoads(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if err := c.ReloadMaterials(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if c.Units != units || c.Fleets != fleets || c.Materials != mats || c.Nodes != nodes || c.DumpPoints != dumps {
		t.Fatal("a reload replaced an Ordered, holders would not see the change")
	}
	if _, ok := c.Units.Get(gone); ok || c.Units.Len() != before-1 {
		t.Fatalf("deactivated unit %s still there (len %d, was %d)", gone, c.Units.Len(), before)
	}
	if c.Units.Len() == 0 || keys(c.Units)[0] == gone {
		t.Fatal("order broken after reload")
	}
}

func testReloadMaterials(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, tx, "INSERT INTO material (code, name, unit, kind, sort, color) VALUES ('KAPUR', 'Kapur', 'TON', 'product', 3, 'chart-3')")
	exec(t, tx, "INSERT INTO model_payload (model_id, material_code, payload) VALUES ('HD785-7', 'KAPUR', 33)")
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	if c.PayloadFor("HD785-7", "KAPUR", log); !strings.Contains(buf.String(), payloadWarning) {
		t.Fatalf("before the reload KAPUR is not known, want a warning: %q", buf.String())
	}
	buf.Reset()
	if err := c.ReloadMaterials(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if m, ok := c.Materials.Get("KAPUR"); !ok || m.Kind != "product" || m.Unit != "TON" || m.Sort != 3 {
		t.Fatalf("KAPUR = %+v, %v", m, ok)
	}
	if got := c.PayloadFor("HD785-7", "KAPUR", log); got != 33 || buf.Len() != 0 {
		t.Fatalf("PayloadFor = %v, log %q", got, buf.String())
	}
	// ReloadMaterials forgets the pairs already warned about
	for range 2 {
		c.PayloadFor("HD785-7", "NOPE", log)
	}
	if err := c.ReloadMaterials(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	c.PayloadFor("HD785-7", "NOPE", log)
	if n := strings.Count(buf.String(), payloadWarning); n != 2 {
		t.Fatalf("warned %d times across a reload, want 2", n)
	}
}

func testReloadRoads(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	// a straight 300 m road south of the workshop, away from the site roads
	exec(t, tx, `INSERT INTO road_node (id, kind, name, source, geom) VALUES
		('N-901', 'junction', 'Uji A', 'editor', ST_SetSRID(ST_MakePoint(116.8564, -0.6345), 4326)),
		('N-902', 'junction', 'Uji B', 'editor', ST_SetSRID(ST_MakePoint(116.8564, -0.6372), 4326))`)
	exec(t, tx, `INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, source, geom)
		VALUES ('E-901', 'JC-91', 'Jalan Uji', 'N-901', 'N-902', 'access', 300, 17, 15, 'editor',
		        ST_SetSRID(ST_MakeLine(ST_MakePoint(116.8564, -0.6345), ST_MakePoint(116.8564, -0.6372)), 4326))`)
	if _, ok := c.Nodes.Get("N-902"); ok {
		t.Fatal("the new node is known before the reload")
	}
	oldLocator := c.Locator
	if err := c.ReloadRoads(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if c.Locator == oldLocator {
		t.Fatal("locator not rebuilt")
	}
	if _, ok := c.Nodes.Get("N-902"); !ok {
		t.Fatal("N-902 missing from Nodes")
	}
	r := testRoad(t, c)
	if r.SpeedLimitKmh != 17 || r.WidthM == nil || *r.WidthM != 15 || len(r.Coordinates) != 2 || !r.IsActive {
		t.Fatalf("E-901 row = %+v", r)
	}
	if s := describedSegment(c); s != "E-901" {
		t.Fatalf("Describe segment = %q, want E-901", s)
	}
	exec(t, tx, "UPDATE road_segment SET is_active = false WHERE id = 'E-901'")
	if err := c.ReloadRoads(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if s := describedSegment(c); s == "E-901" {
		t.Fatal("an inactive segment is still used by the locator")
	}
	if testRoad(t, c).IsActive { // Roads keeps the inactive segment, flagged
		t.Fatal("E-901 still active")
	}
}

func testRoad(t *testing.T, c *Ctx) RoadRow {
	t.Helper()
	i := slices.IndexFunc(c.Roads, func(r RoadRow) bool { return r.ID == "E-901" })
	if i < 0 {
		t.Fatal("E-901 missing from Roads")
	}
	return c.Roads[i]
}

// describedSegment is the segment id the locator gives at the middle of the test road ("" when none).
func describedSegment(c *Ctx) string {
	if s := c.Locator.Describe(116.8564, -0.63585).SegmentID; s != nil {
		return *s
	}
	return ""
}

// A failing locator build leaves the new Roads and Signs with the old locator, nodes and dump points (dev context.ts
// set the interpreter roads and signs before createLocator could throw).
func testReloadRoadsPartial(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	loc, nodes, dumps := c.Locator, keys(c.Nodes), keys(c.DumpPoints)
	exec(t, tx, "UPDATE road_segment SET is_active = false WHERE road_code = 'HR-01'")
	exec(t, tx, `INSERT INTO road_node (id, kind, name, source, geom)
		VALUES ('N-903', 'junction', 'Uji C', 'editor', ST_SetSRID(ST_MakePoint(116.8564, -0.6345), 4326))`)
	exec(t, tx, `INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, geom)
		SELECT 'RS-T7', 'sign', id, 10, 'both', 'speed_limit', 15, ST_LineInterpolatePoint(geom, 0.1)
		FROM road_segment WHERE road_code <> 'HR-01' AND is_active ORDER BY id LIMIT 1`)
	if err := c.ReloadRoads(t.Context(), tx); err == nil {
		t.Fatal("ReloadRoads without an active HR-01 segment must fail")
	}
	if i := slices.IndexFunc(c.Roads, func(r RoadRow) bool { return r.RoadCode == "HR-01" && !r.IsActive }); i < 0 {
		t.Error("Roads were not replaced by the new ones")
	}
	if !slices.ContainsFunc(c.Signs, func(s geo.SpeedSign) bool { return s.ID == "RS-T7" }) {
		t.Error("Signs were not replaced by the new ones")
	}
	if c.Locator != loc || !slices.Equal(keys(c.Nodes), nodes) || !slices.Equal(keys(c.DumpPoints), dumps) {
		t.Error("Locator, Nodes or DumpPoints changed although the locator build failed")
	}
}

func testReloadSigns(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	exec(t, tx, `INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, geom)
		SELECT 'RS-T9', 'sign', 'E02', 100.5, 'forward', 'speed_limit', 12, ST_LineInterpolatePoint(geom, 0.5)
		FROM road_segment WHERE id = 'E02'`)
	exec(t, tx, `INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, is_active, geom)
		SELECT 'RS-T8', 'sign', 'E02', 50, 'both', 'speed_limit', 20, false, ST_LineInterpolatePoint(geom, 0.2)
		FROM road_segment WHERE id = 'E02'`)
	if slices.ContainsFunc(c.Signs, func(s geo.SpeedSign) bool { return s.ID == "RS-T9" }) {
		t.Fatal("sign known before the reload")
	}
	if err := c.ReloadRoads(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	want := geo.SpeedSign{ID: "RS-T9", SegmentID: "E02", OffsetM: 100.5, Direction: geo.SignForward, Kmh: 12}
	if !slices.Contains(c.Signs, want) {
		t.Fatalf("signs = %+v, want %+v among them", c.Signs, want)
	}
	if slices.ContainsFunc(c.Signs, func(s geo.SpeedSign) bool { return s.ID == "RS-T8" }) {
		t.Fatal("an inactive sign was loaded")
	}
	if !slices.IsSortedFunc(c.Signs, func(a, b geo.SpeedSign) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatal("signs not ordered by id")
	}
}

func testReloadGeofences(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	index, dumps := c.Geofences, c.DumpPoints
	before := len(c.GeofenceRows)
	victim := keys(c.DumpPoints)[0]
	exec(t, tx, "UPDATE geofence SET node_id = NULL WHERE id = $1", victim)
	exec(t, tx, `INSERT INTO geofence (id, name, type, geom)
		VALUES ('GF-TEST', 'Uji', 'facility', ST_Multi(ST_SetSRID(ST_MakeEnvelope(116.86, -0.63, 116.861, -0.629), 4326)))`)
	if err := c.ReloadGeofences(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if c.Geofences != index || c.DumpPoints != dumps {
		t.Fatal("a reload replaced the index or the dump points")
	}
	if len(c.GeofenceRows) != before+1 || c.Geofences.Get("GF-TEST") == nil {
		t.Fatalf("rows %d (was %d), index has GF-TEST: %v", len(c.GeofenceRows), before, c.Geofences.Get("GF-TEST") != nil)
	}
	if _, ok := c.DumpPoints.Get(victim); ok {
		t.Fatalf("%s lost its node but is still a dump point", victim)
	}
}

func testReloadRules(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	c, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	base := c.BaseRules
	baseTargets := slices.Clone(c.BaseTargets)
	set := func(key, value string) {
		exec(t, tx, `INSERT INTO site_setting (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value)
	}
	set("rules", `{"overspeed": {"tolerance_kmh": 9}, "idle": {"min_minutes": 7}}`)
	set("targets", `{"KAPUR": 1234}`)
	if err := c.ReloadRules(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if c.Cfg.Rules.Overspeed.ToleranceKmh != 9 || c.Cfg.Rules.Idle.MinMinutes != 7 {
		t.Fatalf("overrides not applied: %+v", c.Cfg.Rules)
	}
	if got := c.Cfg.Targets.PerShift; len(got) != len(baseTargets)+1 || got[len(got)-1] != (siteconfig.Target{Code: "KAPUR", Value: 1234}) {
		t.Fatalf("targets = %+v, base %+v", got, baseTargets)
	}
	if !reflect.DeepEqual(c.BaseRules, base) || !slices.Equal(c.BaseTargets, baseTargets) {
		t.Fatal("the base rules or targets were changed by the merge")
	}
	// a refused value is ignored as a whole: back to the file's rules
	set("rules", `{"overspeed": {"tolerance_kmh": 99}, "idle": {"min_minutes": 7}}`)
	if err := c.ReloadRules(t.Context(), tx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Cfg.Rules, base) {
		t.Fatalf("an invalid override was applied: %+v", c.Cfg.Rules)
	}
	// Load applies the overrides too
	set("rules", `{"offline": {"timeout_s": 100}}`)
	c2, err := Load(t.Context(), tx, "bka")
	if err != nil {
		t.Fatal(err)
	}
	if c2.Cfg.Rules.Offline.TimeoutS != 100 {
		t.Fatalf("Load ignored the overrides: %+v", c2.Cfg.Rules.Offline)
	}
}

func testActiveProfile(t *testing.T, pool *pgxpool.Pool) {
	tx := begin(t, pool)
	ctx := t.Context()
	check := func(env, want string) {
		t.Helper()
		if got, err := ActiveProfile(ctx, tx, env); err != nil || got != want {
			t.Errorf("ActiveProfile(%q) = %q, %v; want %q", env, got, err, want)
		}
	}
	check("", "bka") // the fixture stores bka
	exec(t, tx, `UPDATE site_setting SET value = '{"id": "wbn"}' WHERE key = 'site_profile'`)
	check("", "wbn")
	check("bka", "bka") // env wins over the database
	exec(t, tx, `UPDATE site_setting SET value = '{"id": "nikel"}' WHERE key = 'site_profile'`)
	check("", "bka") // an unknown id in the database is ignored
	exec(t, tx, `UPDATE site_setting SET value = '"wbn"' WHERE key = 'site_profile'`)
	check("  ", "bka")
	exec(t, tx, `DELETE FROM site_setting WHERE key = 'site_profile'`)
	check("", "bka")
}
