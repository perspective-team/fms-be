package kpi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/seed"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

const (
	bkaFixture = "../../db/fixtures/bka.sql.gz"
	siteZone   = "Asia/Makassar"
	isoLayout  = "2006-01-02T15:04:05.000Z"
)

func TestShiftEncodesLikeJS(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[Shift]())
}

// env is the bka fixture shared by the subtests of TestKpi.
type env struct {
	pool   *pgxpool.Pool
	sc     *sitectx.Ctx
	cal    shift.Calendar
	anchor time.Time
	// ds is the day shift before the last backfilled day and at one minute before its end (W:kpi.test.ts).
	ds shift.Info
	at time.Time
}

// loadBka loads the bka fixture without moving its dates (now = anchor) and returns the anchor.
func loadBka(t *testing.T, pool *pgxpool.Pool) time.Time {
	t.Helper()
	open := func() *gzip.Reader {
		f, err := os.Open(bkaFixture)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		return gz
	}
	head, err := seed.ReadHeader(open())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Load(t.Context(), migratetest.SiteAdmin(t, pool), open(), head.Anchor); err != nil {
		t.Fatalf("load bka: %v", err)
	}
	return head.Anchor
}

func newEnv(t *testing.T) env {
	t.Helper()
	e := env{pool: migratetest.Migrated(t)}
	e.anchor = loadBka(t, e.pool)
	loc, err := time.LoadLocation(siteZone)
	if err != nil {
		t.Fatal(err)
	}
	if e.cal, err = shift.NewCalendar(shift.InitialSchedule, loc); err != nil { // the fixture holds DS 06:00, NS 18:00
		t.Fatal(err)
	}
	if e.sc, err = sitectx.Load(t.Context(), e.pool, "bka"); err != nil {
		t.Fatal(err)
	}
	var last string
	if err := e.pool.QueryRow(t.Context(), `SELECT max(shift_date)::text FROM cycle WHERE source = 'backfill'`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if e.ds, err = e.cal.ByDate(shift.PlusDays(last, -1), shift.DS); err != nil {
		t.Fatal(err)
	}
	e.at = e.ds.End.Add(-time.Minute)
	return e
}

// begin opens a transaction rolled back at the end of the test, like withRollback.
func (e env) begin(t *testing.T) pgx.Tx {
	t.Helper()
	tx, err := e.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
	return tx
}

func (e env) compute(t *testing.T, c *Computer, tx pgx.Tx, units []sitectx.UnitStatusView, now time.Time) Shift {
	t.Helper()
	k, err := c.Compute(t.Context(), tx, e.sc, e.cal, units, now)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// allWith gives every context unit the status st, except the unit `other` which gets otherSt.
func allWith(sc *sitectx.Ctx, st mining.UnitStatus, other string, otherSt mining.UnitStatus) []sitectx.UnitStatusView {
	var out []sitectx.UnitStatusView
	sc.Units.Each(func(id string, _ sitectx.UnitInfo) {
		s := st
		if id == other {
			s = otherSt
		}
		out = append(out, sitectx.UnitStatusView{ID: id, Status: s})
	})
	return out
}

func fleetOf(t *testing.T, k Shift, id string) FleetLive {
	t.Helper()
	i := slices.IndexFunc(k.Fleets, func(f FleetLive) bool { return f.ID == id })
	if i < 0 {
		t.Fatalf("fleet %s missing", id)
	}
	return k.Fleets[i]
}

// TestKpi shares one database with the bka fixture; every subtest writes only inside a rolled-back transaction.
func TestKpi(t *testing.T) {
	e := newEnv(t)
	t.Run("past day shift from the seeded history", func(t *testing.T) { testPastShift(t, e) })
	t.Run("broken truck stays in the fleet but not in MF", func(t *testing.T) { testBrokenTruck(t, e) })
	t.Run("loader also used by an inactive fleet counts its fuel once", func(t *testing.T) { testSharedLoaderFuel(t, e) })
	t.Run("rain windows lower the work hours and give standby seconds", func(t *testing.T) { testRain(t, e) })
	t.Run("ComputeBkaFixture", func(t *testing.T) { testComputeBkaFixture(t, e) })
	t.Run("EnsureTargetsOncePerShift", func(t *testing.T) { testEnsureTargetsOncePerShift(t, e) })
}

// testPastShift is W:kpi.test.ts case 1.
func testPastShift(t *testing.T, e env) {
	var c Computer
	k := e.compute(t, &c, e.begin(t), allWith(e.sc, mining.StatusOperating, "", ""), e.at)
	ob, _ := k.Production.Get("OB")
	coal, _ := k.Production.Get("COAL")
	if ob.Actual <= 0 || coal.Actual <= 0 {
		t.Errorf("actual OB %v COAL %v, want > 0", ob.Actual, coal.Actual)
	}
	if r, _ := k.FuelRatio.Get("OB"); r == nil {
		t.Error("fuelRatio.OB is null")
	}
	wantOB := Production{Actual: ob.Actual, Target: ob.Target, Unit: "BCM", Label: "Overburden", Kind: "waste", Sort: 1, Color: "chart-1", Active: true}
	if ob != wantOB {
		t.Errorf("OB %+v, want %+v", ob, wantOB)
	}
	wantCoal := Production{Actual: coal.Actual, Target: coal.Target, Unit: "ton", Label: "Batubara", Kind: "product", Sort: 2, Color: "chart-2", Active: coal.Active}
	if coal != wantCoal {
		t.Errorf("COAL %+v, want %+v", coal, wantCoal)
	}
}

// testBrokenTruck is W:kpi.test.ts case 2.
func testBrokenTruck(t *testing.T, e env) {
	tx := e.begin(t)
	info, _ := e.sc.Units.Get("DT-204")
	if info.FleetID == nil {
		t.Fatal("DT-204 has no fleet")
	}
	run := func(broken string) FleetLive {
		var c Computer
		return fleetOf(t, e.compute(t, &c, tx, allWith(e.sc, mining.StatusOperating, broken, mining.StatusBreakdown), e.at), *info.FleetID)
	}
	all, bd := run(""), run("DT-204")
	if len(all.OutTrucks) != 0 || all.OutTrucks == nil {
		t.Errorf("all.outTrucks %v, want []", all.OutTrucks)
	}
	if !slices.Contains(bd.Trucks, "DT-204") || !slices.Equal(bd.OutTrucks, []string{"DT-204"}) {
		t.Errorf("trucks %v outTrucks %v", bd.Trucks, bd.OutTrucks)
	}
	n := float64(len(all.Trucks))
	if want := float64(all.MF) * (n - 1) / n; float64(bd.MF) < want-0.05 || float64(bd.MF) > want+0.05 {
		t.Errorf("mf %v, want about %v", bd.MF, want) // toBeCloseTo(x, 1)
	}
	// The old test breaks `all?.loaderId ?? ''` and wants MF 0. Since 9834d03 the seeded fleets are keyed on a front with
	// no loader, so the old assertion fails on the old seed too; here a fleet without a loader keeps its MF
	// (`loaderUp = !f.loaderUnitId || ...`) and one with a loader still drops to 0.
	if all.LoaderID == nil {
		if ex := run(""); ex.MF != all.MF {
			t.Errorf("no loader: mf %v, want %v", ex.MF, all.MF)
		}
		return
	}
	if ex := run(*all.LoaderID); ex.MF != 0 {
		t.Errorf("loader broken: mf %v, want 0", ex.MF)
	}
}

// testSharedLoaderFuel is W:kpi.test.ts case 3.
func testSharedLoaderFuel(t *testing.T, e env) {
	tx := e.begin(t)
	var front, mat string
	if err := tx.QueryRow(t.Context(), `SELECT load_geofence_id, material_code FROM fleet WHERE is_active ORDER BY id LIMIT 1`).Scan(&front, &mat); err != nil {
		t.Fatal(err)
	}
	var other string
	e.sc.Materials.Each(func(code string, _ sitectx.MaterialInfo) {
		if other == "" && code != mat {
			other = code
		}
	})
	var c Computer
	before := e.compute(t, &c, tx, nil, e.at)
	if _, err := tx.Exec(t.Context(), `INSERT INTO fleet (id, name, load_geofence_id, material_code, is_active)
		VALUES ('F-UJI', 'Uji', $1, $2, false)`, front, other); err != nil {
		t.Fatal(err)
	}
	after := e.compute(t, &c, tx, nil, e.at)
	if before.FuelUsedL <= 0 || after.FuelUsedL != before.FuelUsedL {
		t.Errorf("fuelUsedL before %v after %v", before.FuelUsedL, after.FuelUsedL)
	}
}

// testRain covers the run-time rain standby query: two rain spans give two UNION ALL parts.
func testRain(t *testing.T, e env) {
	tx := e.begin(t)
	var c Computer
	dry := e.compute(t, &c, tx, nil, e.at)
	h := func(n time.Duration) time.Time { return e.ds.Start.Add(n * time.Hour) }
	if _, err := tx.Exec(t.Context(), `INSERT INTO weather_log (started_at, ended_at, condition) VALUES
		($1, $2, 'hujan_lebat'), ($3, $4, 'hujan_ringan')`, h(1), h(3), h(5), h(7)); err != nil {
		t.Fatal(err)
	}
	r, err := rainTime(t.Context(), tx, e.ds.Start, e.at)
	if err != nil {
		t.Fatal(err)
	}
	if r.rainS != 4*3600 {
		t.Errorf("rainS %v, want 14400", r.rainS)
	}
	got := 0.0
	for _, x := range r.standby {
		got += x.Seconds
	}
	// the same standby seconds straight from unit_state_log
	var want float64
	if err := tx.QueryRow(t.Context(), `
		SELECT coalesce(sum(EXTRACT(EPOCH FROM (LEAST(coalesce(l.ended_at, w.hi), w.hi) - GREATEST(l.started_at, w.lo)))), 0)::float8
		FROM unit_state_log l JOIN (VALUES ($1::timestamptz, $2::timestamptz), ($3::timestamptz, $4::timestamptz)) w(lo, hi)
		  ON l.started_at < w.hi AND (l.ended_at IS NULL OR l.ended_at > w.lo)
		WHERE l.status = 'standby'`, h(1), h(3), h(5), h(7)).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if want == 0 || got < want-1e-6 || got > want+1e-6 {
		t.Errorf("standby seconds %v, want %v (> 0)", got, want)
	}
	wet := e.compute(t, &c, tx, nil, e.at)
	for i, f := range wet.Fleets {
		if f.Volume > 0 && f.ProdPerHour <= dry.Fleets[i].ProdPerHour {
			t.Errorf("fleet %s prodPerHour %v with rain, %v without", f.ID, f.ProdPerHour, dry.Fleets[i].ProdPerHour)
		}
	}
}

func testComputeBkaFixture(t *testing.T, e env) {
	tx := e.begin(t)
	ids, err := tx.Query(t.Context(), `SELECT id FROM unit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	list, err := pgx.CollectRows(ids, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	units := make([]sitectx.UnitStatusView, len(list))
	for i, id := range list {
		units[i] = sitectx.UnitStatusView{ID: id, Status: mining.StatusOperating}
	}
	var c Computer
	k := e.compute(t, &c, tx, units, e.anchor)
	var mats []string
	e.sc.Materials.Each(func(code string, _ sitectx.MaterialInfo) { mats = append(mats, code) })
	if got := k.Production.Keys(); !slices.Equal(got, mats) {
		t.Errorf("production keys %v, want material order %v", got, mats)
	}
	sh := e.cal.At(e.anchor)
	var n int32
	if err := tx.QueryRow(t.Context(), `SELECT count(*)::int FROM cycle WHERE shift_date = $1::date AND shift_code = $2 AND status <> 'suspect'`,
		sh.ShiftDate, string(sh.Code)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if k.Ritase != n || k.Units.Operating != len(units) {
		t.Errorf("ritase %d operating %d, want %d and %d", k.Ritase, k.Units.Operating, n, len(units))
	}
	b1, err := jsjson.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := jsjson.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Error("two marshals differ")
	}
	var out struct {
		UpdatedAt string `json:"updatedAt"`
		Fleets    []any  `json:"fleets"`
	}
	if err := json.Unmarshal(b1, &out); err != nil {
		t.Fatal(err)
	}
	if want := e.anchor.UTC().Format(isoLayout); out.UpdatedAt != want || out.Fleets == nil {
		t.Errorf("updatedAt %s (want %s), payload %s", out.UpdatedAt, want, b1)
	}
}

func testEnsureTargetsOncePerShift(t *testing.T, e env) {
	tx := e.begin(t)
	sh := e.cal.At(e.anchor)
	count := func() int {
		var n int
		if err := tx.QueryRow(t.Context(), `SELECT count(*)::int FROM shift_target WHERE shift_date = $1::date AND shift_code = $2`,
			sh.ShiftDate, string(sh.Code)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	wipe := func() {
		if _, err := tx.Exec(t.Context(), `DELETE FROM shift_target WHERE shift_date = $1::date AND shift_code = $2`,
			sh.ShiftDate, string(sh.Code)); err != nil {
			t.Fatal(err)
		}
	}
	wipe()
	var c Computer
	e.compute(t, &c, tx, nil, e.anchor)
	want := len(targetsToEnsure(e.sc))
	if got := count(); got != want || want == 0 {
		t.Fatalf("first call: %d targets, want %d (> 0)", got, want)
	}
	wipe()
	e.compute(t, &c, tx, nil, e.anchor)
	if got := count(); got != 0 {
		t.Errorf("second call in the same shift inserted %d targets, want 0", got)
	}
	c.ResetTargetShift()
	e.compute(t, &c, tx, nil, e.anchor)
	if got := count(); got != want {
		t.Errorf("after ResetTargetShift: %d targets, want %d", got, want)
	}
}
