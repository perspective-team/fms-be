package fleet

// Port of fleets.service.test.ts (the cases that are not about the Excel import) over the bka seed, plus the checks of
// the tasks this module serves: the name and loader unique indexes, the route confirmation, the loader swap, the area
// helpers and the bulk create (Excel import). See also fleet_more_test.go.

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// createdLines are what a saved fleet announces: the worker, the simulator, the screens. A fleet keyed on a front
// has no loader tablet to tell.
func createdLines(id string, active bool) []string {
	site := `{"type":"site_changed","data":{"kind":"fleets","id":"` + id + `"}}`
	a := "false"
	if active {
		a = "true"
	}
	return []string{
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"fleet_changed","fleetId":"` + id + `","active":` + a + `}`,
		`PUBLISH cmd:sim {"cmd":"fleets_changed"}`,
		"PUBLISH ui:events " + site,
	}
}

type route struct{ ID, From, To, Geom string }

func (e *env) routesOf(t *testing.T, fleet string) []route {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT id, from_node, to_node, GeometryType(geom) FROM route WHERE fleet_id = $1 ORDER BY id`, fleet)
	mustOK(t, err)
	defer rows.Close()
	var routes []route
	for rows.Next() {
		var r route
		mustOK(t, rows.Scan(&r.ID, &r.From, &r.To, &r.Geom))
		routes = append(routes, r)
	}
	return routes
}

func TestCreateFleet(t *testing.T) {
	e := newEnv(t)
	res, err := e.svc.Create(t.Context(), newDraft(), dispatcher)
	mustOK(t, err)
	ensure(t, res.ID == "F6" && len(res.Skipped) == 0 && len(res.Orders) == 2, "result %+v", res)
	want := []route{{"R-F6-HAUL", "LP05", "ROM", "LINESTRING"}, {"R-F6-RETURN", "ROM", "LP05", "LINESTRING"}}
	ensure(t, slices.Equal(e.routesOf(t, "F6"), want), "routes %v, want %v", e.routesOf(t, "F6"), want)
	n := e.count(t, `SELECT count(*)::int FROM conversation WHERE id = 'broadcast:F6' AND kind = 'broadcast' AND title = 'Fleet Uji'`)
	ensure(t, n == 1, "broadcast conversation: %d", n)
	n = e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'fleet_create' AND entity = 'fleet' AND entity_id = 'F6' AND actor = 'dispatcher'`)
	ensure(t, n == 1, "audit rows: %d", n)
	cal := e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F6'`)
	ensure(t, strings.Contains(cal, `"truck_model": "FMX440-8x4"`) &&
		strings.Contains(cal, `"note": "Dihitung otomatis dari rute dan batas kecepatan (Setting fleet)."`), "calibration %s", cal)
	got := e.rec.Lines()
	ensure(t, slices.Equal(got[:3], createdLines("F6", true)), "announcements\n got  %q\n want %q", got[:3], createdLines("F6", true))
	orders := e.sentOrders(t, "DT-305", "DT-306")
	ensure(t, len(orders) == 2, "orders %+v", orders)
	for i, u := range []string{"DT-305", "DT-306"} {
		o := orders[i]
		ensure(t, o.Unit == u && o.Kind == "assign_fleet" && o.Fleet != nil && *o.Fleet == "F6", "order %d: %+v", i, o)
	}
}

// One truck whose order cannot be sent is skipped with a reason; the other still gets its order.
func TestCreateFleetSkipsTruckThatFails(t *testing.T) {
	e := newEnv(t)
	e.rdb.AddHook(failSim{substr: `"unitId":"DT-305"`})
	res, err := e.svc.Create(t.Context(), newDraft(), dispatcher)
	mustOK(t, err)
	wantReason := "Perintah ke DT-305 gagal dikirim. Kirim ulang dari papan Dispatch."
	ensure(t, len(res.Skipped) == 1 && res.Skipped[0].UnitID == "DT-305" && res.Skipped[0].Reason == wantReason, "skipped %+v", res.Skipped)
	ensure(t, len(res.Orders) == 1 && res.Orders[0].UnitID == "DT-306", "orders %+v", res.Orders)
}

