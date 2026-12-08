package dispatch

// Cases ported from M:dispatch/unit-assign.test.ts (Assign from the unit detail: Next to dump/load, Loading/Dumping
// now, Cancel) and the new cases of dispatch.schema.test.ts, through the real handler stack (newCtlEnv).

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// assignFixture: DT-103 in F1 (dump GF-DZ-T1, no node), F5 switched on, dumping area GF-DZ-B1 active and joined to the
// road at DP_B1.
func assignFixture(t *testing.T, e *ctlEnv) {
	t.Helper()
	const geom = `ST_Multi(ST_GeomFromText('POLYGON((110 -3, 110.001 -3, 110.001 -3.001, 110 -3.001, 110 -3))', 4326))`
	exec(t, e.pool, `INSERT INTO road_node (id, kind, name, geom) VALUES ('DP_B1', 'dump_point', 'DP B1', ST_SetSRID(ST_MakePoint(110, -3), 4326))`)
	exec(t, e.pool, `INSERT INTO geofence (id, name, type, node_id, geom) VALUES ('GF-DZ-B1', 'Dumping B1', 'dumping', 'DP_B1', `+geom+`)`)
	exec(t, e.pool, `UPDATE fleet SET is_active = true WHERE id = 'F5'`)
	assign(t, e.pool, "DT-103", ptr("F1"), at("00:30"))
}

func (e *ctlEnv) audits(t *testing.T, id int64) string {
	t.Helper()
	var s string
	err := e.pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(action || ' ' || actor || ' ' || data::text, ' | ' ORDER BY id), '')
		FROM audit_log WHERE entity = 'dispatch_order' AND entity_id = $1`, fmt.Sprint(id)).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (e *ctlEnv) orderStatus(t *testing.T, id int64) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM dispatch_order WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// next_dump: the target holds the area and its node, the audit row is written, the simulator gets dumpNode, the unit
// assign read shows it as pending.
func TestCreateAssignNextDump(t *testing.T) {
	e := newCtlEnv(t)
	assignFixture(t, e)
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`)
	id := idOf(t, body)
	order := ctlOrder(id, "DT-103", "next_dump", "null", "null",
		`{"dumpName":"Dumping B1","dumpNode":"DP_B1","dumpGeofenceId":"GF-DZ-B1"}`, "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
	e.lines(t, orderLines(id, "DT-103", order,
		`"kind":"next_dump","orderId":`+fmt.Sprint(id)+`,"fleetId":null,"reasonCode":null,"dumpNode":"DP_B1",`)...)
	want := `unit_assign dispatcher {"kind": "next_dump", "target": {"dumpName": "Dumping B1", "dumpNode": "DP_B1", ` +
		`"dumpGeofenceId": "GF-DZ-B1"}, "unitId": "DT-103", "replaced": []}`
	if got := e.audits(t, id); got != want {
		t.Errorf("audit\n got  %s\n want %s", got, want)
	}
	code, body = e.as(t, http.MethodGet, "/api/dispatch/assign/DT-103", "")
	eq2(t, code, body, http.StatusOK, `{"data":{"assignment":{"kind":"fleet","fleetId":"F1","fleetName":"Fleet EX-01",`+
		`"loader":{"unitId":"EX-01","operatorName":null},`+places+`,"dumpOverridden":false,`+
		`"pending":{"id":`+fmt.Sprint(id)+`,"kind":"next_dump","status":"sent","dumpName":"Dumping B1","loaderUnitId":null,"fleetName":null},`+
		`"target":{"ritase":20},"assignedBy":null,"assignedAt":"2030-03-02T00:30:00.000Z","acknowledgedAt":null},`+
		`"dumps":[{"id":"GF-DZ-B1","name":"Dumping B1"}],`+
		`"fleets":[{"id":"F1","name":"Fleet EX-01","loaderUnitId":"EX-01","materialName":"Overburden"},`+
		`{"id":"F5","name":"Fleet EX-05","loaderUnitId":"EX-05","materialName":"Overburden"}]}}`)
}

