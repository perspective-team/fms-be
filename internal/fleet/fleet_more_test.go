package fleet

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

func TestNoRoute422(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO road_node (id, kind, name, geom) VALUES ('ZZ01', 'dump_point', 'Pulau', ST_SetSRID(ST_MakePoint(116.81, -0.649), 4326))`)
	e.exec(t, `INSERT INTO geofence (id, name, type, material_code, node_id, geom)
		VALUES ('GF-DZ-ZZ', 'Pulau', 'dumping', 'COAL', 'ZZ01',
		        ST_Multi(ST_Buffer(ST_SetSRID(ST_MakePoint(116.81, -0.649), 4326)::geography, 40)::geometry))`)
	fleets, routes := e.count(t, `SELECT count(*)::int FROM fleet`), e.count(t, `SELECT count(*)::int FROM route`)
	in := newDraft()
	in.DumpGeofenceID = "GF-DZ-ZZ"
	_, err := e.svc.Create(t.Context(), in, dispatcher)
	ae := appErr(t, err, apperr.CodeNoRoute)
	ensure(t, ae.GetStatus() == 422 && ae.Message == "Titik buang tidak tersambung ke titik muat lewat jalan. Pilih titik buang lain atau perluas areanya.", "%d %q", ae.GetStatus(), ae.Message)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet`) == fleets && e.count(t, `SELECT count(*)::int FROM route`) == routes, "a refused fleet left rows behind")
}

func (e *env) deleteRefused(t *testing.T, id, msg string) {
	t.Helper()
	_, err := e.svc.Delete(t.Context(), id, dispatcher)
	ae := appErr(t, err, apperr.CodeFleetInUse)
	ensure(t, ae.GetStatus() == 409 && ae.Message == msg, "%s: %d %q", id, ae.GetStatus(), ae.Message)
}

func TestDeleteInUse(t *testing.T) {
	e := newEnv(t)
	e.deleteRefused(t, "F1", "Fleet EX-01 masih aktif. Nonaktifkan dulu sebelum menghapus.")
	e.deleteRefused(t, "F5", "Fleet EX-05 fleet bawaan site, tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai.")
	in := newDraft()
	in.TruckIDs, in.IsActive = []string{}, false
	res, err := e.svc.Create(t.Context(), in, dispatcher)
	mustOK(t, err)
	e.exec(t, `INSERT INTO fleet_assignment (unit_id, fleet_id, started_at, ended_at, reason) VALUES ('DT-305', 'F6', now() - interval '2 hours', now() - interval '1 hour', 'uji')`)
	e.deleteRefused(t, res.ID, "Fleet Uji sudah punya riwayat ritase, perintah, atau penugasan. Nonaktifkan saja.")
	e.exec(t, `DELETE FROM fleet_assignment WHERE fleet_id = 'F6'`)
	e.rec.Reset()
	_, err = e.svc.Delete(t.Context(), res.ID, dispatcher)
	mustOK(t, err)
	n := e.count(t, `SELECT (SELECT count(*) FROM fleet WHERE id = 'F6') + (SELECT count(*) FROM route WHERE fleet_id = 'F6')
		+ (SELECT count(*) FROM conversation WHERE id = 'broadcast:F6')`)
	ensure(t, n == 0, "rows of the deleted fleet left: %d", n)
	ensure(t, e.count(t, `SELECT count(*)::int FROM audit_log WHERE action = 'fleet_delete' AND entity_id = 'F6'`) == 1, "no delete audit row")
	e.lines(t, createdLines("F6", "EX-05", false)...)
}

func checkLoaders(t *testing.T, s FleetSettingDTO) {
	t.Helper()
	for _, l := range s.Loaders {
		switch l.UnitID {
		case "EX-02":
			ensure(t, l.UsedBy != nil && l.UsedBy.ID == "F2", "EX-02 usedBy %+v", l.UsedBy)
		case "EX-05":
			ensure(t, l.LoadArea != nil && l.LoadArea.NodeID != nil && *l.LoadArea.NodeID == "LP05" && l.UsedBy == nil, "EX-05 %+v %+v", l.LoadArea, l.UsedBy)
		}
	}
}

func checkTrucks(t *testing.T, s FleetSettingDTO) {
	t.Helper()
	for _, tr := range s.Trucks {
		if tr.UnitID != "DT-305" {
			continue
		}
		b, _ := jsjson.Marshal(tr.Payloads)
		ensure(t, string(b) == `{"COAL":30}` && tr.Status != nil && *tr.Status == "standby" && tr.FleetID == nil && tr.FleetName == nil, "DT-305 %s %v", b, tr)
	}
}

