package tablet

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// stateKeys is the key order of the state() literal (tablet.service.ts:760-815).
var stateKeys = []string{
	"now", "shift", "session", "unit", "operator", "fleet", "live", "ritase", "ritaseToday", "delayCodes", "quickMessages", "breakdownCategories",
	"messages", "broadcasts", "breakdown", "rules", "orders", "orderRoute", "assignment", "p2h", "fitCheck", "loaders",
}

// seedFleet: fleet F1 (front GF-LZ-01 without an excavator, material OB) with a haul route over E1 then E2 (a right turn at junction N2) and
// no return route; DT-101 is in it.
func (e *env) seedFleet(t *testing.T) {
	t.Helper()
	exec(t, e.pool,
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Front 1', 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326)))`,
		`INSERT INTO material (code, name, kind, unit) VALUES ('OB', 'Overburden', 'waste', 'BCM') ON CONFLICT (code) DO NOTHING`,
		`INSERT INTO road_node (id, kind, name, geom) VALUES
		   ('N1', 'junction', 'N1', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326)),
		   ('N2', 'junction', 'N2', ST_SetSRID(ST_MakePoint(116.85, -0.61), 4326)),
		   ('N3', 'dump_point', 'Dump 1', ST_SetSRID(ST_MakePoint(116.86, -0.61), 4326)),
		   ('N4', 'junction', 'N4', ST_SetSRID(ST_MakePoint(116.84, -0.61), 4326))`,
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, geom) VALUES
		   ('E1', 'HR-01', 'Hauling', 'N1', 'N2', 'haul', 1105.7, 40, ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61)', 4326)),
		   ('E2', 'HR-02', 'Dump road', 'N2', 'N3', 'haul', 1113.2, 30, ST_GeomFromText('LINESTRING(116.85 -0.61, 116.86 -0.61)', 4326)),
		   ('E3', 'HR-03', 'West', 'N2', 'N4', 'haul', 1113.2, 30, ST_GeomFromText('LINESTRING(116.85 -0.61, 116.84 -0.61)', 4326))`,
		`INSERT INTO route (id, name, kind, from_node, to_node, edges, geom) VALUES ('R-HAUL', 'Haul F1', 'haul', 'N1', 'N3',
		   '[{"edge":"E1","dir":"forward"},{"edge":"E2","dir":"forward"}]',
		   ST_GeomFromText('LINESTRING(116.85 -0.62, 116.85 -0.61, 116.86 -0.61)', 4326))`,
		`INSERT INTO fleet (id, name, load_geofence_id, material_code, haul_route_id, calibration)
		   VALUES ('F1', 'Fleet 1', 'GF-LZ-01', 'OB', 'R-HAUL', '{"ritase_per_truck_per_shift": 6}')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', '2026-11-07T00:00:00Z')`,
	)
}

// state logs Budi in on DT-101 and returns the data of GET /api/tablet/state.
func (e *env) state(t *testing.T) (h http.Handler, cookie map[string]string, data *jsjson.Object[json.RawMessage]) {
	t.Helper()
	h = e.server()
	cookie = map[string]string{"Cookie": auth.CookieTablet + "=" + cookieToken(t,
		do(t, h, call{method: http.MethodPost, path: "/api/tablet/login", body: loginBudi}))}
	return h, cookie, e.getState(t, h, cookie)
}

