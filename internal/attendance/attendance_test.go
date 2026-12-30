package attendance

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	day              = "2020-03-02"
)

// env is the attendance routes on a migrated database with the roster of the port of attendance.test.ts: six scheduled
// operators of crew A (DT-101 to DT-105 and DT-305), one inactive operator and one unit without a tablet that must stay
// out, and two operators outside the roster. Crew B has one scheduled operator.
type env struct {
	pool   *pgxpool.Pool
	rdb    *redis.Client
	h      http.Handler
	tokens map[string]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	for _, q := range []string{
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('admin', 'Andi', 'admin', 'x', true), ('maintenance', 'Maya', 'maintenance', 'x', true)`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class, devices, is_active) VALUES
		   ('DT-101', 'M-DT', 'dump_truck', '{"tablet":"T1"}', true), ('DT-102', 'M-DT', 'dump_truck', '{"tablet":"T2"}', true),
		   ('DT-103', 'M-DT', 'dump_truck', '{"tablet":"T3"}', true), ('DT-104', 'M-DT', 'dump_truck', '{"tablet":"T4"}', true),
		   ('DT-105', 'M-DT', 'dump_truck', '{"tablet":"T5"}', true), ('DT-106', 'M-DT', 'dump_truck', '{"tablet":"T6"}', true),
		   ('DT-107', 'M-DT', 'dump_truck', '{"tablet":"T7"}', true), ('DT-305', 'M-DT', 'dump_truck', '{"tablet":"T8"}', true),
		   ('DT-108', 'M-DT', 'dump_truck', '{}', true)`,
		`INSERT INTO operator (id, full_name, employee_no, crew, role, is_active) VALUES
		   ('OPR-1001', 'Agus Setiawan', 'BKA-192803', 'A', 'operator', true),
		   ('OPR-1002', 'Budi Santoso', 'BKA-192804', 'A', 'operator', true),
		   ('OPR-1003', 'Dedi Kurniawan', NULL, 'A', 'operator', true),
		   ('OPR-1004', 'Eko Prasetyo', NULL, 'A', 'operator', true),
		   ('OPR-1005', 'Fajar Nugroho', NULL, 'A', 'operator', true),
		   ('OPR-1006', 'Gita Lestari', NULL, 'A', 'operator', false),
		   ('OPR-1008', 'Hadi Wijaya', NULL, 'A', 'operator', true),
		   ('OPR-1025', 'Candra Wijaya', NULL, 'A', 'operator', true),
		   ('OPR-1037', 'Iwan Hidayat', NULL, 'A', 'operator', true),
		   ('OPR-1073', 'Joko Susilo', NULL, 'A', 'operator_spare', true),
		   ('OPR-2001', 'Kiki Amelia', NULL, 'B', 'operator', true)`,
		`INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES
		   ('DT-101', 'A', 'OPR-1001'), ('DT-102', 'A', 'OPR-1002'), ('DT-103', 'A', 'OPR-1003'), ('DT-104', 'A', 'OPR-1004'),
		   ('DT-105', 'A', 'OPR-1005'), ('DT-106', 'A', 'OPR-1006'), ('DT-108', 'A', 'OPR-1008'), ('DT-305', 'A', 'OPR-1025'),
		   ('DT-101', 'B', 'OPR-2001')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	store := auth.NewStore(pool, rdb, config.Config{})
	tokens := map[string]string{}
	for _, u := range []string{"admin", "maintenance"} {
		tok, err := store.IssueControl(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		tokens[u] = tok
	}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, rdb)))
	RegisterRoutes(api, NewHandler(NewService(pool, rdb)), store)
	return &env{pool: pool, rdb: rdb, h: httpx.Wrap(mux), tokens: tokens}
}

// clock sets the simulator clock the api reads (wall clock time zone WITA, the date is DS of the schedule).
func (e *env) clock(t *testing.T, iso string) {
	t.Helper()
	if err := e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", iso).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.rdb.Del(t.Context(), realtime.KeySimClock) })
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

// ins inserts one DS session of day at the WITA clock times given as HH:MM ("" for none).
func (e *env) ins(t *testing.T, op, unit, source, login, logout, reason string, hm *float64) {
	t.Helper()
	e.exec(t, `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, end_reason, hm_login, p2h, source)
		VALUES ($1, $2, $3::date, 'DS', ($9::text || ' ' || $4::text)::timestamp AT TIME ZONE 'Asia/Makassar',
		        CASE WHEN $5::text = '' THEN NULL ELSE ($9::text || ' ' || $5::text)::timestamp AT TIME ZONE 'Asia/Makassar' END,
		        NULLIF($6::text, ''), $7, '{"failed":[],"reasons":{}}', $8)`, unit, op, day, login, logout, reason, hm, source, day)
}

// seedMix is the data of the old test: DS of 2020-03-02 with tablet, sim, replaced and timeout sessions.
func (e *env) seedMix(t *testing.T) {
	t.Helper()
	hm := 100.0
	e.ins(t, "OPR-1001", "DT-101", "sim", "06:10", "18:00", "shift_end", nil)
	e.ins(t, "OPR-1002", "DT-102", "tablet", "06:23", "", "", &hm)
	e.ins(t, "OPR-1003", "DT-103", "sim", "06:08", "07:00", "replaced", nil)
	e.ins(t, "OPR-1003", "DT-305", "tablet", "07:00", "", "", &hm)
	e.ins(t, "OPR-1025", "DT-305", "sim", "06:12", "07:00", "replaced", nil)
	e.ins(t, "OPR-1004", "DT-104", "tablet", "06:05", "20:00", "timeout", &hm)
	e.ins(t, "OPR-1073", "DT-106", "tablet", "06:40", "", "", &hm)
	e.ins(t, "OPR-1037", "DT-107", "tablet", "06:30", "", "", &hm)
}

type call struct {
	path, user string
	header     map[string]string
}

func (e *env) get(t *testing.T, c call) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, c.path, nil)
	if c.user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tokens[c.user])
	}
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *env) json(t *testing.T, path string) string {
	t.Helper()
	rec := e.get(t, call{path: path, user: "admin"})
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	return strings.TrimSpace(rec.Body.String())
}

func has(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("missing %s\nin %s", p, got)
		}
	}
}

// DS of day is 06:00 to 18:00 WITA = 22:00Z of the day before to 10:00Z.
func TestAttendanceMix(t *testing.T) {
	e := newEnv(t)
	e.clock(t, "2020-03-02T13:00:00.000Z") // 21:00 WITA, after the shift
	e.seedMix(t)
	got := e.json(t, "/api/attendance?date="+day+"&shift=DS")
	has(t, got,
		`{"data":{"shift":{"code":"DS","name":"Shift Siang","date":"2020-03-02","start":"2020-03-01T22:00:00.000Z","end":"2020-03-02T10:00:00.000Z","crew":"A"},`,
		`"now":"2020-03-02T13:00:00.000Z","summary":{"scheduled":6,"onTime":4,"late":1,"notYet":0,"absent":1,"offSchedule":2},`,
		// OPR-1001: sim session closed by shift_end at 18:00 WITA
		`{"operatorId":"OPR-1001","name":"Agus Setiawan","employeeNo":"BKA-192803","crew":"A","scheduled":true,"scheduledUnitId":"DT-101","usedUnitId":"DT-101","status":"on_time","lateMin":null,"tag":null,"firstLoginAt":"2020-03-01T22:10:00.000Z","lastLogoutAt":"2020-03-02T10:00:00.000Z","p2h":"pass","hmStart":null,"hmEnd":null,"workSeconds":42600,"note":{"kind":"shift_end","at":"2020-03-02T10:00:00.000Z"},"sessionCount":1}`,
		// late 23 minutes, still working (open session up to the clock)
		`{"operatorId":"OPR-1002","name":"Budi Santoso","employeeNo":"BKA-192804","crew":"A","scheduled":true,"scheduledUnitId":"DT-102","usedUnitId":"DT-102","status":"late","lateMin":23,"tag":null,"firstLoginAt":"2020-03-01T22:23:00.000Z","lastLogoutAt":null,"p2h":"pass","hmStart":100,"hmEnd":null,"workSeconds":52620,"note":{"kind":"working"},"sessionCount":1}`,
		// moved to DT-305
		`"operatorId":"OPR-1003","name":"Dedi Kurniawan","employeeNo":null,"crew":"A","scheduled":true,"scheduledUnitId":"DT-103","usedUnitId":"DT-305","status":"on_time","lateMin":null,"tag":"moved"`,
		// replaced by another operator
		`"operatorId":"OPR-1025","name":"Candra Wijaya","employeeNo":null,"crew":"A","scheduled":true,"scheduledUnitId":"DT-305","usedUnitId":"DT-305","status":"on_time","lateMin":null,"tag":null,"firstLoginAt":"2020-03-01T22:12:00.000Z","lastLogoutAt":"2020-03-01T23:00:00.000Z","p2h":"pass","hmStart":null,"hmEnd":null,"workSeconds":2880,"note":{"kind":"replaced","at":"2020-03-01T23:00:00.000Z","byName":"Dedi Kurniawan","toUnitId":null}`,
		`"operatorId":"OPR-1004"`, `"note":{"kind":"timeout","at":"2020-03-02T12:00:00.000Z"}`,
		`"operatorId":"OPR-1005","name":"Fajar Nugroho","employeeNo":null,"crew":"A","scheduled":true,"scheduledUnitId":"DT-105","usedUnitId":null,"status":"absent","lateMin":null,"tag":null,"firstLoginAt":null,"lastLogoutAt":null,"p2h":"none","hmStart":null,"hmEnd":null,"workSeconds":null,"note":null,"sessionCount":0`,
		`"operatorId":"OPR-1073","name":"Joko Susilo","employeeNo":null,"crew":"A","scheduled":false,"scheduledUnitId":null,"usedUnitId":"DT-106","status":"off_schedule","lateMin":null,"tag":"substitute"`,
		`"operatorId":"OPR-1037","name":"Iwan Hidayat","employeeNo":null,"crew":"A","scheduled":false,"scheduledUnitId":null,"usedUnitId":"DT-107","status":"off_schedule","lateMin":null,"tag":"off_schedule"`)
	// screen order: scheduled by unit (DT-101 to DT-105, DT-305), then off schedule by first login (OPR-1037 06:30, OPR-1073 06:40)
	if order := rowOrder(got); order != "OPR-1001 OPR-1002 OPR-1003 OPR-1004 OPR-1005 OPR-1025 OPR-1037 OPR-1073" {
		t.Errorf("row order %s", order)
	}
}

func rowOrder(body string) string {
	var ids []string
	for _, part := range strings.Split(body, `{"operatorId":"`)[1:] {
		ids = append(ids, part[:strings.Index(part, `"`)])
	}
	return strings.Join(ids, " ")
}

// Without date and shift the running shift of the site clock; a shift not yet started has everyone "not yet"; a past
// shift without sessions has everyone absent.
func TestAttendanceRunningNextAndPast(t *testing.T) {
	e := newEnv(t)
	e.clock(t, "2020-03-02T02:00:00.000Z") // 10:00 WITA
	got := e.json(t, "/api/attendance")
	has(t, got, `"shift":{"code":"DS","name":"Shift Siang","date":"2020-03-02"`, `"now":"2020-03-02T02:00:00.000Z"`)
	// crew B, night shift of the same date: one scheduled operator, not yet
	got = e.json(t, "/api/attendance?date="+day+"&shift=NS")
	has(t, got, `"crew":"B"`, `"summary":{"scheduled":1,"onTime":0,"late":0,"notYet":1,"absent":0,"offSchedule":0}`)
	e.clock(t, "2020-03-04T04:00:00.000Z")
	got = e.json(t, "/api/attendance?date=2020-03-03&shift=DS")
	has(t, got, `"summary":{"scheduled":6,"onTime":0,"late":0,"notYet":0,"absent":6,"offSchedule":0}`)
	// English: the shift name
	rec := e.get(t, call{path: "/api/attendance?date=" + day + "&shift=NS", user: "admin", header: map[string]string{"Cookie": "fms_lang=en"}})
	has(t, rec.Body.String(), `"name":"Night Shift"`)
}

// TestAttendanceDetail: the drawer with every session, notes, the frozen summary and the live one, and the 404.
func TestAttendanceDetail(t *testing.T) {
	e := newEnv(t)
	e.clock(t, "2020-03-02T13:00:00.000Z")
	e.seedMix(t)
	e.exec(t, `INSERT INTO fit_check (session_id, operator_id, unit_id, slept_6h, on_medication, has_problem, ready, risks, submitted_at)
		SELECT id, operator_id, unit_id, false, false, false, true, '{slept_6h}', login_at FROM operator_session WHERE operator_id = 'OPR-1002'`)
	e.exec(t, `UPDATE operator_session SET summary = '{"workSeconds":42600,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":null,"hmEnd":null}',
		p2h = '{"failed":["a01"],"warnings":["b03"],"reasons":{"a01":"oli kurang"}}' WHERE operator_id = 'OPR-1001'`)

	d := e.json(t, "/api/attendance/operator/OPR-1003?date="+day+"&shift=DS")
	has(t, d, `"row":{"operatorId":"OPR-1003"`, `"sessionCount":2`,
		`"sessions":[{"id":`, `"unitId":"DT-103","source":"sim","loginAt":"2020-03-01T22:08:00.000Z","logoutAt":"2020-03-01T23:00:00.000Z","endReason":"replaced","note":{"kind":"replaced","at":"2020-03-01T23:00:00.000Z","byName":null,"toUnitId":"DT-305"},"hmLogin":null`,
		`"summary":null,"summaryLive":false}`,
		`"unitId":"DT-305","source":"tablet","loginAt":"2020-03-01T23:00:00.000Z","logoutAt":null,"endReason":null,"note":{"kind":"working"},"hmLogin":100,"hmLogout":null,"hmLogoutSource":null,"p2h":{"state":"pass","failed":[],"warnings":[]},"fitRisks":null,"summary":{`,
		`"summaryLive":true}`)

	live := e.json(t, "/api/attendance/operator/OPR-1002?date="+day+"&shift=DS")
	has(t, live, `"row":{"operatorId":"OPR-1002"`, `"status":"late","lateMin":23`, `"fitRisks":["slept_6h"]`, `"summaryLive":true`,
		`"workSeconds":52620,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":100,"hmEnd":null}`)

	frozen := e.json(t, "/api/attendance/operator/OPR-1001?date="+day+"&shift=DS")
	has(t, frozen, `"p2h":{"state":"fail","failed":[{"key":"a01","label":"Level oli engine","code":null,"action":null,"reason":"oli kurang"}],"warnings":[{"key":"b03","label":"Fungsi steering","code":null,"action":null,"reason":null}]}`,
		`"summaryLive":false`)
	has(t, frozen, `"workSeconds":42600`)

	// an operator off the shift (OPR-1008 sits on a unit without a tablet; OPR-9999 does not exist)
	notFound := `{"error":{"code":"NOT_FOUND","message":"Operator OPR-1008 di shift ini tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	rec := e.get(t, call{path: "/api/attendance/operator/OPR-1008?date=" + day + "&shift=DS", user: "admin"})
	if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != notFound {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	rec = e.get(t, call{path: "/api/attendance/operator/OPR-1008?date=" + day + "&shift=DS", user: "admin", header: map[string]string{"Cookie": "fms_lang=en"}})
	has(t, rec.Body.String(), `"message":"Operator OPR-1008 in this shift not found. Reload the page, then try again."`)
}

// TestAttendanceExportXLSX: the sheets, the title, the header row and the cells of the screen, the download headers and
// the English texts.
func TestAttendanceExportXLSX(t *testing.T) {
	e := newEnv(t)
	e.clock(t, "2020-03-02T13:00:00.000Z")
	e.seedMix(t)
	rec := e.get(t, call{path: "/api/attendance/export?date=" + day, user: "admin"})
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	for k, want := range map[string]string{
		"Content-Type":        xlsx.ContentType,
		"Content-Disposition": `attachment; filename="laporan-kehadiran-operator-2020-03-02.xlsx"`,
		"Cache-Control":       "no-store",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	f := openXLSX(t, rec, "Shift Siang|Shift Malam")
	header := map[string]string{}
	for i, want := range []string{"Operator", "NIK", "Unit terjadwal", "Unit dipakai", "Label", "Masuk", "Status", "P2H", "HM awal", "Pulang", "HM akhir", "Durasi (jam)", "Keterangan"} {
		ref, _ := excelize.CoordinatesToCellName(i+1, 4)
		header[ref] = want
	}
	checkCells(t, f, "Shift Siang", header)
	// the first rows follow the screen: OPR-1001 (row 5), OPR-1002 (row 6), OPR-1003 moved to DT-305 (row 7)
	checkCells(t, f, "Shift Siang", map[string]string{
		"A1": "Laporan Kehadiran Operator: Shift Siang", "A2": "Site Bukit Arang, periode 2 Mar 2020",
		"A5": "Agus Setiawan", "B5": "BKA-192803", "C5": "DT-101", "D5": "DT-101", "E5": "", "F5": "06.10", "G5": "Tepat waktu",
		"H5": "Lolos", "I5": "", "J5": "18.00", "K5": "", "L5": "11.8", "M5": "Pulang 18.00",
		"A6": "Budi Santoso", "E6": "", "G6": "Terlambat (+23 mnt)", "I6": "100", "J6": "-", "L6": "14.6", "M6": "Masih bekerja",
		"E7": "Pindah unit",
	})
	// the night shift has crew B's one operator
	checkCells(t, f, "Shift Malam", map[string]string{"A5": "Kiki Amelia"})

	// English: sheet names, status text and the file name
	rec = e.get(t, call{path: "/api/attendance/export?date=" + day, user: "admin", header: map[string]string{"Cookie": "fms_lang=en"}})
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="operator-attendance-report-2020-03-02.xlsx"` {
		t.Errorf("EN disposition %q", got)
	}
	checkCells(t, openXLSX(t, rec, "Day Shift|Night Shift"), "Day Shift", map[string]string{"G6": "Late (+23 min)"})
}

// openXLSX opens the response body as a workbook and checks the sheet names.
func openXLSX(t *testing.T, rec *httptest.ResponseRecorder, sheets string) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if got := strings.Join(f.GetSheetList(), "|"); got != sheets {
		t.Fatalf("sheets %s, want %s", got, sheets)
	}
	return f
}

// checkCells compares raw cell values.
func checkCells(t *testing.T, f *excelize.File, sheet string, want map[string]string) {
	t.Helper()
	for ref, w := range want {
		got, err := f.GetCellValue(sheet, ref, excelize.Options{RawCellValue: true})
		if err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s!%s = %q, want %q", sheet, ref, got, w)
		}
	}
}

