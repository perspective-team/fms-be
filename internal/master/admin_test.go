package master

// Port of master.service.test.ts (unit, operator, delay code and quick message CRUD) over a fixture shaped like the
// demo seed: DT-101, EX-01 (loader of the active fleet F1), OPR-1001, S01 and BC06 are ids of the site files, so they
// are built in. Every test has its own migrated database.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	simNow = "2026-11-07T02:00:00.000Z"
	admin  = "admin"
	bka    = "bka"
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
		   ('HD785-7', 'dump_truck', 'Komatsu', 'HD785-7', 'dt'), ('PC2000-8', 'excavator', 'Komatsu', 'PC2000-8', 'ex')`,
		`INSERT INTO unit (id, model_id, class, devices) VALUES
		   ('EX-01', 'PC2000-8', 'excavator', '{"payload_source":"plm"}'), ('DT-101', 'HD785-7', 'dump_truck', '{}')`,
		`INSERT INTO operator (id, full_name, crew, role, employee_no) VALUES
		   ('OPR-1001', 'Agus', 'A', 'operator', 'BKA-1001'), ('OPR-1002', 'Budi', 'B', 'operator', 'BKA-1002')`,
		`INSERT INTO material (code, name, unit, kind, density_t_per_bcm, color, sort, is_active)
		   VALUES ('OB', 'Overburden', 'BCM', 'waste', 2.35, 'chart-1', 1, true)`,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326)))`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, is_active) VALUES ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01', true)`,
		`DELETE FROM delay_code`,
		`INSERT INTO delay_code (code, category, name) VALUES ('S01', 'standby', 'Tunggu muat'), ('S02', 'standby', 'Istirahat')`,
		`DELETE FROM quick_message`, // migrations seed delay codes and quick messages: the tests want only their own
		`INSERT INTO quick_message (code, kind, text, sort, is_active) VALUES
		   ('BC06', 'broadcast', 'Kondisi aman.', 6, true), ('Q01', 'operator_to_dispatcher', 'Siap', 1, true)`,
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

func (e *env) audits(t *testing.T, entity, id string) []string {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT action FROM audit_log WHERE entity = $1 AND entity_id = $2 ORDER BY id`, entity, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// auditData is the data of the last audit row of OPR-9901 with this action.
func (e *env) auditData(t *testing.T, action string) string {
	t.Helper()
	var data string
	err := e.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE entity_id = 'OPR-9901' AND action = $1 ORDER BY id DESC LIMIT 1`, action).Scan(&data)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// rowText is the whole row of a unit or operator as text (updated_at included), to see that a write left it alone.
func (e *env) rowText(t *testing.T, table, id string) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT t::text FROM `+table+` t WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *env) lines(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}

// announced is what a saved unit publishes (old announceUnit): the worker event.
func announced(unitID string) string {
	return `XADD evt:ops {"ts":"` + simNow + `","actor":"admin","type":"units_changed","unitId":"` + unitID + `"}`
}

// fail asserts that err is the business error with this code and returns its message.
func fail(t *testing.T, err error, code apperr.Code) string {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want error %s, got %v", code, err)
	}
	if ae.Code != code {
		t.Fatalf("error code %s (%s), want %s", ae.Code, ae.Message, code)
	}
	return ae.Message
}

func str(s string) *string { return &s }

func year(y int16) *int16 { return &y }

func unitIn(id string) UnitInput {
	return UnitInput{ID: id, ModelID: "HD785-7", Year: year(2024), HmStart: 10, Tablet: str("TAB-990"), IsActive: true}
}

func operatorIn(id string) OperatorInput {
	return OperatorInput{
		ID: id, Name: "Tes C2b", Crew: "A", Role: "operator", SimperNumber: str("SIM-1"), SimperPermits: str("HD785, PC2000"),
		SimperExpiry: str("2027-12-31"), IsActive: true, PIN: str("4321"),
	}
}