// A new order cancels a next_dump that was accepted but has not applied; next_load gets the loader and fleet name.
func TestInsertOrderCancelsDeferred(t *testing.T) {
	e := newCtlEnv(t)
	assignFixture(t, e)
	_, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`)
	first := idOf(t, body)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'in_progress' WHERE id = $1`, first)
	e.rec.Reset()
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"next_load","fleetId":"F5"}`)
	id := idOf(t, body)
	order := ctlOrder(id, "DT-103", "next_load", `"F5"`, "null", `{"label":"Fleet EX-05","loaderUnitId":"EX-05"}`, "sent", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusCreated, `{"data":`+order+`}`)
	if s := e.orderStatus(t, first); s != "cancelled" {
		t.Errorf("first order %s", s)
	}
	cancel := fmt.Sprintf(`{"type":"order_updated","data":{"id":%d,"unitId":"DT-103","status":"cancelled"}}`, first)
	want := append([]string{"PUBLISH ui:events " + cancel, "PUBLISH ui:unit:DT-103 " + cancel},
		orderLines(id, "DT-103", order, `"kind":"next_load","orderId":`+fmt.Sprint(id)+`,"fleetId":"F5","reasonCode":null,`)...)
	e.lines(t, want...)
	if got := e.audits(t, id); !strings.HasSuffix(got, fmt.Sprintf(`"replaced": [%d]}`, first)) {
		t.Errorf("audit %s", got)
	}
	// every caller of insertOrder: an in-progress next_load is cancelled by a plain standby too (old quirk)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'in_progress' WHERE id = $1`, id)
	_, body = e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"standby"}`)
	if s := e.orderStatus(t, id); s != "cancelled" {
		t.Errorf("next_load after standby: %s", s)
	}
	if got := e.audits(t, idOf(t, body)); got != "" {
		t.Errorf("standby must not be audited: %s", got)
	}
}

// Every refusal of assignTarget, in its status; nothing is saved or published.
func TestCreateAssignRefused(t *testing.T) {
	e := newCtlEnv(t)
	assignFixture(t, e)
	exec(t, e.pool, `INSERT INTO geofence (id, name, type, is_active, node_id, geom) SELECT 'GF-DZ-OFF', 'Dumping Off', 'dumping', false, 'DP_B1', geom FROM geofence WHERE id = 'GF-DZ-B1'`)
	live := func(s string) { e.rdb.Set(t.Context(), "live:snapshot", s, 0) }
	for _, c := range []struct {
		name, live, body string
		status           int
		want             string
	}{
		{"same dump as the fleet", "", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-T1"}`, 409, errBody("CONFLICT", "Dumping T1 tidak aktif atau belum tersambung jalan. Pilih area dumping lain.")},
		{"same fleet", "", `{"unitId":"DT-103","kind":"next_load","fleetId":"F1"}`, 409, errBody("CONFLICT", "DT-103 sudah loading di fleet itu.")},
		{"fleet unknown", "", `{"unitId":"DT-103","kind":"next_load","fleetId":"F9"}`, 404, errBody("NOT_FOUND", "Fleet tidak ditemukan. Muat ulang halaman lalu coba lagi.")},
		{"dump_now empty", "", `{"unitId":"DT-103","kind":"dump_now","dumpGeofenceId":"GF-DZ-B1"}`, 409, errBody("UNIT_EMPTY", "Unit kosong. Pakai Next to dump.")},
		{"load_now loaded", `[{"id":"DT-103","st":"operating","ld":true}]`, `{"unitId":"DT-103","kind":"load_now","fleetId":"F5"}`, 409, errBody("UNIT_LOADED", "Unit masih bermuatan. Dumping dulu atau pakai Next to load.")},
		{"breakdown", `[{"id":"DT-103","st":"breakdown"}]`, `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`, 409, errBody("CONFLICT", "DT-103 sedang breakdown. Selesaikan perbaikan dulu.")},
		{"area inactive", "", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-OFF"}`, 409, errBody("CONFLICT", "Dumping Off tidak aktif atau belum tersambung jalan. Pilih area dumping lain.")},
		{"area unknown", "", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-NOPE"}`, 404, errBody("NOT_FOUND", "Area dumping tidak ditemukan. Muat ulang halaman lalu coba lagi.")},
		{"not a truck", "", `{"unitId":"EX-01","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`, 400, errBody("BAD_REQUEST", "Penugasan hanya untuk dump truck.")},
		{"truck without fleet", "", `{"unitId":"DT-305","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`, 409, errBody("CONFLICT", "DT-305 belum punya fleet. Pindahkan ke fleet dulu.")},
	} {
		if c.live != "" {
			live(c.live)
		} else {
			live(ctlLive)
		}
		code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", c.body)
		if code != c.status || body != c.want {
			t.Errorf("%s: got %d %s\nwant %d %s", c.name, code, body, c.status, c.want)
		}
	}
	// the dump in force: the truck's own Assign area wins over the fleet's
	live(ctlLive)
	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-B1' WHERE unit_id = 'DT-103' AND ended_at IS NULL`)
	code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`)
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "DT-103 sudah dumping ke Dumping B1."))
	e.lines(t)
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM dispatch_order`); n != 0 {
		t.Errorf("%d orders saved", n)
	}
}