func (e *env) getState(t *testing.T, h http.Handler, cookie map[string]string) *jsjson.Object[json.RawMessage] {
	t.Helper()
	rec := do(t, h, call{method: http.MethodGet, path: "/api/tablet/state", header: cookie})
	if rec.Code != http.StatusOK {
		t.Fatalf("state %d %s", rec.Code, body(rec))
	}
	var out struct {
		Data jsjson.Object[json.RawMessage] `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return &out.Data
}

func stField(t *testing.T, o *jsjson.Object[json.RawMessage], key string) json.RawMessage {
	t.Helper()
	v, ok := o.Get(key)
	if !ok {
		t.Fatalf("no %q in %v", key, o.Keys())
	}
	return v
}

// object decodes a JSON object keeping its key order.
func stObject(t *testing.T, raw json.RawMessage) *jsjson.Object[json.RawMessage] {
	t.Helper()
	var o jsjson.Object[json.RawMessage]
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return &o
}

func stKeys(t *testing.T, raw json.RawMessage, want ...string) {
	t.Helper()
	if got := stObject(t, raw).Keys(); !slices.Equal(got, want) {
		t.Errorf("keys of %s\n got  %q\n want %q", raw, got, want)
	}
}

func stEqual(t *testing.T, what string, got json.RawMessage, want string) {
	t.Helper()
	if string(got) != want {
		t.Errorf("%s\n got  %s\n want %s", what, got, want)
	}
}

func TestStateShapeAndOrder(t *testing.T) {
	e := newEnv(t, noon)
	e.seedFleet(t)
	ctx := context.WithoutCancel(t.Context())
	live := `{"id":"DT-101","st":"standby","spd":0,"hm":1234.5,"loc":"Pit 1"}`
	e.rdb.Set(ctx, realtime.KeyLiveUnit(dt101), live, 0)
	t.Cleanup(func() { e.rdb.Del(ctx, realtime.KeyLiveUnit(dt101)) })
	_, _, d := e.state(t)
	if got := d.Keys(); !slices.Equal(got, stateKeys) {
		t.Fatalf("state keys\n got  %q\n want %q", got, stateKeys)
	}
	stEqual(t, "now", stField(t, d, "now"), `"`+noon+`"`)
	stEqual(t, "shift", stField(t, d, "shift"),
		`{"code":"DS","name":"Shift Siang","date":"2026-11-07","theme":"light","endsAt":"2026-11-07T10:00:00.000Z","timeZone":"Asia/Makassar","tzLabel":"WITA"}`)
	stEqual(t, "session", stField(t, d, "session"),
		`{"id":1,"loginAt":"`+noon+`","hmStart":null,"unitKind":"hauler","workStarted":false}`)
	stEqual(t, "unit", stField(t, d, "unit"),
		`{"id":"DT-101","cls":"dump_truck","brand":"Hino","model":"FM 260","icon":"dt","payload":null,"fleetId":"F1"}`)
	stEqual(t, "operator", stField(t, d, "operator"),
		`{"id":"OPR-1001","name":"Budi","employeeNo":"K-1001","crew":"A","photoUpdatedAt":null}`)

	fleet := stObject(t, stField(t, d, "fleet"))
	if got, want := fleet.Keys(), []string{
		"id", "name", "loaderUnitId", "materialCode", "materialUnit", "loadName", "dumpName",
		"haul", "ret", "calibration", "haulSteps", "retSteps",
	}; !slices.Equal(got, want) {
		t.Errorf("fleet keys %q", got)
	}
	stEqual(t, "fleet.ret", stField(t, fleet, "ret"), `null`)
	stEqual(t, "fleet.calibration", stField(t, fleet, "calibration"), `{"ritase_per_truck_per_shift":6}`)
	stEqual(t, "fleet.retSteps", stField(t, fleet, "retSteps"), `[]`)
	var steps []struct {
		Kind, Road, From string
	}
	if err := json.Unmarshal(stField(t, fleet, "haulSteps"), &steps); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(steps, []struct{ Kind, Road, From string }{{"right", "HR-02", "HR-01"}, {"arrive", "HR-02", "HR-02"}}) {
		t.Errorf("haulSteps %s", stField(t, fleet, "haulSteps"))
	}
	var step0 *jsjson.Object[json.RawMessage]
	var arr []json.RawMessage
	_ = json.Unmarshal(stField(t, fleet, "haulSteps"), &arr)
	step0 = stObject(t, arr[0])
	if got := step0.Keys(); !slices.Equal(got, []string{"atM", "kind", "road", "from", "lon", "lat"}) {
		t.Errorf("step keys %q", got)
	}

	stEqual(t, "live", stField(t, d, "live"), live)
	var codes []json.RawMessage
	if err := json.Unmarshal(stField(t, d, "delayCodes"), &codes); err != nil || len(codes) == 0 {
		t.Fatalf("delayCodes %s", stField(t, d, "delayCodes"))
	}
	stKeys(t, codes[0], "code", "category", "name", "pinned", "uses")
	var cats []json.RawMessage
	if err := json.Unmarshal(stField(t, d, "breakdownCategories"), &cats); err != nil || len(cats) == 0 {
		t.Fatalf("breakdownCategories %s", stField(t, d, "breakdownCategories"))
	}
	stKeys(t, cats[0], "code", "name", "icon")
	if q := stField(t, d, "quickMessages"); q[0] != '[' {
		t.Errorf("quickMessages %s", q)
	}
	stEqual(t, "messages", stField(t, d, "messages"), `[]`)
	stEqual(t, "broadcasts", stField(t, d, "broadcasts"), `[]`)
	stEqual(t, "breakdown", stField(t, d, "breakdown"), `null`)
	stEqual(t, "rules", stField(t, d, "rules"), `{"chatBlockOverKmh":999}`)
	stEqual(t, "orders", stField(t, d, "orders"), `[]`)
	stEqual(t, "orderRoute", stField(t, d, "orderRoute"), `null`)
	if a := stObject(t, stField(t, d, "assignment")); len(a.Keys()) == 0 || a.Keys()[0] != "kind" {
		t.Errorf("assignment %s", stField(t, d, "assignment"))
	}
	stKeys(t, stField(t, d, "p2h"), "done", "lastHm", "prevHm", "template")
	stEqual(t, "ritase", stField(t, d, "ritase"), `0`)
	stEqual(t, "ritaseToday", stField(t, d, "ritaseToday"),
		`{"operatorDay":0,"operatorShift":0,"unitDay":0,"shiftDate":"2026-11-07","shiftCode":"DS","resetAt":"2026-11-07T10:00:00.000Z"}`)
	stEqual(t, "fitCheck", stField(t, d, "fitCheck"), `{"done":false}`)
	stEqual(t, "loaders", stField(t, d, "loaders"), `{"F1":"Fleet 1"}`)
}

// TestStateDumpOverride: a truck with its own dump area (fleet_assignment.dump_geofence_id) gets the shortest road path
// from the haul start to that area and back, with guidance and the area's name; without a path both ways the fleet stays.
func TestStateDumpOverride(t *testing.T) {
	e := newEnv(t, noon)
	e.seedFleet(t)
	const geom = `ST_Multi(ST_GeomFromText('POLYGON((116.84 -0.61, 116.841 -0.61, 116.841 -0.611, 116.84 -0.611, 116.84 -0.61))', 4326))`
	exec(t, e.pool,
		`INSERT INTO road_node (id, kind, name, geom) VALUES ('N5', 'dump_point', 'Alone', ST_SetSRID(ST_MakePoint(116.9, -0.7), 4326)),
		   ('N6', 'dump_point', 'One way', ST_SetSRID(ST_MakePoint(116.85, -0.60), 4326))`,
		// E4 is one-way N2 -> N6: a haul path to N6 exists, no return path
		`INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, two_way, geom) VALUES
		   ('E4', 'HR-04', 'North', 'N2', 'N6', 'haul', 1105.7, 30, false, ST_GeomFromText('LINESTRING(116.85 -0.61, 116.85 -0.60)', 4326))`,
		`INSERT INTO geofence (id, name, type, node_id, geom) VALUES ('GF-DZ-W', 'Dumping West', 'dumping', 'N4', `+geom+`),
		   ('GF-DZ-X', 'Dumping Alone', 'dumping', 'N5', `+geom+`), ('GF-DZ-O', 'Dumping One way', 'dumping', 'N6', `+geom+`)`,
		`UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-X' WHERE unit_id = 'DT-101'`,
	)
	h, cookie, d := e.state(t)
	fleet := stObject(t, stField(t, d, "fleet"))
	stEqual(t, "fallback dumpName", stField(t, fleet, "dumpName"), `null`)
	stEqual(t, "fallback haul", stField(t, fleet, "haul"),
		`{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61],[116.86,-0.61]]}`)
	stEqual(t, "fallback ret", stField(t, fleet, "ret"), `null`)
	stEqual(t, "fallback retSteps", stField(t, fleet, "retSteps"), `[]`)
	fallback := stField(t, d, "fleet")

	// one way: haul path found, return path missing -> the fleet stays as well (old `if (haul && ret)`)
	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-O' WHERE unit_id = 'DT-101'`)
	stEqual(t, "one-way fleet", stField(t, e.getState(t, h, cookie), "fleet"), string(fallback))

	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-DZ-W' WHERE unit_id = 'DT-101'`)
	fleet = stObject(t, stField(t, e.getState(t, h, cookie), "fleet"))
	if got, want := fleet.Keys(), []string{
		"id", "name", "loaderUnitId", "materialCode", "materialUnit", "loadName", "dumpName",
		"haul", "ret", "calibration", "haulSteps", "retSteps",
	}; !slices.Equal(got, want) {
		t.Errorf("fleet keys %q", got)
	}
	stEqual(t, "dumpName", stField(t, fleet, "dumpName"), `"Dumping West"`)
	stEqual(t, "haul", stField(t, fleet, "haul"),
		`{"type":"LineString","coordinates":[[116.85,-0.62],[116.85,-0.61],[116.84,-0.61]]}`)
	stEqual(t, "ret", stField(t, fleet, "ret"),
		`{"type":"LineString","coordinates":[[116.84,-0.61],[116.85,-0.61],[116.85,-0.62]]}`)
	roads := func(key string) []string {
		var steps []struct{ Kind, Road string }
		if err := json.Unmarshal(stField(t, fleet, key), &steps); err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(steps))
		for i, s := range steps {
			out[i] = s.Kind + " " + s.Road
		}
		return out
	}
	if got := roads("haulSteps"); !slices.Equal(got, []string{"left HR-03", "arrive HR-03"}) {
		t.Errorf("haulSteps %q", got)
	}
	if got := roads("retSteps"); !slices.Equal(got, []string{"right HR-01", "arrive HR-01"}) {
		t.Errorf("retSteps %q", got)
	}
}