// Unit: create (class from the model, the chat of the unit), update, delete, with an audit row each and the worker told.
func TestUnitCRUD(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in := unitIn("DT-990")
	if _, err := e.svc.CreateUnit(ctx, in, admin); err != nil {
		t.Fatal(err)
	}
	var cls string
	var devices string
	if err := e.pool.QueryRow(ctx, `SELECT class, devices::text FROM unit WHERE id = 'DT-990'`).Scan(&cls, &devices); err != nil {
		t.Fatal(err)
	}
	if cls != "dump_truck" || !strings.Contains(devices, `"tablet": "TAB-990"`) {
		t.Errorf("class %q devices %s", cls, devices)
	}
	if n := e.count(t, `SELECT count(*)::int FROM conversation WHERE id = 'unit:DT-990'`); n != 1 {
		t.Errorf("conversation rows = %d", n)
	}
	_, err := e.svc.CreateUnit(ctx, in, admin)
	fail(t, err, apperr.CodeMasterExists)

	up := in
	up.ID, up.Year, up.IsActive = "", year(2025), false
	if _, err := e.svc.UpdateUnit(ctx, "DT-990", up, admin); err != nil {
		t.Fatal(err)
	}
	var y int16
	var active bool
	if err := e.pool.QueryRow(ctx, `SELECT year, is_active FROM unit WHERE id = 'DT-990'`).Scan(&y, &active); err != nil {
		t.Fatal(err)
	}
	if y != 2025 || active {
		t.Errorf("year %d active %v", y, active)
	}
	if _, err := e.svc.RemoveUnit(ctx, bka, "DT-990", admin); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*)::int FROM unit WHERE id = 'DT-990'`); n != 0 {
		t.Errorf("unit rows after delete = %d", n)
	}
	if got := e.audits(t, "unit", "DT-990"); !slices.Equal(got, []string{"unit_create", "unit_update", "unit_delete"}) {
		t.Errorf("audit actions %v", got)
	}
	// the worker is told on every save (#24)
	e.lines(t, announced("DT-990"), announced("DT-990"), announced("DT-990"))
}

// The devices of an update are merged into the old ones: a key the form does not know (payload_source) stays.
func TestUpdateUnitKeepsOtherDevices(t *testing.T) {
	e := newEnv(t)
	up := unitIn("")
	up.ModelID, up.Tablet = "PC2000-8", nil
	if _, err := e.svc.UpdateUnit(t.Context(), "EX-01", up, admin); err != nil {
		t.Fatal(err)
	}
	var devices string
	if err := e.pool.QueryRow(t.Context(), `SELECT devices::text FROM unit WHERE id = 'EX-01'`).Scan(&devices); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(devices, `"payload_source": "plm"`) {
		t.Errorf("devices %s lost payload_source", devices)
	}
}

// The haul group of a unit: saved, kept when the body leaves it out, cleared by null, and in the overview.
func TestUnitHaulGroup(t *testing.T) {
	w := newWeb(t)
	const rest = `"modelId":"HD785-7","year":2024,"hmStart":10,"gpsImei":null,"fuelFlowMeter":null,"dashcam":null,"tablet":null,"isActive":true}`
	group := func() string {
		var g string
		if err := w.env.pool.QueryRow(t.Context(), `SELECT coalesce(haul_group, 'none') FROM unit WHERE id = 'DT-990'`).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	w.expect(t, req{method: http.MethodPost, path: "/api/master/units", token: w.admin, body: `{"id":"DT-990","haulGroup":"external",` + rest},
		http.StatusCreated, `{"data":{"id":"DT-990"}}`)
	if g := group(); g != "external" {
		t.Errorf("created: %s", g)
	}
	if _, ov := w.do(t, req{method: http.MethodGet, path: "/api/master/overview", token: w.admin}); !strings.Contains(ov, `"id":"DT-990","cls":"dump_truck","modelId":"HD785-7","year":2024,"hmStart":10,"haulGroup":"external"`) {
		t.Errorf("overview %s", ov)
	}
	for _, c := range []struct{ body, want string }{
		{`{"haulGroup":"internal",` + rest, "internal"}, {`{` + rest, "internal"}, {`{"haulGroup":null,` + rest, "none"},
	} {
		w.expect(t, req{method: http.MethodPatch, path: "/api/master/units/DT-990", token: w.admin, body: c.body}, http.StatusOK, `{"data":{"id":"DT-990"}}`)
		if g := group(); g != c.want {
			t.Errorf("after %s: %s, want %s", c.body, g, c.want)
		}
	}
}

// A form opened before another admin saved (updatedAt differs) is 409 MASTER_STALE; the same version saves; no version
// (an old client) saves too.
func TestUpdateStaleMaster(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	var cur string
	if err := e.pool.QueryRow(ctx,
		`SELECT to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"') FROM unit WHERE id = 'DT-101'`).Scan(&cur); err != nil {
		t.Fatal(err)
	}
	before := e.rowText(t, "unit", "DT-101")
	up := unitIn("")
	up.Tablet, up.Year = nil, year(2031)
	up.ExpectUpdatedAt = str("2020-01-01T00:00:00.000Z")
	_, err := e.svc.UpdateUnit(ctx, "DT-101", up, admin)
	fail(t, err, apperr.CodeMasterStale)
	up.ExpectUpdatedAt = str("not a date at all") // Invalid Date never equals the version
	_, err = e.svc.UpdateUnit(ctx, "DT-101", up, admin)
	fail(t, err, apperr.CodeMasterStale)
	// a stale write changes nothing: the row, the audit log and the worker stay as they were
	if after := e.rowText(t, "unit", "DT-101"); after != before {
		t.Errorf("stale update changed the row\n before %s\n after  %s", before, after)
	}
	if n := e.count(t, `SELECT count(*)::int FROM audit_log`); n != 0 {
		t.Errorf("audit rows after stale updates = %d", n)
	}
	e.lines(t)

	up.ExpectUpdatedAt = &cur
	if _, err := e.svc.UpdateUnit(ctx, "DT-101", up, admin); err != nil {
		t.Fatal(err)
	}
	if after := e.rowText(t, "unit", "DT-101"); after == before {
		t.Error("the update with the right version left the row (and its updated_at) as it was")
	}
	up.ExpectUpdatedAt = nil
	if _, err := e.svc.UpdateUnit(ctx, "DT-101", up, admin); err != nil {
		t.Fatal(err)
	}

	opBefore := e.rowText(t, "operator", "OPR-1001")
	op := operatorIn("")
	op.PIN = nil
	op.ExpectUpdatedAt = str("2020-01-01T00:00:00.000Z")
	_, err = e.svc.UpdateOperator(ctx, "OPR-1001", op, admin)
	fail(t, err, apperr.CodeMasterStale)
	if after := e.rowText(t, "operator", "OPR-1001"); after != opBefore {
		t.Errorf("stale operator update changed the row\n before %s\n after  %s", opBefore, after)
	}
	if got := e.audits(t, "operator", "OPR-1001"); len(got) != 0 {
		t.Errorf("operator audit rows after a stale update = %v", got)
	}
	op.ExpectUpdatedAt = nil
	if _, err := e.svc.UpdateOperator(ctx, "OPR-1001", op, admin); err != nil {
		t.Fatal(err)
	}
	if after := e.rowText(t, "operator", "OPR-1001"); after == opBefore {
		t.Error("the operator update left the row (and its updated_at) as it was")
	}
}

// A unit that does not exist: update is 404 named "Unit X"; the model is checked before.
func TestUpdateUnitNotFoundAndModel(t *testing.T) {
	e := newEnv(t)
	up := unitIn("")
	_, err := e.svc.UpdateUnit(t.Context(), "DT-777", up, admin)
	if msg := fail(t, err, apperr.CodeNotFound); msg != "Unit DT-777 tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message %q", msg)
	}
	up.ModelID = "NOPE"
	_, err = e.svc.UpdateUnit(t.Context(), "DT-777", up, admin)
	fail(t, err, apperr.CodeMasterModelUnknown)
	in := unitIn("DT-991")
	in.ModelID = "NOPE"
	_, err = e.svc.CreateUnit(t.Context(), in, admin)
	fail(t, err, apperr.CodeMasterModelUnknown)
	e.lines(t) // nothing was saved, nothing was announced
}

