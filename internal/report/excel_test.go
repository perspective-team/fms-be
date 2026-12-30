package report

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// reportCase is one {type} value of the old controller: its title, file name and the sheets of the Indonesian and the
// English report (the sheet names are tr() texts).
type reportCase struct {
	typ, file, fileEN, title, titleEN string
	sheets, sheetsEN                  []string
}

var reportCases = []reportCase{
	{
		typ: "production", file: "laporan-produksi-harian.xlsx", fileEN: "daily-production-report.xlsx",
		title: "Laporan Produksi Harian", titleEN: "Daily Production Report",
		sheets:   []string{"Ringkasan", "Per fleet Overburden", "Per fleet Coal", "Harian 30 hari"},
		sheetsEN: []string{"Overview", "By fleet Overburden", "By fleet Coal", "Daily, 30 days"},
	},
	{
		typ: "ritase", file: "laporan-ritase-per-unit.xlsx", fileEN: "trips-by-unit-report.xlsx",
		title: "Laporan Ritase per Unit", titleEN: "Trips by Unit Report",
		sheets:   []string{"Ritase per unit", "Perlu dicek"},
		sheetsEN: []string{"Trips by unit", "Needs review"},
	},
	{
		typ: "fuel", file: "laporan-fuel-fuel-ratio.xlsx", fileEN: "fuel-fuel-ratio-report.xlsx",
		title: "Laporan Fuel & Fuel Ratio", titleEN: "Fuel & Fuel Ratio Report",
		sheets:   []string{"Per unit", "Fuel ratio fleet", "Isi ulang"},
		sheetsEN: []string{"By unit", "Fleet fuel ratio", "Refuel"},
	},
	{
		typ: "overspeed", file: "laporan-overspeed.xlsx", fileEN: "overspeed-report.xlsx",
		title: "Laporan Overspeed", titleEN: "Overspeed Report",
		sheets:   []string{"Kejadian overspeed", "Skor operator"},
		sheetsEN: []string{"Overspeed events", "Operator score"},
	},
	{
		typ: "availability", file: "laporan-breakdown-ketersediaan.xlsx", fileEN: "breakdown-availability-report.xlsx",
		title: "Laporan Breakdown & Ketersediaan", titleEN: "Breakdown & Availability Report",
		sheets:   []string{"PA per unit", "Model waktu per kelas", "Kategori breakdown"},
		sheetsEN: []string{"PA by unit", "Time model by class", "Breakdown categories"},
	},
	{
		typ: "timemodel", file: "laporan-jam-kerja-unit.xlsx", fileEN: "unit-working-hours-report.xlsx",
		title: "Laporan Jam Kerja Unit", titleEN: "Unit Working Hours Report",
		sheets:   []string{"PA per unit", "Model waktu per kelas"},
		sheetsEN: []string{"PA by unit", "Time model by class"},
	},
	{
		typ: "p2h", file: "laporan-p2h-kesiapan-kerja.xlsx", fileEN: "pre-start-check-fitness-report.xlsx",
		title: "Laporan P2H & Kesiapan Kerja", titleEN: "Pre-start Check & Fitness Report",
		sheets:   []string{"Ringkasan", "P2H per operator"},
		sheetsEN: []string{"Overview", "P2H by operator"},
	},
}