func TestPreviewFleet(t *testing.T) {
	e := newEnv(t)
	p, err := e.svc.Preview(t.Context(), PreviewInput{
		LoadGeofenceID: "GF-LZ-05", MaterialCode: "COAL", DumpGeofenceID: "GF-DZ-ROM", TruckIDs: []string{"DT-305", "DT-306"},
	})
	mustOK(t, err)
	ensure(t, math.Abs(float64(p.Base.HaulKm)-3.59) <= 0.005, "haulKm %v", p.Base.HaulKm)
	ensure(t, p.TruckModel == "FMX440-8x4" && p.RouteChanged && !p.MixedModels && p.Plan.Trucks == 2 && len(p.Haul.Geometry.Coordinates) >= 2, "preview %+v", p)
	// a new fleet's edges come from the road graph: `edge` before `dir`
	raw, err := p.Haul.Edges.MarshalJSON()
	ensure(t, err == nil && strings.HasPrefix(string(raw), `[{"edge":"`), "edges %s %v", raw, err)
	_, err = e.svc.Preview(t.Context(), PreviewInput{LoadGeofenceID: "GF-LZ-05", MaterialCode: "COAL", DumpGeofenceID: "GF-DZ-ROM", FleetID: ptr("F9")})
	_ = appErr(t, err, apperr.CodeNotFound)
}

func ptr[T any](v T) *T { return &v }

// An existing fleet whose front and dump did not change shows its stored routes: `dir` before `edge`, the key order
// of jsonb, as JSON.parse of the stored text gave it.
func TestPreviewStoredRoute(t *testing.T) {
	e := newEnv(t)
	p, err := e.svc.Preview(t.Context(), PreviewInput{
		LoadGeofenceID: "GF-LZ-02", MaterialCode: "OB", DumpGeofenceID: "GF-DZ-B1", TruckIDs: []string{"DT-201"}, FleetID: ptr("F2"),
	})
	mustOK(t, err)
	raw, _ := p.Haul.Edges.MarshalJSON()
	ensure(t, !p.RouteChanged && strings.HasPrefix(string(raw), `[{"dir":"`) && math.Abs(float64(p.Base.HaulKm)-2.34) < 1e-9,
		"stored preview: changed %v, edges %s, haulKm %v", p.RouteChanged, raw, p.Base.HaulKm)
}

func TestUpdateTrucksOnlyKeepsRoutes(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.Create(t.Context(), newDraft(), dispatcher)
	mustOK(t, err)
	f6 := ptr("F6")
	e.assigned(t, "DT-305", f6)
	e.assigned(t, "DT-306", f6)
	const snapshot = `SELECT f.calibration::text || r.edges::text FROM fleet f JOIN route r ON r.id = f.haul_route_id WHERE f.id = 'F6'`
	before := e.text(t, snapshot)
	e.rec.Reset()
	trucks := []string{"DT-305"}
	_, err = e.svc.Update(t.Context(), "F6", UpdateInput{TruckIDs: &trucks}, dispatcher)
	mustOK(t, err)
	after := e.text(t, snapshot)
	ensure(t, after == before, "calibration or route changed\n before %s\n after  %s", before, after)
	var left, refreshed []sentOrder
	for _, o := range e.sentOrders(t, "DT-305", "DT-306") {
		if o.Unit == "DT-306" {
			left = append(left, o)
		}
		if o.Target["refresh"] == true {
			refreshed = append(refreshed, o)
		}
	}
	ensure(t, len(refreshed) == 0, "trucks that stayed were refreshed: %+v", refreshed)
	ensure(t, len(left) == 1 && left[0].Kind == "assign_fleet" && left[0].Fleet == nil, "order of the truck that left: %+v", left)
}

func (e *env) openTrucks(t *testing.T, fleet string) *[]string {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT unit_id FROM fleet_assignment WHERE fleet_id = $1 AND ended_at IS NULL ORDER BY unit_id`, fleet)
	mustOK(t, err)
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		mustOK(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	return &ids
}

func TestRouteConfirm409(t *testing.T) {
	e := newEnv(t)
	dump := "GF-DZ-T2"
	_, err := e.svc.Update(t.Context(), "F2", UpdateInput{DumpGeofenceID: &dump}, dispatcher)
	ae := appErr(t, err, apperr.CodeFleetRouteConfirm)
	ensure(t, ae.GetStatus() == 409 && strings.Contains(ae.Message, "Fleet EX-02") && strings.Contains(ae.Message, "9 truk"), "%d %q", ae.GetStatus(), ae.Message)
	n := e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'fleet_update'`)
	ensure(t, n == 0, "a refused save wrote %d audit rows", n)
	e.rec.Reset()
	// the zod parse of a body fills the two defaults; here the patch has the fleet's own trucks and active flag
	res, err := e.svc.Update(t.Context(), "F2", UpdateInput{DumpGeofenceID: &dump, ConfirmRouteChange: true, TruckIDs: e.openTrucks(t, "F2"), IsActive: ptr(true)}, dispatcher)
	mustOK(t, err)
	to := e.text(t, `SELECT to_node FROM route WHERE id = 'R-F2-HAUL'`)
	ensure(t, to == "DP_T2", "haul route ends at %s", to)
	ensure(t, e.text(t, `SELECT calibration->>'haul_km' FROM fleet WHERE id = 'F2'`) != "2.34", "haul_km did not change")
	ensure(t, len(res.Orders) == 9, "orders %+v skipped %+v", res.Orders, res.Skipped)
	ids := make([]string, 9)
	for i := range ids {
		ids[i] = "DT-20" + string(rune('1'+i))
	}
	for _, o := range e.sentOrders(t, ids...) {
		ensure(t, o.Target["refresh"] == true && o.Fleet != nil && *o.Fleet == "F2", "order %+v", o)
	}
}