// Master data of the site files (units, operators, delay codes, quick messages) cannot be deleted, even before the 404.
func TestDeleteBuiltIn(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	_, err := e.svc.RemoveUnit(ctx, bka, "DT-101", admin)
	fail(t, err, apperr.CodeMasterBuiltIn)
	_, err = e.svc.RemoveOperator(ctx, bka, "OPR-1001", admin)
	fail(t, err, apperr.CodeMasterBuiltIn)
	_, err = e.svc.RemoveDelayCode(ctx, bka, "S01", admin)
	fail(t, err, apperr.CodeMasterBuiltIn)
	_, err = e.svc.RemoveQuickMessage(ctx, bka, "BC06", admin)
	fail(t, err, apperr.CodeMasterBuiltIn)
	_, err = e.svc.RemoveQuickMessage(ctx, bka, "Q98", admin)
	fail(t, err, apperr.CodeNotFound)
	if n := e.count(t, `SELECT count(*)::int FROM audit_log`); n != 0 {
		t.Errorf("audit rows = %d", n)
	}
	e.lines(t) // a refused delete announces nothing
}

// A record with history cannot be deleted: 409 MASTER_IN_USE (a foreign key), not a 500, and nothing is lost.
func TestDeleteInUse(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.svc.CreateUnit(ctx, unitIn("DT-990"), admin); err != nil {
		t.Fatal(err)
	}
	exec(t, e.pool, `INSERT INTO message (conversation_id, sender_kind, body) VALUES ('unit:DT-990', 'dispatcher', 'Tes C2b')`)
	_, err := e.svc.RemoveUnit(ctx, bka, "DT-990", admin)
	if msg := fail(t, err, apperr.CodeMasterInUse); msg != "DT-990 tidak bisa dihapus karena sudah punya riwayat. Nonaktifkan saja." {
		t.Errorf("message %q", msg)
	}
	if n := e.count(t, `SELECT count(*)::int FROM unit WHERE id = 'DT-990'`); n != 1 {
		t.Errorf("unit rows = %d", n)
	}

	// a delay code with a status row
	if _, err := e.svc.CreateDelayCode(ctx, DelayCodeInput{Code: "S99", Category: "standby", Name: "Tes C2b", IsActive: true}, admin); err != nil {
		t.Fatal(err)
	}
	exec(t, e.pool, `INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, ended_at, source, shift_date, shift_code)
	  VALUES ('DT-101', 'standby', 'S99', now() - interval '2 hour', now() - interval '1 hour', 'dispatcher', current_date, 'DS')`)
	_, err = e.svc.RemoveDelayCode(ctx, bka, "S99", admin)
	fail(t, err, apperr.CodeMasterInUse)
	// an operator in a roster
	exec(t, e.pool, `INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-9902', 'Tes', 'A', 'operator')`,
		`INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at)
		   VALUES ('DT-101', 'OPR-9902', current_date, 'DS', now() - interval '3 hour', now() - interval '2 hour')`)
	_, err = e.svc.RemoveOperator(ctx, bka, "OPR-9902", admin)
	fail(t, err, apperr.CodeMasterInUse)
}

