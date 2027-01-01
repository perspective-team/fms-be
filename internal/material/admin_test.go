package material

// Port of materials.service.test.ts (list, create, update, deactivate, delete, locks) over a fixture shaped like the
// demo seed: OB (waste, used by a fleet, a geofence and cycles), COAL, three dump truck models and one excavator model.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow = "2026-11-07T02:00:00.000Z"
	admin  = "admin"
)

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	rec  *redisrec.Recorder
	svc  *AdminService
}

func clearRedis(t *testing.T, rdb *redis.Client) {
	t.Helper()
	rdb.Del(context.WithoutCancel(t.Context()), realtime.StreamOps, realtime.KeySimClock)
}

func exec(t *testing.T, pool *pgxpool.Pool, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	clearRedis(t, rdb)
	t.Cleanup(func() { clearRedis(t, rdb) })
	if err := rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	exec(t, pool,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES
		   ('admin', 'Admin', 'admin', 'x'), ('sfty', 'Safety', 'safety', 'x')`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES
		   ('HD785-7', 'dump_truck', 'Komatsu', 'HD785-7', 'dt'), ('HD465-7R', 'dump_truck', 'Komatsu', 'HD465-7R', 'dt'),
		   ('FMX440-8x4', 'dump_truck', 'Volvo', 'FMX440', 'dt'), ('PC2000-8', 'excavator', 'Komatsu', 'PC2000-8', 'ex')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('EX-01', 'PC2000-8', 'excavator'), ('DT-101', 'HD785-7', 'dump_truck')`,
		`INSERT INTO material (code, name, unit, kind, density_t_per_bcm, color, sort, is_active) VALUES
		   ('OB', 'Overburden', 'BCM', 'waste', 2.35, 'chart-1', 1, true), ('COAL', 'Batubara', 'TON', 'product', 1.3, 'chart-2', 2, true)`,
		`INSERT INTO model_payload (model_id, material_code, payload) VALUES
		   ('HD785-7', 'OB', 40), ('HD465-7R', 'OB', 24), ('FMX440-8x4', 'COAL', 30)`,
		`INSERT INTO geofence (id, name, type, material_code, geom)
		   VALUES ('GF-LZ-01', 'Muat 1', 'loading', 'OB', ST_Multi(ST_GeomFromText('POLYGON((0 0,0 1,1 1,0 0))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, is_active) VALUES ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01', true)`,
		// one cycle inside the 30 days before the site clock, one far before it
		`INSERT INTO cycle (unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload) VALUES
		   ('DT-101', 'OB', '2026-11-06', 'DS', '2026-11-06T01:00:00Z', '2026-11-06T01:10:00Z', 40),
		   ('DT-101', 'OB', '2026-09-01', 'DS', '2026-09-01T01:00:00Z', '2026-09-01T01:10:00Z', 40)`,
	)
	e := &env{pool: pool, rdb: rdb, svc: NewAdminService(pool, rdb)}
	e.rec = redisrec.Attach(rdb)
	return e
}

func (e *env) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) audits(t *testing.T, action, code string) int {
	return e.count(t, `SELECT count(*)::int FROM audit_log WHERE entity = 'material' AND entity_id = $1 AND action = $2`, code, action)
}

func (e *env) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

// announced is what a saved material publishes (old announce): the worker event, then the browsers.
func announced(code string) []string {
	return []string{
		`XADD evt:ops {"ts":"` + simNow + `","actor":"admin","type":"materials_changed","code":"` + code + `"}`,
		`PUBLISH ui:events {"type":"site_changed","data":{"kind":"materials","id":"` + code + `"}}`,
	}
}

func appErr(t *testing.T, err error, code apperr.Code) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
	return ae
}

var limestone = CreateInput{
	Code: "LIMESTONE", Name: "Batu gamping", Kind: KindProduct, Unit: UnitTON, Color: "chart-3", Sort: 3, IsActive: true,
	Payloads: []PayloadInput{{ModelID: "HD785-7", Payload: 35.5}},
}