// The editor data: the card of every fleet, the loaders with their areas, the trucks with payloads.
func TestSettingData(t *testing.T) {
	e := newEnv(t)
	s, err := e.svc.Setting(t.Context())
	mustOK(t, err)
	ensure(t, s.Fleets[0].IsActive, "active fleets come first")
	byID := map[string]FleetCardDTO{}
	for _, f := range s.Fleets {
		byID[f.ID] = f
	}
	f5, f2 := byID["F5"], byID["F2"]
	ensure(t, f5.DeleteBlock != nil && *f5.DeleteBlock == "seed" && f5.Seed && len(f2.TruckIDs) == 9, "F5 %+v, F2 trucks %v", f5.DeleteBlock, f2.TruckIDs)
	ensure(t, f2.MfPlan > 0 && f5.MfPlan == 0, "mfPlan F2 %v F5 %v", f2.MfPlan, f5.MfPlan)
	checkLoaders(t, s)
	checkTrucks(t, s)
	ensure(t, slices.ContainsFunc(s.Dumps, func(d FleetDumpDTO) bool { return d.ID == "GF-DZ-ROM" }) && len(s.Materials) > 0, "dumps or materials missing")
	// key order of a card: the TS object literal; the calibration is the jsonb as stored, compacted
	b, err := jsjson.Marshal(f2)
	mustOK(t, err)
	ensure(t, strings.HasPrefix(string(b), `{"id":"F2","name":"Fleet EX-02","isActive":true,"loaderUnitId":"EX-02","loaderModel":"`) &&
		!strings.Contains(string(b), `": `) && strings.Contains(string(b), `,"calibration":{"`), "card %s", b)
	plain, err := e.svc.Plain(t.Context())
	ensure(t, err == nil && len(plain) == 5 && plain[0].ID == "F1" && plain[4].ID == "F5" && plain[0].DumpName != nil, "plain list %v %+v", err, plain)
}

// breakdown inserts an open breakdown of the unit and returns its id.
func (e *env) breakdown(t *testing.T, unit string) int64 {
	t.Helper()
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO breakdown (unit_id, category_code, source, reported_at)
		VALUES ($1, (SELECT code FROM breakdown_category ORDER BY code LIMIT 1), 'dispatcher', now()) RETURNING id`, unit).Scan(&id)
	mustOK(t, err)
	return id
}

func (e *env) loaderOf(t *testing.T, geofence string) string {
	t.Helper()
	return e.text(t, `SELECT coalesce(loader_unit_id, '-') FROM geofence WHERE id = $1`, geofence)
}

func (e *env) fleetLoader(t *testing.T, fleet string) string {
	t.Helper()
	return e.text(t, `SELECT loader_unit_id FROM fleet WHERE id = $1`, fleet)
}

func geofenceSite(id string) string {
	return `PUBLISH ui:events {"type":"site_changed","data":{"kind":"geofence","id":"` + id + `"}}`
}

// replaceLines are the publishes of F2 after a free excavator took it over.
func replaceLines() []string {
	site := `{"type":"site_changed","data":{"kind":"fleets","id":"F2"}}`
	return []string{
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"fleet_changed","fleetId":"F2","active":true}`,
		`PUBLISH cmd:sim {"cmd":"fleets_changed"}`,
		"PUBLISH ui:events " + site, "PUBLISH ui:events " + site, "PUBLISH ui:unit:EX-02 " + site,
		"PUBLISH ui:events " + site, "PUBLISH ui:unit:EX-05 " + site,
		geofenceSite("GF-LZ-02"), geofenceSite("GF-LZ-05"),
	}
}