// A unit is refused for deactivation while it is the loader of an active fleet, and while an operator is logged in on
// its tablet; the operator likewise.
func TestUnitInSession(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	up := unitIn("")
	up.ModelID, up.Tablet, up.IsActive = "PC2000-8", nil, false
	_, err := e.svc.UpdateUnit(ctx, "EX-01", up, admin)
	if msg := fail(t, err, apperr.CodeUnitLoaderActive); msg != "EX-01 masih alat muat Fleet 1 yang aktif. Ganti alat muat di Setting fleet dulu." {
		t.Errorf("message %q", msg)
	}

	exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
	  VALUES ('DT-101', 'OPR-1001', current_date, 'DS', now())`)
	up = unitIn("")
	up.Tablet, up.IsActive = nil, false
	_, err = e.svc.UpdateUnit(ctx, "DT-101", up, admin)
	if msg := fail(t, err, apperr.CodeUnitInSession); msg != "DT-101 sedang dipakai operator OPR-1001 di tablet. Minta operator Shift selesai dulu." {
		t.Errorf("message %q", msg)
	}
	op := operatorIn("")
	op.PIN, op.IsActive = nil, false
	_, err = e.svc.UpdateOperator(ctx, "OPR-1001", op, admin)
	if msg := fail(t, err, apperr.CodeOperatorInSession); msg != "OPR-1001 masih login di tablet DT-101. Minta operator Shift selesai dulu." {
		t.Errorf("message %q", msg)
	}
	// a closed session no longer blocks
	exec(t, e.pool, `UPDATE operator_session SET logout_at = now()`)
	if _, err := e.svc.UpdateOperator(ctx, "OPR-1001", op, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateUnit(ctx, "DT-101", up, admin); err != nil {
		t.Fatal(err)
	}
}

// Operator: the PIN is hashed, sim_profile is untouched, a null PIN keeps the old one, the audit rows have no PIN.
func TestOperatorCRUD(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.svc.CreateOperator(ctx, operatorIn("OPR-9901"), admin); err != nil {
		t.Fatal(err)
	}
	var hash, permits string
	var sim *string
	if err := e.pool.QueryRow(ctx, `SELECT pin_hash, (simper->'permits')::text, sim_profile::text FROM operator WHERE id = 'OPR-9901'`).
		Scan(&hash, &permits, &sim); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$2") || sim != nil {
		t.Errorf("hash %q sim_profile %v", hash, sim)
	}
	if strings.ReplaceAll(permits, " ", "") != `["HD785","PC2000"]` {
		t.Errorf("permits %s", permits)
	}
	_, err := e.svc.CreateOperator(ctx, operatorIn("OPR-9901"), admin)
	fail(t, err, apperr.CodeMasterExists)
	if _, err := e.svc.RemoveOperator(ctx, bka, "OPR-9901", admin); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.UpdateOperator(ctx, "OPR-9901", operatorIn(""), admin)
	if msg := fail(t, err, apperr.CodeNotFound); msg != "Operator OPR-9901 tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message %q", msg)
	}
}

// A null PIN on update keeps the old hash, a new one replaces it; the audit rows never hold a PIN.
func TestOperatorPIN(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	if _, err := e.svc.CreateOperator(ctx, operatorIn("OPR-9901"), admin); err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := e.pool.QueryRow(ctx, `SELECT pin_hash FROM operator WHERE id = 'OPR-9901'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	up := operatorIn("")
	up.Name, up.PIN = "Tes C2b ubah", nil
	if _, err := e.svc.UpdateOperator(ctx, "OPR-9901", up, admin); err != nil {
		t.Fatal(err)
	}
	var after, name string
	if err := e.pool.QueryRow(ctx, `SELECT pin_hash, full_name FROM operator WHERE id = 'OPR-9901'`).Scan(&after, &name); err != nil {
		t.Fatal(err)
	}
	if after != hash || name != "Tes C2b ubah" {
		t.Errorf("pin hash changed or name %q", name)
	}
	pinIs := func(h, pin string) bool { return bcrypt.CompareHashAndPassword([]byte(h), []byte(pin)) == nil }
	if !pinIs(hash, "4321") || !pinIs(after, "4321") {
		t.Error("the PIN given at create is not the one the hash checks (a null PIN must keep it)")
	}
	up.PIN = str("9999")
	if _, err := e.svc.UpdateOperator(ctx, "OPR-9901", up, admin); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT pin_hash FROM operator WHERE id = 'OPR-9901'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after == hash || !pinIs(after, "9999") || pinIs(after, "4321") {
		t.Error("the new PIN is not what the hash checks after the update")
	}
	e.checkPINAudits(t)
}