func TestMaterialListAdmin(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `INSERT INTO site_setting (key, value) VALUES ('targets', '{"COAL": 500}')`)
	r, err := e.svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Materials) != 2 || r.Materials[0].Code != "OB" || r.Materials[1].Code != "COAL" {
		t.Fatalf("materials %+v", r.Materials)
	}
	ob, coal := r.Materials[0], r.Materials[1]
	// payloads of OB: by model id, HD465-7R before HD785-7
	if want := []MaterialPayloadDTO{{"HD465-7R", 24}, {"HD785-7", 40}}; !reflect.DeepEqual(ob.Payloads, want) {
		t.Errorf("OB payloads %+v, want %+v", ob.Payloads, want)
	}
	// usage: one active fleet, one geofence, two cycles of which one is inside the 30 days before the site clock
	wantOB := MaterialUsageDTO{Fleets: 1, ActiveFleetIDs: []string{"F1"}, Geofences: 1, Cycles: 2, Cycles30d: 1}
	if !reflect.DeepEqual(ob.Usage, wantOB) {
		t.Errorf("OB usage %+v, want %+v", ob.Usage, wantOB)
	}
	// COAL has no fleet (an empty list, not null) and its target comes from the Pengaturan override key
	if wantCoal := (MaterialUsageDTO{ActiveFleetIDs: []string{}, Targets: 1}); !reflect.DeepEqual(coal.Usage, wantCoal) {
		t.Errorf("COAL usage %+v, want %+v", coal.Usage, wantCoal)
	}
	var ids []string
	for _, m := range r.TruckModels {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"FMX440-8x4", "HD465-7R", "HD785-7"}) {
		t.Errorf("truck models %+v", r.TruckModels)
	}
}

// An ADT model counts as a hauler too (HAULER_CLASSES), and an empty payload list is [], not null.
func TestMaterialListHaulerClasses(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('A40G', 'adt', 'Volvo', 'A40G', 'adt')`)
	r, err := e.svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.TruckModels) != 4 || r.TruckModels[0].ID != "A40G" {
		t.Errorf("truck models %+v", r.TruckModels)
	}
	if p := r.Materials[1].Payloads; p == nil || len(p) != 1 {
		t.Errorf("COAL payloads %+v", p)
	}
	exec(t, e.pool, `DELETE FROM model_payload WHERE material_code = 'COAL'`)
	r, err = e.svc.List(t.Context())
	if err != nil || r.Materials[1].Payloads == nil || len(r.Materials[1].Payloads) != 0 {
		t.Errorf("COAL payloads %+v, %v", r.Materials[1].Payloads, err)
	}
}

func TestMaterialCreate(t *testing.T) {
	e := newEnv(t)
	code, err := e.svc.Create(t.Context(), limestone, admin)
	if err != nil || code != "LIMESTONE" {
		t.Fatalf("Create = %q, %v", code, err)
	}
	var kind, color, by string
	var at time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT kind, color, updated_by, updated_at FROM material WHERE code = 'LIMESTONE'`).Scan(&kind, &color, &by, &at); err != nil {
		t.Fatal(err)
	}
	if kind != KindProduct || color != "chart-3" || by != admin || jsjson.ISO(at) != simNow {
		t.Errorf("row %s %s %s %s", kind, color, by, jsjson.ISO(at))
	}
	var payload float64
	if err := e.pool.QueryRow(t.Context(), `SELECT payload::float8 FROM model_payload WHERE model_id = 'HD785-7' AND material_code = 'LIMESTONE'`).Scan(&payload); err != nil || payload != 35.5 {
		t.Errorf("payload %v, %v", payload, err)
	}
	if n := e.audits(t, "material_create", "LIMESTONE"); n != 1 {
		t.Errorf("audit rows %d", n)
	}
	var data string
	if err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = 'material_create'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	const wantData = `{"code": "LIMESTONE", "kind": "product", "name": "Batu gamping", "sort": 3, "unit": "TON", "color": "chart-3", "isActive": true, "payloads": [{"modelId": "HD785-7", "payload": 35.5}], "densityTPerBcm": null}`
	if data != wantData {
		t.Errorf("audit data %s\nwant %s", data, wantData)
	}
	e.lines(t, announced("LIMESTONE")...)
}