// Cancel: cancelled in the DB, audited, worker, board and simulator told in that order; a second cancel is 409 and the
// pending line is gone. An order that is not next_dump/next_load cannot be cancelled here.
func TestCancelAssign(t *testing.T) {
	e := newCtlEnv(t)
	assignFixture(t, e)
	_, body := e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"next_load","fleetId":"F5"}`)
	id := idOf(t, body)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'in_progress' WHERE id = $1`, id)
	e.rec.Reset()
	path := fmt.Sprintf("/api/dispatch/orders/%d/cancel", id)
	code, body := e.as(t, http.MethodPost, path, "")
	order := ctlOrder(id, "DT-103", "next_load", `"F5"`, "null", `{"label":"Fleet EX-05","loaderUnitId":"EX-05"}`, "cancelled", `"dispatcher"`, "null")
	eq2(t, code, body, http.StatusOK, `{"data":`+order+`}`)
	ui := fmt.Sprintf(`{"type":"order_updated","data":{"id":%d,"unitId":"DT-103","status":"cancelled"}}`, id)
	e.lines(t,
		fmt.Sprintf(`XADD evt:ops {"ts":"%s","actor":"dispatcher","type":"order_cancelled","unitId":"DT-103","orderId":%d}`, ctlSim, id),
		"PUBLISH ui:events "+ui, "PUBLISH ui:unit:DT-103 "+ui,
		fmt.Sprintf(`PUBLISH cmd:sim {"cmd":"cancel_order","unitId":"DT-103","orderId":%d}`, id),
	)
	audit := e.audits(t, id)
	if !strings.HasPrefix(audit, "unit_assign dispatcher ") || !strings.Contains(audit, ` | unit_assign_cancel dispatcher {"kind": "next_load", `+
		`"target": {"label": "Fleet EX-05", "loaderUnitId": "EX-05"}, "unitId": "DT-103"}`) {
		t.Errorf("audit %s", audit)
	}
	e.rec.Reset()
	code, body = e.as(t, http.MethodPost, path, "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Penugasan ini sudah berlaku atau sudah dibatalkan."))
	e.lines(t)
	if _, body = e.as(t, http.MethodGet, "/api/dispatch/assign/DT-103", ""); !strings.Contains(body, `"pending":null`) {
		t.Errorf("pending after cancel: %s", body)
	}
	_, body = e.as(t, http.MethodPost, "/api/dispatch/orders", `{"unitId":"DT-103","kind":"go_to_workshop"}`)
	other := idOf(t, body)
	code, body = e.as(t, http.MethodPost, fmt.Sprintf("/api/dispatch/orders/%d/cancel", other), "")
	eq2(t, code, body, http.StatusConflict, errBody("CONFLICT", "Penugasan ini sudah berlaku atau sudah dibatalkan."))
	if s := e.orderStatus(t, other); s != "sent" {
		t.Errorf("go_to_workshop %s", s)
	}
	code, body = e.as(t, http.MethodPost, "/api/dispatch/orders/abc/cancel", "")
	eq2(t, code, body, http.StatusBadRequest, validation(": Input tidak valid: diharapkan number, diterima NaN"))
}

// The assign read: the override dump replaces the fleet's (dumpOverridden), an unknown unit gets the empty card, a bad
// code is the bare unitIdSchema text.
func TestUnitAssignRead(t *testing.T) {
	e := newCtlEnv(t)
	assignFixture(t, e)
	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-B1' WHERE unit_id = 'DT-103' AND ended_at IS NULL`)
	_, body := e.as(t, http.MethodGet, "/api/dispatch/assign/DT-103", "")
	if !strings.Contains(body, `"dump":{"id":"GF-DZ-B1","name":"Dumping B1"},"material":{"code":"OB","name":"Overburden","unit":"BCM"},"dumpOverridden":true,"pending":null,"target"`) {
		t.Errorf("override: %s", body)
	}
	_, body = e.as(t, http.MethodGet, "/api/dispatch/assign/NOPE-01", "")
	if !strings.HasPrefix(body, `{"data":{"assignment":{"kind":"none","fleetId":null,"fleetName":null,"loader":null,"load":null,"dump":null,"material":null,"target":null,"assignedBy":null,"assignedAt":null,"acknowledgedAt":null},"dumps":[`) {
		t.Errorf("unknown unit: %s", body)
	}
	code, body := e.as(t, http.MethodGet, "/api/dispatch/assign/x", "")
	eq2(t, code, body, http.StatusBadRequest, validation(": Kode unit tidak valid"))
	// any signed-in user may read it (requireAccess() without a key)
	code, _ = e.do(t, ctlCall{method: http.MethodGet, path: "/api/dispatch/assign/DT-103", token: e.safety})
	if code != http.StatusOK {
		t.Errorf("safety read: %d", code)
	}
}