// Before the P2H the template of the unit's class goes along (items in sort order) and lastHm is the live HM, prevHm null; after it the template is null.
func TestStateBeforeP2HSendsTemplate(t *testing.T) {
	e := newEnv(t, noon)
	ctx := context.WithoutCancel(t.Context())
	e.rdb.Set(ctx, realtime.KeyLiveUnit(dt101), `{"id":"DT-101","st":"standby","spd":0,"hm":1234.5}`, 0)
	t.Cleanup(func() { e.rdb.Del(ctx, realtime.KeyLiveUnit(dt101)) })
	exec(t, e.pool,
		`INSERT INTO p2h_template (id, doc_no, revision, title, unit_classes, notes, danger_codes, sort) VALUES
		   ('T-DT', 'FR-1', '003', 'P2H DT', '{dump_truck}', '["Kode AA: stop"]', '{"AA": {"action": "stop"}}', 1),
		   ('T-LATER', NULL, NULL, 'Later', '{dump_truck}', '[]', '{}', 2),
		   ('T-EX', NULL, NULL, 'P2H EX', '{excavator}', '[]', '{}', 0)`,
		`INSERT INTO p2h_item (template_id, item_key, section_code, section_title, sort, label, pic, danger_code) VALUES
		   ('T-DT', 'b', 'A', 'Mesin', 2, 'Oli', NULL, 'A'), ('T-DT', 'a', 'A', 'Mesin', 1, 'Rem', 'Operator', 'AA')`,
	)
	h, cookie, d := e.state(t)
	stEqual(t, "p2h", stField(t, d, "p2h"), `{"done":false,"lastHm":1234.5,"prevHm":null,"template":{"id":"T-DT","docNo":"FR-1",`+
		`"revision":"003","title":"P2H DT","unitClasses":["dump_truck"],"notes":["Kode AA: stop"],"dangerCodes":{"AA":{"action":"stop"}},`+
		`"items":[{"key":"a","pic":"Operator","sort":1,"label":"Rem","dangerCode":"AA","sectionCode":"A","sectionTitle":"Mesin"},`+
		`{"key":"b","pic":null,"sort":2,"label":"Oli","dangerCode":"A","sectionCode":"A","sectionTitle":"Mesin"}]}}`)
	exec(t, e.pool, `UPDATE operator_session SET p2h = '{}', hm_login = 1240 WHERE id = 1`)
	d = e.getState(t, h, cookie)
	stEqual(t, "p2h after", stField(t, d, "p2h"), `{"done":true,"lastHm":1234.5,"prevHm":null,"template":null}`)
	stEqual(t, "session after", stField(t, d, "session"),
		`{"id":1,"loginAt":"`+noon+`","hmStart":1240,"unitKind":"hauler","workStarted":false}`)
}