func TestMaterialCreateRejects(t *testing.T) {
	e := newEnv(t)
	dup := limestone
	dup.Code = "OB"
	ae := appErr(t, errOf(e.svc.Create(t.Context(), dup, admin)), apperr.CodeMaterialExists)
	if ae.Message != "Kode OB sudah dipakai material lain. Pakai kode lain." || ae.GetStatus() != 409 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	unknown := limestone
	unknown.Payloads = []PayloadInput{{ModelID: "PC2000-8", Payload: 30}} // an excavator model is not a hauler
	ae = appErr(t, errOf(e.svc.Create(t.Context(), unknown, admin)), apperr.CodeMaterialModelUnknown)
	if ae.Message != "Model truk PC2000-8 tidak dikenal. Muat ulang halaman lalu pilih model dari daftar." || ae.GetStatus() != 400 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	if n := e.count(t, `SELECT count(*)::int FROM material WHERE code = 'LIMESTONE'`); n != 0 {
		t.Errorf("rolled-back material exists")
	}
	e.lines(t)
}

func errOf(_ string, err error) error { return err }

func TestMaterialUpdateLocked(t *testing.T) {
	e := newEnv(t)
	kind, unit := KindProduct, UnitTON
	ae := appErr(t, errOf(e.svc.Update(t.Context(), "OB", PatchInput{Kind: &kind, Unit: &unit}, admin)), apperr.CodeMaterialLocked)
	const want = "Satuan dan jenis OB tidak bisa diubah karena sudah dipakai (1 fleet, 1 geofence, 2 ritase). Buat material baru kalau satuannya beda."
	if ae.Message != want || ae.GetStatus() != 409 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	var k, u string
	if err := e.pool.QueryRow(t.Context(), `SELECT kind, unit FROM material WHERE code = 'OB'`).Scan(&k, &u); err != nil || k != KindWaste || u != UnitBCM {
		t.Errorf("OB changed: %s %s, %v", k, u, err)
	}
	// English: the catalogue text, numbers in en-US
	en := i18n.WithLocale(t.Context(), i18n.LocaleEN)
	ae = appErr(t, errOf(e.svc.Update(en, "OB", PatchInput{Kind: &kind, Unit: &unit}, admin)), apperr.CodeMaterialLocked)
	if !strings.HasPrefix(ae.Message, "The unit and type of OB cannot change because it is already in use (1 fleets, 1 geofences, 2 loads).") {
		t.Errorf("EN %q", ae.Message)
	}
	e.lines(t)
}

func TestMaterialUpdateUnitKind(t *testing.T) {
	e := newEnv(t)
	wmt := limestone
	wmt.Unit = UnitWMT // waste may be BCM or TON since old 549a1e8, WMT stays product only
	if _, err := e.svc.Create(t.Context(), wmt, admin); err != nil {
		t.Fatal(err)
	}
	kind := KindWaste
	ae := appErr(t, errOf(e.svc.Update(t.Context(), "LIMESTONE", PatchInput{Kind: &kind}, admin)), apperr.CodeMaterialUnitKind)
	if ae.Message != "Waste pakai BCM atau TON. Product pakai TON atau WMT." || ae.GetStatus() != 400 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
}