// checkReplaced checks the database after EX-05 replaced EX-02 in F2 and returns the replacement id and its saved values.
func (e *env) checkReplaced(t *testing.T, bd int64, origCal string) (int64, []string, string) {
	t.Helper()
	ensure(t, e.fleetLoader(t, "F2") == "EX-05" && e.loaderOf(t, "GF-LZ-02") == "EX-05" && e.loaderOf(t, "GF-LZ-05") == "-", "loader, loading area of the fleet or freed area wrong")
	newCal := e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`)
	ensure(t, newCal != origCal && strings.Contains(newCal, "Alat muat pengganti (Cari pengganti)"), "calibration %s", newCal)
	var id int64
	var freed []string
	var prev string
	err := e.pool.QueryRow(t.Context(), `SELECT id, freed_area_ids, prev_calibration::text FROM loader_replacement WHERE breakdown_id = $1 AND returned_at IS NULL`, bd).Scan(&id, &freed, &prev)
	mustOK(t, err)
	ensure(t, slices.Equal(freed, []string{"GF-LZ-05"}) && prev == origCal, "replacement row: freed %v, prev %s", freed, prev)
	return id, freed, prev
}

// A free excavator takes over F2 and gives it back: loader, loading area and calibration go there and back.
func TestReplaceAndReturnLoader(t *testing.T) {
	e := newEnv(t)
	origCal := e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`)
	bd := e.breakdown(t, "EX-02")
	e.rec.Reset()
	p := ReplaceParams{FleetID: "F2", BrokenUnitID: "EX-02", ReplacementUnitID: "EX-05", BreakdownID: bd, Actor: dispatcher}
	res, err := e.svc.ReplaceFleetLoader(t.Context(), p)
	mustOK(t, err)
	ensure(t, res.ID == "F2" && len(res.Orders) == 0 && len(res.Skipped) == 0, "result %+v", res)
	repID, freed, prev := e.checkReplaced(t, bd, origCal)
	e.lines(t, replaceLines()...)
	// the same breakdown cannot be replaced twice
	_, err = e.svc.ReplaceFleetLoader(t.Context(), p)
	ae := appErr(t, err, apperr.CodeReplaceAlready)
	ensure(t, ae.GetStatus() == 409 && ae.Message == "Alat muat Fleet EX-02 sudah diganti atau fleet berubah. Muat ulang panel.", "%d %q", ae.GetStatus(), ae.Message)

	e.rec.Reset()
	r := ReturnParams{ReplacementID: repID, FleetID: "F2", BrokenUnitID: "EX-02", ReplacementUnitID: "EX-05", FreedAreaIDs: freed, PrevCalibration: json.RawMessage(prev), Actor: dispatcher}
	_, err = e.svc.ReturnFleetLoader(t.Context(), r)
	mustOK(t, err)
	ensure(t, e.fleetLoader(t, "F2") == "EX-02" && e.loaderOf(t, "GF-LZ-02") == "EX-02" && e.loaderOf(t, "GF-LZ-05") == "EX-05", "loader and areas did not go back")
	ensure(t, e.text(t, `SELECT calibration::text FROM fleet WHERE id = 'F2'`) == origCal, "calibration did not go back")
	ensure(t, e.count(t, `SELECT count(*)::int FROM loader_replacement WHERE id = $1 AND returned_at IS NOT NULL AND returned_by = 'dispatcher'`, repID) == 1, "replacement not closed")
	ensure(t, e.count(t, `SELECT count(*)::int FROM audit_log WHERE entity_id = 'F2' AND action IN ('fleet_loader_replace', 'fleet_loader_return')`) == 2, "audit rows missing")
	// a second return: the loader of the fleet is not the replacement any more
	_, err = e.svc.ReturnFleetLoader(t.Context(), r)
	ae = appErr(t, err, apperr.CodeReplaceReturnChanged)
	ensure(t, ae.GetStatus() == 409 && strings.Contains(ae.Message, "sudah diubah lewat Setting fleet"), "%d %q", ae.GetStatus(), ae.Message)
}