// excelData gives every report some rows: two fleets (OB and COAL) with a cycle each, one suspect cycle, a refuel, an
// overspeed event with its operator hours, and a breakdown.
func (e *httpEnv) excelData(t *testing.T) {
	t.Helper()
	ds := e.dsInfo(t, testDay)
	at := func(min int) time.Time { return ds.Start.Add(time.Duration(min) * time.Minute) }
	// the loading front follows the loader of the fixture (EX-01 loads at GF-LZ-01)
	ins := `INSERT INTO cycle (unit_id, operator_id, fleet_id, loader_unit_id, load_geofence_id, material_code, shift_date, shift_code,
	    load_end_at, dump_end_at, queue_load_s, load_s, haul_s, dump_s, return_s, total_s, payload, status, suspect_reason)
	  VALUES ($1, 'OPR-1001', $2, $3::text, 'GF-LZ-' || substr($3::text, 4), $4, $5::date, 'DS', $6, $6, 60, 120, 300, 40, 200, 720, $7, $8, $9)`
	e.exec(t, ins, "DT-101", "F1", "EX-01", "OB", testDay, at(10), 100, "valid", nil)
	e.exec(t, ins, "DT-301", "F3", "EX-03", "COAL", testDay, at(20), 30, "valid", nil)
	e.exec(t, ins, "DT-102", "F1", "EX-01", "OB", testDay, at(10), 5, "suspect", "payload_rendah")
	e.stateLog(t, "EX-01", "operating", "", ds.Start, ds.Start.Add(4*time.Hour))
	e.stateLog(t, "DT-102", "breakdown", "", ds.Start.Add(2*time.Hour), ds.Start.Add(3*time.Hour))
	e.exec(t, `INSERT INTO shift_target (shift_date, shift_code, material_code, target) VALUES ($1::date, 'DS', 'OB', 12500)`, testDay)
	e.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l, engine_s, idle_fuel_l) VALUES ('DT-101', $1, 60, 3600, 5)`, ds.Start)
	e.exec(t, `INSERT INTO refuel_event (unit_id, ts, liters, source) VALUES ('DT-101', $1, 200, 'manual')`, at(30))
	e.exec(t, `INSERT INTO unit_state_log (unit_id, status, operator_id, started_at, ended_at, shift_date, shift_code)
	  VALUES ('DT-101', 'operating', 'OPR-1001', $1, $2, $3::date, 'DS')`, ds.Start, ds.Start.Add(10*time.Hour), testDay)
	e.exec(t, `INSERT INTO overspeed_event (unit_id, operator_id, started_at, duration_s, max_speed_kmh, speed_limit_kmh, severity, location_label, geom, status)
	  VALUES ('DT-101', 'OPR-1001', $1, 12, 33.3, 30, 'minor', 'HR-01 KM 2,4', ST_SetSRID(ST_MakePoint(116.85, -0.62), 4326), 'new')`, at(60))
}

func openBook(t *testing.T, rec *httptest.ResponseRecorder) *excelize.File {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("not a workbook: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// previewOf decodes the JSON preview of a report: title, period label and the sheet names with their column keys.
type previewSheet struct {
	Name    string                       `json:"name"`
	Note    *string                      `json:"note"`
	Columns []map[string]json.RawMessage `json:"columns"`
	Rows    []jsjson.Object[any]         `json:"rows"`
}

type preview struct {
	Data struct {
		Title       string         `json:"title"`
		PeriodLabel string         `json:"periodLabel"`
		Sheets      []previewSheet `json:"sheets"`
	} `json:"data"`
}

func previewOf(t *testing.T, rec *httptest.ResponseRecorder) preview {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var p preview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func sheetNames(p preview) []string {
	var names []string
	for _, s := range p.Data.Sheets {
		names = append(names, s.Name)
	}
	return names
}

// Both routes: no session is 401, a role without the keys is 403 even with a bad period or an unknown type (requireAccess
// ran before anything was read), and the keys decide: the overview takes `overview`, `performance` or `reports`, {type}
// takes `reports` only.
func TestAccessReportsExcel(t *testing.T) {
	e := newHTTP(t)
	// two roles cut down to one key each (a role outside the six built-in ones has no access at all)
	e.exec(t, `DELETE FROM test_role_access WHERE role_id IN ('manager', 'maintenance')`)
	e.exec(t, `INSERT INTO test_role_access (role_id, access_key) VALUES ('manager', 'overview'), ('maintenance', 'performance')`)
	e.exec(t, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('ovonly', 'Ov', 'manager', 'x'), ('perfonly', 'Pf', 'maintenance', 'x')`)
	store := authtest.Store(t, e.pool, e.rdb)
	for _, id := range []string{"ovonly", "perfonly"} {
		tok, err := authtest.IssueControl(t.Context(), store, id)
		if err != nil {
			t.Fatal(err)
		}
		e.tokens[id] = tok
	}

	routes := []struct{ path, badPath string }{
		{"/api/reports/overview?" + dayQuery, "/api/reports/overview?period=bogus"},
		{"/api/reports/production?" + dayQuery, "/api/reports/nope?period=bogus"},
	}
	for _, r := range routes {
		t.Run(r.path, func(t *testing.T) {
			expect(t, e.get(t, r.badPath, ""), http.StatusUnauthorized, wantUnauthorized)
			expect(t, e.get(t, r.badPath, "nokeys"), http.StatusForbidden, wantForbidden)
			if got := e.get(t, r.path, "dispatcher").Code; got != http.StatusOK {
				t.Errorf("dispatcher got %d", got)
			}
			if got := e.get(t, r.path, "safety").Code; got != http.StatusOK {
				t.Errorf("a role with the reports key got %d", got)
			}
		})
	}
	// the overview opens with its own two keys, the reports only with `reports`
	for _, u := range []string{"ovonly", "perfonly"} {
		if got := e.get(t, routes[0].path, u).Code; got != http.StatusOK {
			t.Errorf("%s on the overview: %d", u, got)
		}
		expect(t, e.get(t, routes[1].path, u), http.StatusForbidden, wantForbidden)
	}
}