// checkPINAudits: the audit rows of OPR-9901 never hold a PIN, the update says it changed.
func (e *env) checkPINAudits(t *testing.T) {
	t.Helper()
	if created := e.auditData(t, "operator_create"); strings.Contains(created, "pin") {
		t.Errorf("create audit has the PIN: %s", created)
	}
	if updated := e.auditData(t, "operator_update"); !strings.Contains(updated, `"pinChanged": true`) || strings.Contains(updated, `"pin":`) {
		t.Errorf("update audit %s", updated)
	}
}

// The NIK is unique: the write the index refuses is 409 NIK_TAKEN (create and update), and an operator keeps its own NIK.
func TestNikTaken(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in := operatorIn("OPR-9903")
	in.EmployeeNo = str("BKA-1001") // OPR-1001's
	_, err := e.svc.CreateOperator(ctx, in, admin)
	if msg := fail(t, err, apperr.CodeNikTaken); msg != "NIK BKA-1001 sudah dipakai operator lain. Cek lagi NIK-nya." {
		t.Errorf("message %q", msg)
	}
	if n := e.count(t, `SELECT count(*)::int FROM operator WHERE id = 'OPR-9903'`); n != 0 {
		t.Errorf("operator rows = %d", n)
	}
	up := operatorIn("")
	up.PIN, up.EmployeeNo = nil, str("BKA-1002") // OPR-1002's
	_, err = e.svc.UpdateOperator(ctx, "OPR-1001", up, admin)
	fail(t, err, apperr.CodeNikTaken)
	up.EmployeeNo = str("BKA-1001") // its own
	if _, err := e.svc.UpdateOperator(ctx, "OPR-1001", up, admin); err != nil {
		t.Fatal(err)
	}
	// the old precedence: a missing operator is 404, the UPDATE matches no row so the index is never tripped
	up.EmployeeNo = str("BKA-1002")
	_, err = e.svc.UpdateOperator(ctx, "OPR-7777", up, admin)
	fail(t, err, apperr.CodeNotFound)
}