func TestFrontInUseRefused(t *testing.T) {
	e := newEnv(t)
	in := newDraft()
	in.LoadGeofenceID, in.MaterialCode, in.DumpGeofenceID, in.TruckIDs = "GF-LZ-02", "OB", "GF-DZ-B1", []string{}
	_, err := e.svc.Create(t.Context(), in, dispatcher)
	ae := appErr(t, err, apperr.CodeFleetInvalid)
	ensure(t, ae.GetStatus() == 400 && strings.Contains(ae.Message, "Fleet EX-02"), "%d %q", ae.GetStatus(), ae.Message)
	// the English text goes through the same issue text
	_, err = e.svc.Create(i18n.WithLocale(t.Context(), i18n.LocaleEN), in, dispatcher)
	en := appErr(t, err, apperr.CodeFleetInvalid)
	ensure(t, en.Message != ae.Message && strings.Contains(en.Message, "Fleet EX-02"), "english %q", en.Message)
	_, err = e.svc.Create(t.Context(), DraftInput{Name: "Fleet Uji", LoadGeofenceID: "GF-LZ-05", MaterialCode: "COAL", DumpGeofenceID: "GF-DZ-ROM", TruckIDs: []string{}, IsActive: true}, dispatcher)
	mustOK(t, err)
	// F5 uses front GF-LZ-05 too and is switched on now: the dispatch service refuses
	_, err = e.orders.SetFleet(t.Context(), "F5", true, dispatcher, nil)
	_ = appErr(t, err, apperr.CodeFleetFrontInUse)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F5' AND NOT is_active`) == 1, "F5 became active")
}

// raceCreate plans a fleet, lets other() change the database, and then saves it: the save lost a race.
func (e *env) raceCreate(t *testing.T, in DraftInput, other func()) error {
	t.Helper()
	d, err := e.svc.loadEditorData(t.Context(), e.pool)
	mustOK(t, err)
	mustOK(t, validate(t.Context(), in.asDraft(), d, nil))
	c, err := e.svc.planCreate(t.Context(), d, in)
	mustOK(t, err)
	other()
	err = e.begin(t, func(tx pgx.Tx) error {
		_, err := insertCreate(t.Context(), tx, c, dispatcher, time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC), "")
		return err
	})
	return mapUnique(t.Context(), err, in.Name, *d.frontName(&in.LoadGeofenceID))
}

// A fleet that passed the checks but lost a race on the name index answers 409 FLEET_NAME_TAKEN, and writes nothing.
func TestFleetNameTaken(t *testing.T) {
	e := newEnv(t)
	routes := e.count(t, `SELECT count(*)::int FROM route`)
	err := e.raceCreate(t, newDraft(), func() {
		// the other dispatcher saved a fleet with this name (any case, any spaces) after the checks
		e.exec(t, `INSERT INTO fleet (id, name, load_geofence_id, material_code, is_active) VALUES ('F9', ' FLEET uji ', 'GF-LZ-01', 'COAL', false)`)
	})
	ae := appErr(t, err, apperr.CodeFleetNameTaken)
	ensure(t, ae.GetStatus() == 409 && ae.Message == "Nama Fleet Uji sudah dipakai fleet lain. Pakai nama lain.", "%d %q", ae.GetStatus(), ae.Message)
	ensure(t, e.count(t, `SELECT count(*)::int FROM route`) == routes && e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F6'`) == 0, "the refused save left rows behind")
}

// The same race on the front: another fleet became active on it after the checks (index fleet_active_load_area_key).
func TestFleetFrontTakenRace(t *testing.T) {
	e := newEnv(t)
	err := e.raceCreate(t, newDraft(), func() { e.exec(t, `UPDATE fleet SET is_active = true WHERE id = 'F5'`) })
	ae := appErr(t, err, apperr.CodeFleetFrontInUse)
	ensure(t, ae.GetStatus() == 409 && strings.Contains(ae.Message, "EX-05"), "%d %q", ae.GetStatus(), ae.Message)
}