// lastHm is `systemHm(p2hState.prevHm, u?.hm)`: the larger of the unit's HM from its other tablet sessions and the live
// HM, to 0.1; prevHm is the recorded one alone.
func TestStateLastHmIsLargest(t *testing.T) {
	e := newEnv(t, noon)
	ctx := context.WithoutCancel(t.Context())
	e.rdb.Set(ctx, realtime.KeyLiveUnit(dt101), `{"id":"DT-101","st":"standby","spd":0,"hm":1234.5}`, 0)
	t.Cleanup(func() { e.rdb.Del(ctx, realtime.KeyLiveUnit(dt101)) })
	h, cookie, _ := e.state(t)
	exec(t, e.pool, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at,
		   hm_login, hm_logout, source)
		 VALUES ('DT-101', 'OPR-1001', '2026-11-06', 'NS', '2026-11-06T10:00:00Z', '2026-11-06T22:00:00Z', 1200, 1211.5, 'tablet')`)
	stEqual(t, "p2h", stField(t, e.getState(t, h, cookie), "p2h"), `{"done":false,"lastHm":1234.5,"prevHm":1211.5,"template":null}`)
	e.rdb.Set(ctx, realtime.KeyLiveUnit(dt101), `{"id":"DT-101","st":"standby","spd":0,"hm":1199.96}`, 0)
	stEqual(t, "telemetry behind", stField(t, e.getState(t, h, cookie), "p2h"), `{"done":false,"lastHm":1211.5,"prevHm":1211.5,"template":null}`)
}

// ritase counts the trips of the operator (on any unit) in the running shift, ritaseToday also those of the production day;
// live.rit stays the unit's.
func TestStateRitaseOfOperator(t *testing.T) {
	e := newEnv(t, noon)
	e.seedFleet(t)
	h, cookie, _ := e.state(t)
	cycle := func(unit, operator, date, code, dumpAt, status string) {
		t.Helper()
		if _, err := e.pool.Exec(t.Context(), `INSERT INTO cycle (unit_id, operator_id, material_code, shift_date, shift_code, load_end_at, dump_end_at,
			payload, payload_source, status) VALUES ($1, $2, 'OB', $3, $4, $5::timestamptz - interval '10 minutes', $5::timestamptz, 40, 'nominal', $6)`,
			unit, operator, date, code, dumpAt, status); err != nil {
			t.Fatal(err)
		}
	}
	cycle("DT-101", "OPR-1001", "2026-11-07", "DS", "2026-11-07T01:00:00Z", "valid")
	cycle("DT-102", "OPR-1001", "2026-11-07", "DS", "2026-11-07T02:00:00Z", "valid")   // another unit counts
	cycle("DT-101", "OPR-1001", "2026-11-07", "DS", "2026-11-07T03:00:00Z", "suspect") // not valid
	cycle("DT-101", "OPR-1002", "2026-11-07", "DS", "2026-11-07T03:10:00Z", "valid")   // another operator
	cycle("DT-101", "OPR-1001", "2026-11-06", "NS", "2026-11-06T15:00:00Z", "valid")   // the day before
	d := e.getState(t, h, cookie)
	stEqual(t, "ritase", stField(t, d, "ritase"), `2`)
	stEqual(t, "ritaseToday", stField(t, d, "ritaseToday"),
		`{"operatorDay":2,"operatorShift":2,"unitDay":2,"shiftDate":"2026-11-07","shiftCode":"DS","resetAt":"2026-11-07T10:00:00.000Z"}`)
	// one login that goes on into the night shift moves along: the shift count starts again, the day goes on
	e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", "2026-11-07T10:01:00.000Z")
	cycle("DT-101", "OPR-1001", "2026-11-07", "NS", "2026-11-07T10:00:30Z", "manual")
	d = e.getState(t, h, cookie)
	stEqual(t, "ritase at night", stField(t, d, "ritase"), `1`)
	stEqual(t, "ritaseToday at night", stField(t, d, "ritaseToday"),
		`{"operatorDay":3,"operatorShift":1,"unitDay":3,"shiftDate":"2026-11-07","shiftCode":"NS","resetAt":"2026-11-07T22:00:00.000Z"}`)
}

// broadcasts: the last 5 of broadcast:all plus the fleet's, sorted by createdAt (stable: all before fleet on a tie),
// the last 5 kept.
func TestStateBroadcastsLastFive(t *testing.T) {
	e := newEnv(t, noon)
	e.seedFleet(t)
	exec(t, e.pool,
		`INSERT INTO conversation (id, kind, fleet_id, title) VALUES ('broadcast:all', 'broadcast', NULL, 'Semua'),
		   ('broadcast:F1', 'broadcast', 'F1', 'F1'), ('broadcast:F2x', 'broadcast', NULL, 'lain')
		   ON CONFLICT (id) DO NOTHING`,
		`INSERT INTO message (conversation_id, sender_kind, body, created_at) VALUES
		   ('broadcast:all', 'dispatcher', 'a1', '2026-11-07T01:00:00Z'),
		   ('broadcast:all', 'dispatcher', 'a2', '2026-11-07T01:10:00Z'),
		   ('broadcast:all', 'dispatcher', 'a3', '2026-11-07T01:30:00Z'),
		   ('broadcast:all', 'dispatcher', 'a4', '2026-11-07T01:50:00Z'),
		   ('broadcast:F1', 'dispatcher', 'f1', '2026-11-07T01:05:00Z'),
		   ('broadcast:F1', 'dispatcher', 'f2', '2026-11-07T01:30:00Z'),
		   ('broadcast:F1', 'dispatcher', 'f3', '2026-11-07T01:40:00Z'),
		   ('broadcast:F2x', 'dispatcher', 'x', '2026-11-07T02:00:00Z')`,
	)
	_, _, d := e.state(t)
	var got []struct{ Body, CreatedAt string }
	if err := json.Unmarshal(stField(t, d, "broadcasts"), &got); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, m := range got {
		bodies = append(bodies, m.Body)
	}
	if want := []string{"a2", "a3", "f2", "f3", "a4"}; !slices.Equal(bodies, want) {
		t.Errorf("broadcasts %q, want %q", bodies, want)
	}
}

func TestStateNeedsTablet(t *testing.T) {
	e := newEnv(t, noon)
	rec := do(t, e.server(), call{method: http.MethodGet, path: "/api/tablet/state"})
	check(t, rec, http.StatusUnauthorized,
		`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`)
}

func TestStateTypesEncodeLikeJS(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[StateDTO]())
}