// Delay code: add, deactivate, update of a missing code is 404, delete of an own code works.
func TestDelayCodeCRUD(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in := DelayCodeInput{Code: "S99", Category: "standby", Name: "Tes C2b", IsActive: true}
	if _, err := e.svc.CreateDelayCode(ctx, in, admin); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.CreateDelayCode(ctx, in, admin)
	fail(t, err, apperr.CodeMasterExists)
	in.Code, in.IsActive, in.Pinned = "", false, true
	if _, err := e.svc.UpdateDelayCode(ctx, "S99", in, admin); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*)::int FROM delay_code WHERE code = 'S99' AND is_active`); n != 0 {
		t.Errorf("active rows = %d", n)
	}
	if n := e.count(t, `SELECT count(*)::int FROM delay_code WHERE code = 'S99' AND pinned`); n != 1 {
		t.Errorf("pinned rows = %d", n)
	}
	_, err = e.svc.UpdateDelayCode(ctx, "S98", in, admin)
	if msg := fail(t, err, apperr.CodeNotFound); msg != "Kode delay S98 tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message %q", msg)
	}
	if _, err := e.svc.RemoveDelayCode(ctx, bka, "S99", admin); err != nil {
		t.Fatal(err)
	}
	if got := e.audits(t, "delay_code", "S99"); !slices.Equal(got, []string{"delay_code_create", "delay_code_update", "delay_code_delete"}) {
		t.Errorf("audit actions %v", got)
	}
	e.lines(t) // a delay code is not announced
}

// Quick message: from the table, an inactive one leaves the tablet list, an own one can be deleted.
func TestQuickMessageCRUD(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	read := NewService(e.pool)
	if _, err := e.svc.CreateQuickMessage(ctx, QuickMessageInput{Code: "Q99", Kind: "operator_to_dispatcher", Text: "Tes C2b", Sort: 99, IsActive: true}, admin); err != nil {
		t.Fatal(err)
	}
	list, err := read.QuickMessagesByKind(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := list.Get("operator_to_dispatcher"); len(l) != 2 || l[1] != (QuickMessage{Code: "Q99", Text: "Tes C2b"}) {
		t.Errorf("operator_to_dispatcher = %v", l)
	}
	if _, err := e.svc.UpdateQuickMessage(ctx, "BC06", QuickMessageInput{Kind: "broadcast", Text: "Kondisi aman.", Sort: 6}, admin); err != nil {
		t.Fatal(err)
	}
	if list, err = read.QuickMessagesByKind(ctx); err != nil {
		t.Fatal(err)
	} else if _, ok := list.Get("broadcast"); ok {
		t.Error("a direction without an active message is still a key")
	}
	if _, err := e.svc.RemoveQuickMessage(ctx, bka, "Q99", admin); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.UpdateQuickMessage(ctx, "Q98", QuickMessageInput{Kind: "broadcast", Text: "xx"}, admin)
	if msg := fail(t, err, apperr.CodeNotFound); msg != "Pesan cepat Q98 tidak ditemukan. Muat ulang halaman lalu coba lagi." {
		t.Errorf("message %q", msg)
	}
}

// DelayCodes and Operators (exported for the reports): ordered, never nil; only active operators, no secrets.
func TestDelayCodesAndOperators(t *testing.T) {
	e := newEnv(t)
	exec(t, e.pool, `UPDATE operator SET is_active = false WHERE id = 'OPR-1002'`)
	read := NewService(e.pool)
	codes, err := read.DelayCodes(t.Context())
	if err != nil || len(codes) != 2 || codes[0] != (DelayCode{Code: "S01", Category: "standby", Name: "Tunggu muat"}) {
		t.Errorf("delay codes = %v, %v", codes, err)
	}
	ops, err := read.Operators(t.Context())
	if err != nil || len(ops) != 1 || ops[0].ID != "OPR-1001" || ops[0].PhotoUpdatedAt != nil {
		t.Errorf("operators = %+v, %v", ops, err)
	}
	exec(t, e.pool, `DELETE FROM delay_code`)
	if codes, err = read.DelayCodes(t.Context()); err != nil || codes == nil || len(codes) != 0 {
		t.Errorf("empty delay codes = %v, %v", codes, err)
	}
}

// A save of a unit never fails because the worker notice failed: the data is saved (old afterCommit).
func TestAnnounceFailureIsNotAnError(t *testing.T) {
	e := newEnv(t)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	t.Cleanup(func() { _ = dead.Close() })
	svc := NewAdminService(e.pool, dead)
	if _, err := svc.CreateUnit(t.Context(), unitIn("DT-992"), admin); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*)::int FROM unit WHERE id = 'DT-992'`); n != 1 {
		t.Errorf("unit rows = %d", n)
	}
}