// An excavator of another active fleet takes over: the donor fleet is switched off and its trucks lose their fleet.
func TestReplaceLoaderFromDonorFleet(t *testing.T) {
	e := newEnv(t)
	bd := e.breakdown(t, "EX-02")
	e.rec.Reset()
	donor := "F4"
	res, err := e.svc.ReplaceFleetLoader(t.Context(), ReplaceParams{
		FleetID: "F2", BrokenUnitID: "EX-02", ReplacementUnitID: "EX-04", BreakdownID: bd, DonorFleetID: &donor, Actor: dispatcher,
	})
	mustOK(t, err)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet WHERE id = 'F4' AND NOT is_active`) == 1 && e.fleetLoader(t, "F2") == "EX-04", "donor not switched off or loader not taken")
	ensure(t, len(res.Orders) == 4 && len(res.Skipped) == 0, "orders %+v skipped %+v", res.Orders, res.Skipped)
	for _, o := range e.sentOrders(t, "DT-210", "DT-211", "DT-212", "DT-213") {
		ensure(t, o.Kind == "assign_fleet" && o.Fleet == nil, "order %+v", o)
	}
	// the donor is announced first, inactive
	ensure(t, strings.Contains(e.rec.Lines()[0], `"fleetId":"F4","active":false`), "first publish %s", e.rec.Lines()[0])
	ensure(t, e.count(t, `SELECT count(*)::int FROM loader_replacement WHERE donor_fleet_id = 'F4' AND fleet_id = 'F2'`) == 1, "donor not recorded")
}

func TestActiveFleetsAtArea(t *testing.T) {
	e := newEnv(t)
	g, err := e.roads.Get(t.Context())
	mustOK(t, err)
	rom := "ROM"
	got, err := e.svc.ActiveFleetsAtArea(t.Context(), e.pool, g, "GF-DZ-ROM", &rom)
	mustOK(t, err)
	// F3 dumps at ROM and is active with 4 trucks; F5 (inactive) does not count
	want := []AreaFleet{{ID: "F3", Name: "Fleet EX-03", Trucks: 4, Connected: true}}
	ensure(t, slices.Equal(got, want), "got %+v, want %+v", got, want)
	loadNode := "LP03"
	got, _ = e.svc.ActiveFleetsAtArea(t.Context(), e.pool, g, "GF-LZ-03", &loadNode)
	ensure(t, len(got) == 1 && got[0].ID == "F3" && got[0].Connected, "loading area: %+v", got)
	for _, node := range []*string{nil, ptr("NOPE")} {
		got, _ = e.svc.ActiveFleetsAtArea(t.Context(), e.pool, g, "GF-DZ-ROM", node)
		ensure(t, len(got) == 1 && !got[0].Connected, "node %v: %+v", node, got)
	}
	none, err := e.svc.ActiveFleetsAtArea(t.Context(), e.pool, g, "GF-DZ-X", &rom)
	ensure(t, err == nil && none != nil && len(none) == 0, "no fleet: %v %v", none, err)
}

// After a stop point moved, the fleets of the area calculate their routes again and their trucks get a refresh order.
func TestRefreshFleetRoutes(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE geofence SET node_id = 'DP_T1' WHERE id = 'GF-DZ-B1'`)
	e.rec.Reset()
	res := e.svc.RefreshFleetRoutes(t.Context(), []string{"F2", "F9"}, dispatcher)
	ensure(t, slices.Equal(res.Updated, []string{"F2"}) && len(res.Failed) == 1 && res.Failed[0].FleetID == "F9" &&
		res.Failed[0].Reason == "Fleet tidak ditemukan. Muat ulang halaman lalu coba lagi.", "result %+v", res)
	ensure(t, e.text(t, `SELECT to_node FROM route WHERE id = 'R-F2-HAUL'`) == "DP_T1", "haul route did not move")
	ids := make([]string, 9)
	for i := range ids {
		ids[i] = "DT-20" + string(rune('1'+i))
	}
	orders := e.sentOrders(t, ids...)
	ensure(t, len(orders) == 9 && orders[0].Target["refresh"] == true, "orders %+v", orders)
	// nothing moved now: the same call changes no route and orders nothing
	e.exec(t, `DELETE FROM dispatch_order WHERE unit_id = ANY($1)`, ids)
	res = e.svc.RefreshFleetRoutes(t.Context(), []string{"F2"}, dispatcher)
	ensure(t, len(res.Updated) == 1 && len(res.Failed) == 0 && len(e.sentOrders(t, ids...)) == 0, "second refresh %+v", res)
}

func draft(name, loader, material, dump string, trucks []string, active bool) mining.FleetDraft {
	return mining.FleetDraft{Name: name, LoaderUnitID: &loader, MaterialCode: &material, DumpGeofenceID: &dump, TruckIDs: trucks, IsActive: active}
}

func importItem(d mining.FleetDraft, n int) ImportItem {
	return ImportItem{DraftInput: draftInputOf(d), N: n}
}