// 401 without a session on both new routes, 403 for a role without `dispatch` on cancel (with a bad id: 403 first).
func TestAccessDispatchAssign(t *testing.T) {
	e := newCtlEnv(t)
	for _, path := range []string{"/api/dispatch/assign/x"} {
		code, body := e.do(t, ctlCall{method: http.MethodGet, path: path})
		eq2(t, code, body, http.StatusUnauthorized, errBody("UNAUTHORIZED", "Sesi berakhir. Silakan masuk lagi."))
	}
	code, body := e.do(t, ctlCall{method: http.MethodPost, path: "/api/dispatch/orders/abc/cancel"})
	eq2(t, code, body, http.StatusUnauthorized, errBody("UNAUTHORIZED", "Sesi berakhir. Silakan masuk lagi."))
	code, body = e.do(t, ctlCall{method: http.MethodPost, path: "/api/dispatch/orders/abc/cancel", token: e.safety})
	eq2(t, code, body, http.StatusForbidden, errBody("FORBIDDEN", "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."))
	e.lines(t)
}

// dispatch.schema.test.ts "Assign dari detail unit": load needs a fleet, dump needs a dumping area.
func TestCreateAssignSchema(t *testing.T) {
	e := newCtlEnv(t)
	for _, c := range []struct{ name, body, want string }{
		{"next_load without fleet", `{"unitId":"DT-101","kind":"next_load"}`, validation(" (fleetId): Pilih front loading tujuan")},
		{"load_now with fleet null", `{"unitId":"DT-101","kind":"load_now","fleetId":null}`, validation(" (fleetId): Pilih front loading tujuan")},
		{"dump_now without area", `{"unitId":"DT-101","kind":"dump_now"}`, validation(" (dumpGeofenceId): Pilih area dumping tujuan")},
		{"area pattern", `{"unitId":"DT-101","kind":"next_dump","dumpGeofenceId":"DZ-B1"}`, validation(" (dumpGeofenceId): ID geofence tidak valid")},
		{"note too long", `{"unitId":"DT-101","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1","note":"` + strings.Repeat("x", 301) + `"}`, validation(" (note): Terlalu besar: diharapkan string memiliki <=300 karakter")},
	} {
		code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", c.body)
		if code != http.StatusBadRequest || body != c.want {
			t.Errorf("%s: got %d %s\nwant 400 %s", c.name, code, body, c.want)
		}
	}
	// the valid bodies of the old test pass the schema: DT-101 is not live, so they reach the service (404)
	for _, b := range []string{
		`{"unitId":"DT-101","kind":"next_load","fleetId":"F2"}`,
		`{"unitId":"DT-101","kind":"load_now","fleetId":"F2","note":"cepat"}`,
		`{"unitId":"DT-101","kind":"next_dump","dumpGeofenceId":"GF-DZ-B1"}`,
		`{"unitId":"DT-101","kind":"dump_now","dumpGeofenceId":"GF-DZ-T1"}`,
	} {
		if code, body := e.as(t, http.MethodPost, "/api/dispatch/orders", b); code != http.StatusNotFound {
			t.Errorf("%s: %d %s", b, code, body)
		}
	}
	code, body := e.do(t, ctlCall{method: http.MethodPost, path: "/api/dispatch/orders", token: e.dispatcher, lang: "en", body: `{"unitId":"DT-101","kind":"dump_now"}`})
	eq2(t, code, body, http.StatusBadRequest, errBody("VALIDATION", "The submitted data is not valid (dumpGeofenceId): Pilih area dumping tujuan."))
}

// Accepting load_now on the tablet sets Operating like a fleet move; next_dump carries the dump node to the simulator.
func TestAckAssignKinds(t *testing.T) {
	e := newAckEnv(t)
	id := e.order(t, "load_now", ptr("F5"), `{"label":"Fleet EX-05","loaderUnitId":"EX-05"}`)
	e.ack(t, id)
	e.lines(t, opsAcked(id), simOrder(id, "load_now", `"fleetId":"F5","reasonCode":null,`), opsStatus("operating", "null"), simStatus("operating", "null"))
	e.rec.Reset()
	id = e.order(t, "next_dump", nil, `{"dumpName":"Dumping B1","dumpNode":"DP_B1","dumpGeofenceId":"GF-DZ-B1"}`)
	e.ack(t, id)
	e.lines(t, opsAcked(id), simOrder(id, "next_dump", `"fleetId":null,"reasonCode":null,"dumpNode":"DP_B1",`))
}

func TestAssignPayloadTypes(t *testing.T) {
	t.Parallel()
	jsjson.CheckType(t, reflect.TypeFor[UnitAssignDTO]())
	jsjson.CheckType(t, reflect.TypeFor[PendingAssign]())
}