// TestAttendanceBadQuery: the zod texts of the query and the operator code, in the order the old code parsed them.
func TestAttendanceBadQuery(t *testing.T) {
	e := newEnv(t)
	v := func(where, text string) string {
		return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + where + `: ` + text + `."}}`
	}
	const badDate = "Tanggal tidak valid. Pilih tanggal dari kalender."
	for _, c := range []struct{ path, want string }{
		{"/api/attendance?date=2026-11-07", v("", "Pilih tanggal dan shift sekaligus.")},
		{"/api/attendance?shift=DS", v("", "Pilih tanggal dan shift sekaligus.")},
		{"/api/attendance?date=2026-02-30&shift=DS", v(" (date)", badDate)},
		{"/api/attendance?date=&shift=DS", v(" (date)", badDate)},
		{"/api/attendance?date=2026-11-07&shift=XS", v(" (shift)", `Pilihan tidak valid: diharapkan salah satu dari \"DS\"|\"NS\"`)},
		{"/api/attendance?date=2026-11-07&shift=ds", v(" (shift)", `Pilihan tidak valid: diharapkan salah satu dari \"DS\"|\"NS\"`)},
		{"/api/attendance?date=bad&shift=XS", v(" (date)", badDate)},
		{"/api/attendance/operator/opr-1001", v("", "Kode operator tidak valid")},
		{"/api/attendance/operator/OPR-1001?date=2026-11-07", v("", "Pilih tanggal dan shift sekaligus.")},
		{"/api/attendance/export", v(" (date)", badDate)},
		{"/api/attendance/export?date=2026-13-01", v(" (date)", badDate)},
	} {
		rec := e.get(t, call{path: c.path, user: "admin"})
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusBadRequest || got != c.want {
			t.Errorf("%s\ngot  %d %s\nwant 400 %s", c.path, rec.Code, got, c.want)
		}
	}
	// the last of a repeated key wins, like Object.fromEntries
	e.clock(t, "2020-03-02T13:00:00.000Z")
	has(t, e.json(t, "/api/attendance?date=bad&date="+day+"&shift=XS&shift=DS"), `"date":"2020-03-02"`)
}

// TestAccessAttendance: 401 without a session, 403 for a role without `attendance`, also with a bad query.
func TestAccessAttendance(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/api/attendance", "/api/attendance/operator/OPR-1001", "/api/attendance/export", "/api/attendance?date=bad"} {
		if rec := e.get(t, call{path: p}); rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != wantUnauthorized {
			t.Errorf("%s without session: %d %s", p, rec.Code, rec.Body.String())
		}
		if rec := e.get(t, call{path: p, user: "maintenance"}); rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != wantForbidden {
			t.Errorf("%s as maintenance: %d %s", p, rec.Code, rec.Body.String())
		}
	}
}