// Every {type} the old controller accepts: title, sheets and file name (Indonesian and English); the preview and the
// workbook list the same sheets. An unknown type is the zod enum error, checked before the period.
func TestReportTypes(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	for _, c := range reportCases {
		t.Run(c.typ, func(t *testing.T) {
			p := previewOf(t, e.get(t, "/api/reports/"+c.typ+"?"+dayQuery, "dispatcher"))
			const label = "2 Mar 2020" // fmtDate of the custom range
			if p.Data.Title != c.title || p.Data.PeriodLabel != label || !slices.Equal(sheetNames(p), c.sheets) {
				t.Errorf("preview %q %q %v, want %q %q %v", p.Data.Title, p.Data.PeriodLabel, sheetNames(p), c.title, label, c.sheets)
			}
			rec := e.get(t, "/api/reports/"+c.typ+"?format=xlsx&"+dayQuery, "dispatcher")
			book := openBook(t, rec)
			if got := book.GetSheetList(); !slices.Equal(got, c.sheets) {
				t.Errorf("workbook sheets %v, want %v", got, c.sheets)
			}
			h := rec.Header()
			if h.Get("Content-Type") != xlsx.ContentType || h.Get("Content-Disposition") != xlsx.Attachment(c.file) || h.Get("Cache-Control") != "no-store" {
				t.Errorf("headers %v, want file %s", h, c.file)
			}
			if got, _ := book.GetCellValue(c.sheets[0], "A1"); got != c.title+": "+c.sheets[0] {
				t.Errorf("A1 = %q", got)
			}
		})
	}
	// the preview is JSON for any other format value
	if got := e.get(t, "/api/reports/fuel?format=pdf&"+dayQuery, "dispatcher").Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("format=pdf gives %q", got)
	}
	bad := `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Pilihan tidak valid: diharapkan salah satu dari \"production\"|\"ritase\"|\"fuel\"|\"overspeed\"|\"availability\"|\"timemodel\"|\"p2h\"."}}`
	expect(t, e.get(t, "/api/reports/bogus?period=bogus", "dispatcher"), http.StatusBadRequest, bad)
	expect(t, e.get(t, "/api/reports/Production?"+dayQuery, "dispatcher"), http.StatusBadRequest, bad)
	enBad := `{"error":{"code":"VALIDATION","message":"The submitted data is not valid: Invalid option: expected one of \"production\"|\"ritase\"|\"fuel\"|\"overspeed\"|\"availability\"|\"timemodel\"|\"p2h\"."}}`
	expect(t, e.do(t, http.MethodGet, "/api/reports/bogus", "dispatcher", "", "en"), http.StatusBadRequest, enBad)
	// a known type with a bad period is the period error
	expect(t, e.get(t, "/api/reports/fuel?period=bogus", "dispatcher"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (period): Pilihan tidak valid: diharapkan salah satu dari \"shift\"|\"today\"|\"7d\"|\"30d\"|\"mtd\"|\"custom\"."}}`)
}

// The English report: title, sheet names and file name come from the dictionary.
func TestReportEnglish(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	for _, c := range reportCases {
		t.Run(c.typ, func(t *testing.T) {
			rec := e.do(t, http.MethodGet, "/api/reports/"+c.typ+"?format=xlsx&"+dayQuery, "dispatcher", "", "en")
			book := openBook(t, rec)
			if got := book.GetSheetList(); !slices.Equal(got, c.sheetsEN) {
				t.Errorf("sheets %v, want %v", got, c.sheetsEN)
			}
			if got := rec.Header().Get("Content-Disposition"); got != xlsx.Attachment(c.fileEN) {
				t.Errorf("Content-Disposition %q, want file %s", got, c.fileEN)
			}
			if got, _ := book.GetCellValue(c.sheetsEN[0], "A1"); got != c.titleEN+": "+c.sheetsEN[0] {
				t.Errorf("A1 = %q", got)
			}
			if p := previewOf(t, e.do(t, http.MethodGet, "/api/reports/"+c.typ+"?"+dayQuery, "dispatcher", "", "en")); p.Data.Title != c.titleEN {
				t.Errorf("preview title %q, want %q", p.Data.Title, c.titleEN)
			}
		})
	}
}

// The ritase preview in full: column order of the literals (header, key, numFmt, width), row keys in the order of the
// spread object, and `ts` as an instant.
func TestReportPreviewShape(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newHTTP(t)
	e.excelData(t)
	rec := e.get(t, "/api/reports/ritase?"+dayQuery, "dispatcher")
	var got struct {
		Data struct {
			Sheets []struct {
				Name    string            `json:"name"`
				Columns json.RawMessage   `json:"columns"`
				Rows    []json.RawMessage `json:"rows"`
			} `json:"sheets"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	s := got.Data.Sheets
	wantCols := `[{"header":"Waktu","key":"ts","numFmt":"dd mmm yyyy hh:mm","width":18},{"header":"Unit","key":"unitId","width":9},{"header":"Fleet","key":"fleetId","width":7},{"header":"Alasan","key":"suspectReason","width":22}]`
	if string(s[1].Columns) != wantCols {
		t.Errorf("columns\n got %s\nwant %s", s[1].Columns, wantCols)
	}
	wantRow := `{"id":3,"unitId":"DT-102","dumpEndAt":"2020-03-01T22:10:00.000Z","suspectReason":"payload_rendah","fleetId":"F1","payload":5,"ts":"2020-03-01T22:10:00.000Z"}`
	if len(s[1].Rows) != 1 || string(s[1].Rows[0]) != wantRow {
		t.Errorf("suspect rows %s, want [%s]", s[1].Rows, wantRow)
	}
	wantUnit := `{"unitId":"DT-101","operatorName":"Agus","fleetId":"F1","frontName":"GF-LZ-01","materialCode":"OB","ritase":1,"volume":100,"avgPayload":100,"avgCycleS":720,"avgQueueS":60,"workH":10,"ritPerHour":0.1,"ct":12}`
	if len(s[0].Rows) < 1 || string(s[0].Rows[0]) != wantUnit {
		t.Errorf("unit rows %s, want first %s", s[0].Rows, wantUnit)
	}
	// the title has an ampersand: no HTML escaping, like JSON.stringify
	fuel := e.get(t, "/api/reports/fuel?"+dayQuery, "dispatcher").Body.String()
	if !bytes.Contains([]byte(fuel), []byte(`"title":"Laporan Fuel & Fuel Ratio"`)) {
		t.Errorf("title escaped: %.120s", fuel)
	}
	// an hourly table: plan key, the slot columns and an `actual` array that stays in the row
	prod := previewOf(t, e.get(t, "/api/reports/production?"+dayQuery, "dispatcher"))
	fleet := prod.Data.Sheets[1]
	var keys []string
	for _, c := range fleet.Columns {
		var k string
		_ = json.Unmarshal(c["key"], &k)
		keys = append(keys, k)
	}
	if len(keys) < 8 || !slices.Equal(keys[:5], []string{"fleetId", "fleetName", "frontName", "material", "plan"}) || keys[len(keys)-1] != "problem" {
		t.Errorf("fleet column keys %v", keys)
	}
	if fleet.Note == nil || !strings.HasPrefix(*fleet.Note, "Actual per jam: ") || !strings.HasSuffix(*fleet.Note, ", rata-rata per shift di periode ini") {
		t.Errorf("fleet note %v", fleet.Note)
	}
	rowKeys := fleet.Rows[0].Keys()
	wantHead := []string{"fleetId", "fleetName", "frontName", "materialCode", "planPerHour", "actual", "volume", "problem", "material", "plan", "h0", "h1"}
	if len(rowKeys) < len(wantHead) || !slices.Equal(rowKeys[:len(wantHead)], wantHead) {
		t.Errorf("fleet row keys %v, want start %v", rowKeys, wantHead)
	}
}