// The check of the rows: new, a name that exists (skipped), the rules of the editor, trucks of the file used twice.
func TestCheckImport(t *testing.T) {
	e := newEnv(t)
	ic, err := e.svc.ImportContext(t.Context())
	mustOK(t, err)
	l := ic.Lookups()
	ensure(t, slices.Contains(l.Loaders, "EX-05") && len(l.Materials) > 0 && len(l.Dumps) > 0 && len(l.Trucks) > 0, "lookups %+v", l)
	good := draft("Fleet Impor", "EX-05", "COAL", "GF-DZ-ROM", []string{"DT-305", "DT-306"}, true)
	rows, err := e.svc.CheckImport(t.Context(), ic, []ImportRowIn{
		{N: 2, Draft: good},
		{N: 3, Draft: draft("fleet ex-01", "EX-01", "OB", "GF-DZ-T1", []string{}, true)},
		{N: 4, Draft: draft("Fleet Bentrok", "EX-02", "OB", "GF-DZ-B1", []string{}, true)},
		{N: 5, Draft: draft("Fleet Kembar", "EX-05", "COAL", "GF-DZ-ROM", []string{"DT-305"}, false)},
		{N: 6, Draft: good, Errors: []string{"Kolom Truk tidak dikenal."}},
	})
	mustOK(t, err)
	status := make([]string, len(rows))
	for i, r := range rows {
		status[i] = r.Status
	}
	// row 6 has the name of row 2, which is only context (not in the database), and an error of the parser
	ensure(t, slices.Equal(status, []string{"new", "skip", "error", "error", "error"}), "status %v", status)
	ensure(t, len(rows[2].Errors) == 1 && strings.Contains(rows[2].Errors[0], "EX-02"), "row 4 errors %v", rows[2].Errors)
	ensure(t, slices.ContainsFunc(rows[3].Errors, func(s string) bool { return strings.Contains(s, "DT-305 sudah dipakai baris 2.") }), "row 5 errors %v", rows[3].Errors)
	ensure(t, len(rows[4].Errors) == 1 && rows[4].Errors[0] == "Kolom Truk tidak dikenal.", "row 6 errors %v", rows[4].Errors)
}

// The Excel import: one bad row refuses all, the good rows are saved in one transaction, and sending the same rows again
// makes no twin.
func TestCreateMany(t *testing.T) {
	e := newEnv(t)
	good := draft("Fleet Impor", "EX-05", "COAL", "GF-DZ-ROM", []string{"DT-305", "DT-306"}, true)
	bad := draft("Fleet Bentrok", "EX-02", "OB", "GF-DZ-B1", []string{}, true)
	before := e.count(t, `SELECT count(*)::int FROM fleet`)
	_, err := e.svc.CreateMany(t.Context(), []ImportItem{importItem(good, 2), importItem(bad, 4)}, dispatcher)
	ae := appErr(t, err, apperr.CodeFleetImportInvalid)
	ensure(t, ae.GetStatus() == 400 && strings.HasPrefix(ae.Message, "Baris 4 tidak valid: ") && strings.HasSuffix(ae.Message, " Pratinjau ulang lalu import."), "%d %q", ae.GetStatus(), ae.Message)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet`) == before, "a refused import wrote a fleet")
	res, err := e.svc.CreateMany(t.Context(), []ImportItem{importItem(good, 2)}, dispatcher)
	mustOK(t, err)
	ensure(t, len(res.Created) == 1 && res.Created[0] == ImportCreated{ID: "F6", Name: "Fleet Impor"} && len(res.Orders) == 2 && len(res.Existing) == 0, "result %+v", res)
	ensure(t, e.count(t, `SELECT count(*)::int FROM route WHERE fleet_id = 'F6'`) == 2, "routes of the imported fleet")
	ensure(t, e.text(t, `SELECT data->>'source' FROM audit_log WHERE action = 'fleet_create' AND entity_id = 'F6'`) == "excel", "audit data has no source excel")
	again, err := e.svc.CreateMany(t.Context(), []ImportItem{importItem(good, 2)}, dispatcher)
	ensure(t, err == nil && len(again.Created) == 0 && slices.Equal(again.Existing, []string{"Fleet Impor"}) && len(again.Orders) == 0, "second import %+v %v", again, err)
	ensure(t, e.count(t, `SELECT count(*)::int FROM fleet`) == before+1, "a second import made a twin")
}

// Two rows of one file cannot use the same truck, excavator or name.
func TestCheckImportRowsShareContext(t *testing.T) {
	e := newEnv(t)
	ic, err := e.svc.ImportContext(t.Context())
	mustOK(t, err)
	a := draft("Fleet A", "EX-05", "COAL", "GF-DZ-ROM", []string{"DT-305"}, true)
	b := a
	b.Name = "Fleet B"
	rows, err := e.svc.CheckImport(t.Context(), ic, []ImportRowIn{{N: 2, Draft: a}, {N: 3, Draft: b}})
	mustOK(t, err)
	ensure(t, rows[0].Status == "new" && rows[1].Status == "error", "status %s %s", rows[0].Status, rows[1].Status)
	ensure(t, slices.ContainsFunc(rows[1].Errors, func(s string) bool { return strings.Contains(s, "DT-305 sudah dipakai baris 2.") }), "errors %v", rows[1].Errors)
}