func TestMaterialUpdateFields(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Create(t.Context(), limestone, admin); err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	name, color := "Kapur", "chart-4"
	pl := []PayloadInput{{ModelID: "HD465-7R", Payload: 20}}
	if _, err := e.svc.Update(t.Context(), "LIMESTONE", PatchInput{Name: &name, Color: &color, Payloads: &pl}, admin); err != nil {
		t.Fatal(err)
	}
	var n, c string
	var density *float64
	if err := e.pool.QueryRow(t.Context(), `SELECT name, color, density_t_per_bcm::float8 FROM material WHERE code = 'LIMESTONE'`).Scan(&n, &c, &density); err != nil || n != "Kapur" || c != "chart-4" || density != nil {
		t.Errorf("row %s %s %v, %v", n, c, density, err)
	}
	rows, err := e.pool.Query(t.Context(), `SELECT model_id FROM model_payload WHERE material_code = 'LIMESTONE' ORDER BY model_id`)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := collectStrings(rows)
	if err != nil || !slices.Equal(ids, []string{"HD465-7R"}) {
		t.Errorf("payload models %v, %v", ids, err)
	}
	if got := e.audits(t, "material_update", "LIMESTONE"); got != 1 {
		t.Errorf("audit rows %d", got)
	}
	e.lines(t, announced("LIMESTONE")...)

	// a given density wins, null included; kind and unit stay when they are not in the patch
	d := 1.8
	if _, err := e.svc.Update(t.Context(), "COAL", PatchInput{Density: &d, DensitySet: true}, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(t.Context(), "COAL", PatchInput{DensitySet: true}, admin); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(t.Context(), `SELECT density_t_per_bcm::float8 FROM material WHERE code = 'COAL'`).Scan(&density); err != nil || density != nil {
		t.Errorf("density %v, %v", density, err)
	}
}

func collectStrings(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close()
},
) ([]string, error) {
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Old: a material used by an active fleet cannot be deactivated (409 naming the fleet), and cannot be deleted either.
func TestMaterialDeleteInActiveFleet(t *testing.T) {
	e := newEnv(t)
	off := false
	ae := appErr(t, errOf(e.svc.Update(t.Context(), "OB", PatchInput{IsActive: &off}, admin)), apperr.CodeMaterialInActiveFleet)
	if ae.Message != "OB masih dipakai fleet aktif F1. Ganti material fleet itu atau nonaktifkan fleetnya dulu." || ae.GetStatus() != 409 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	ae = appErr(t, errOf(e.svc.Remove(t.Context(), "OB", admin)), apperr.CodeMaterialInUse)
	if ae.Message != "OB tidak bisa dihapus. Dipakai di 1 fleet, 1 geofence, 2 ritase. Nonaktifkan saja." {
		t.Errorf("%q", ae.Message)
	}
	// an unused material can be deactivated
	if _, err := e.svc.Create(t.Context(), limestone, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(t.Context(), "LIMESTONE", PatchInput{IsActive: &off}, admin); err != nil {
		t.Fatal(err)
	}
	// and an inactive fleet does not block it
	exec(t, e.pool, `UPDATE fleet SET is_active = false`)
	if _, err := e.svc.Update(t.Context(), "OB", PatchInput{IsActive: &off}, admin); err != nil {
		t.Fatal(err)
	}
}

func TestMaterialPayloadLast(t *testing.T) {
	e := newEnv(t)
	pl := []PayloadInput{{ModelID: "HD465-7R", Payload: 24}}
	ae := appErr(t, errOf(e.svc.Update(t.Context(), "OB", PatchInput{Payloads: &pl}, admin)), apperr.CodePayloadLast)
	if ae.Message != "Model HD785-7 harus punya payload minimal untuk satu material. Isi payload material lain dulu sebelum mengosongkan yang ini." || ae.GetStatus() != 409 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	if n := e.count(t, `SELECT count(*)::int FROM model_payload WHERE model_id = 'HD785-7' AND material_code = 'OB'`); n != 1 {
		t.Errorf("payload of HD785-7 not rolled back (%d)", n)
	}
	e.lines(t)
	// the same list with a payload for HD785-7 on another material is fine
	pl = []PayloadInput{{ModelID: "HD465-7R", Payload: 24}, {ModelID: "HD785-7", Payload: 41}}
	if _, err := e.svc.Update(t.Context(), "OB", PatchInput{Payloads: &pl}, admin); err != nil {
		t.Fatal(err)
	}
	// an unknown model in the patch is the 400, and rolls the row update back
	name := "Baru"
	bad := []PayloadInput{{ModelID: "PC2000-8", Payload: 1}}
	_ = appErr(t, errOf(e.svc.Update(t.Context(), "COAL", PatchInput{Name: &name, Payloads: &bad}, admin)), apperr.CodeMaterialModelUnknown)
	if n := e.count(t, `SELECT count(*)::int FROM material WHERE code = 'COAL' AND name = 'Baru'`); n != 0 {
		t.Error("name of the failed update was saved")
	}
}

func TestMaterialRemove(t *testing.T) {
	e := newEnv(t)
	own := limestone
	own.Payloads = []PayloadInput{{ModelID: "HD785-7", Payload: 30}}
	if _, err := e.svc.Create(t.Context(), own, admin); err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	if code, err := e.svc.Remove(t.Context(), "LIMESTONE", admin); err != nil || code != "LIMESTONE" {
		t.Fatalf("Remove = %q, %v", code, err)
	}
	if e.count(t, `SELECT count(*)::int FROM material WHERE code = 'LIMESTONE'`) != 0 ||
		e.count(t, `SELECT count(*)::int FROM model_payload WHERE material_code = 'LIMESTONE'`) != 0 {
		t.Error("material or payload still there")
	}
	if n := e.audits(t, "material_delete", "LIMESTONE"); n != 1 {
		t.Errorf("audit rows %d", n)
	}
	var data string
	if err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = 'material_delete'`).Scan(&data); err != nil || data != `{"name": "Batu gamping"}` {
		t.Errorf("audit data %s, %v", data, err)
	}
	e.lines(t, announced("LIMESTONE")...)
}

func TestMaterialRemoveInUse(t *testing.T) {
	e := newEnv(t)
	ae := appErr(t, errOf(e.svc.Remove(t.Context(), "OB", admin)), apperr.CodeMaterialInUse)
	if !strings.Contains(ae.Message, "fleet") || ae.GetStatus() != 409 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	// a target row alone also blocks, and shows as "target shift"
	exec(t, e.pool, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES ('2026-11-07', 'DS', 'COAL', 100)`)
	ae = appErr(t, errOf(e.svc.Remove(t.Context(), "COAL", admin)), apperr.CodeMaterialInUse)
	if ae.Message != "COAL tidak bisa dihapus. Dipakai di target shift. Nonaktifkan saja." {
		t.Errorf("%q", ae.Message)
	}
	if e.count(t, `SELECT count(*)::int FROM material WHERE code = 'OB'`) != 1 {
		t.Error("OB deleted")
	}
	e.lines(t)
}

// A cycle that lands between the usage check and the DELETE trips the foreign key: still the 409 (old test fakes a
// zero usage the same way), and the transaction is rolled back.
func TestMaterialRemoveFKRace(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.svc.usageOf = func(ctx context.Context, q dbtx, code string) (Usage, error) {
		if calls++; calls == 1 {
			return zeroUsage, nil // the check inside the transaction sees nothing
		}
		return usageOf(ctx, q, code) // the report after the FK error sees the truth
	}
	ae := appErr(t, errOf(e.svc.Remove(t.Context(), "OB", admin)), apperr.CodeMaterialInUse)
	if ae.GetStatus() != 409 || !strings.Contains(ae.Message, "1 fleet, 1 geofence, 2 ritase") {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	// the old test keeps the fake for both calls: the text is then "data lain"
	e.svc.usageOf = func(context.Context, dbtx, string) (Usage, error) { return zeroUsage, nil }
	ae = appErr(t, errOf(e.svc.Remove(t.Context(), "OB", admin)), apperr.CodeMaterialInUse)
	if ae.Message != "OB tidak bisa dihapus. Dipakai di data lain. Nonaktifkan saja." {
		t.Errorf("%q", ae.Message)
	}
	if e.count(t, `SELECT count(*)::int FROM model_payload WHERE material_code = 'OB'`) != 2 {
		t.Error("payloads of OB deleted: the transaction was not rolled back")
	}
	e.lines(t)
}

func TestMaterialNotFound(t *testing.T) {
	e := newEnv(t)
	ae := appErr(t, errOf(e.svc.Remove(t.Context(), "NOPE", admin)), apperr.CodeNotFound)
	if ae.Message != "Material NOPE tidak ditemukan. Muat ulang halaman lalu coba lagi." || ae.GetStatus() != 404 {
		t.Errorf("%d %q", ae.GetStatus(), ae.Message)
	}
	name := "Apa saja"
	_ = appErr(t, errOf(e.svc.Update(t.Context(), "NOPE", PatchInput{Name: &name}, admin)), apperr.CodeNotFound)
	en := i18n.WithLocale(t.Context(), i18n.LocaleEN)
	ae = appErr(t, errOf(e.svc.Remove(en, "NOPE", admin)), apperr.CodeNotFound)
	if !strings.HasPrefix(ae.Message, "Material NOPE") {
		t.Errorf("EN %q", ae.Message)
	}
}

// A failed publish after the commit is only logged: the material is saved and the call succeeds (old announce).
func TestMaterialAnnounceFailureIsLogged(t *testing.T) {
	e := newEnv(t)
	bad := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = bad.Close() })
	svc := NewAdminService(e.pool, bad)
	if code, err := svc.Create(t.Context(), limestone, admin); err != nil || code != "LIMESTONE" {
		t.Fatalf("Create = %q, %v", code, err)
	}
	if e.count(t, `SELECT count(*)::int FROM material WHERE code = 'LIMESTONE'`) != 1 {
		t.Error("material not saved")
	}
}