// The overview route returns the old overview object in the old key order.
func TestOverviewShape(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	rec := e.get(t, "/api/reports/overview?"+dayQuery, "dispatcher")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Data jsjson.Object[json.RawMessage] `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"period", "haul", "production", "stripRatio", "stripRatioPlan", "fuelRatio", "fuelRatioTarget", "availabilityTarget",
		"timeModel", "timeByClass", "rainS", "hourly", "fleets", "fleetHourly", "constraints", "unitModels", "fuel",
	}
	if keys := got.Data.Keys(); !slices.Equal(keys, want) {
		t.Fatalf("keys %v\nwant %v", keys, want)
	}
	prod, _ := got.Data.Get("production")
	wantProd := `[{"materialCode":"OB","name":"Overburden","unit":"BCM","kind":"waste","color":"chart-1","actual":100,"target":12500,"targetPerHour":1041.6666666666667,"ritase":1},` +
		`{"materialCode":"COAL","name":"Coal","unit":"TON","kind":"product","color":"chart-2","actual":30,"target":0,"targetPerHour":null,"ritase":1}]`
	if string(prod) != wantProd {
		t.Errorf("production\n got %s\nwant %s", prod, wantProd)
	}
	if bad := e.get(t, "/api/reports/overview?period=bogus", "dispatcher"); bad.Code != http.StatusBadRequest {
		t.Errorf("bad period: %d", bad.Code)
	}
}

// Excel date cells are the wall clock of the site zone: the same suspect cycle is one hour later on a WIT site (wbn) than
// on a WITA site (bka). A stored display zone (a choice older versions had) changes nothing.
func TestReportSiteZone(t *testing.T) {
	serial := func(key, value string) float64 {
		e := newHTTP(t)
		e.excelData(t)
		if key != "" {
			e.exec(t, `INSERT INTO site_setting (key, value) VALUES ($1, $2::jsonb)`, key, value)
		}
		book := openBook(t, e.get(t, "/api/reports/ritase?format=xlsx&"+dayQuery, "dispatcher"))
		raw, err := book.GetCellValue("Perlu dicek", "A5", excelize.Options{RawCellValue: true})
		if err != nil {
			t.Fatal(err)
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			t.Fatalf("A5 = %q", raw)
		}
		return v
	}
	// dump_end_at is 22:10 UTC: 06:10 WITA, 07:10 WIT
	wall := func(h, m int) float64 {
		return 25569 + float64(time.Date(2020, 3, 2, h, m, 0, 0, time.UTC).UnixMilli())/86_400_000
	}
	for _, c := range []struct {
		key, value string
		want       float64
	}{
		{"", "", wall(6, 10)},
		{"site_profile", `{"id":"wbn"}`, wall(7, 10)},
	} {
		if got := serial(c.key, c.value); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s %s: serial %v, want %v", c.key, c.value, got, c.want)
		}
	}
}

// Cell values of the workbooks: the summary line "name (unit)", the achievement fraction (empty without a target), the
// minutes of a cycle, hours of the time model, and the empty cell of a null.
func TestReportCells(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	prod := openBook(t, e.get(t, "/api/reports/production?format=xlsx&"+dayQuery, "dispatcher"))
	want := map[string]string{
		"A5": "Overburden (BCM)", "B5": "100", "C5": "12500", "D5": "0.008", "E5": "1",
		"A6": "Coal (ton)", "B6": "30", "C6": "0", "D6": "", "E6": "1",
	}
	for cell, w := range want {
		if got, _ := prod.GetCellValue("Ringkasan", cell, excelize.Options{RawCellValue: true}); got != w {
			t.Errorf("Ringkasan %s = %q, want %q", cell, got, w)
		}
	}
	rit := openBook(t, e.get(t, "/api/reports/ritase?format=xlsx&"+dayQuery, "dispatcher"))
	if got, _ := rit.GetCellValue("Ritase per unit", "H5", excelize.Options{RawCellValue: true}); got != "12" {
		t.Errorf("CT = %q, want 12 minutes (720 s)", got)
	}
	tm := openBook(t, e.get(t, "/api/reports/timemodel?format=xlsx&"+dayQuery, "dispatcher"))
	rows, err := tm.GetRows("Model waktu per kelas")
	if err != nil || len(rows) < 5 {
		t.Fatalf("time model rows %v %v", rows, err)
	}
	// EWH is the last column: DT-101 worked 10 hours
	if head, dt := rows[3], rows[4]; head[len(head)-1] != "EWH (jam)" || dt[0] != "Dump truck" || dt[len(dt)-1] != "10.0" {
		t.Errorf("time model %v %v", head, dt)
	}
}
