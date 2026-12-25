package report

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// p2hData: Agus (crew A, DT-101) logged in on the day shift of testDay with a failed P2H (one stop item from the old
// checklist, one may-go item with a template snapshot) and a risky fit form; Budi (crew A, DT-102) is scheduled only.
// Returns the session id.
func (e *httpEnv) p2hData(t *testing.T) int64 {
	t.Helper()
	ds := e.dsInfo(t, testDay)
	e.exec(t, `UPDATE unit SET devices = '{"tablet":"T1"}' WHERE id IN ('DT-101', 'DT-102')`)
	e.exec(t, `INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1002', 'Budi', 'A', 'operator')`)
	e.exec(t, `INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES ('DT-101', 'A', 'OPR-1001'), ('DT-102', 'A', 'OPR-1002')`)
	p2h := `{"failed":["a16"],"warnings":["x1"],"reasons":{"a16":"bocor"},"findings":{"x1":{"label":"Lampu","code":"B","action":"fix_24h"}},
	  "items":{"a16":false,"x1":false,"a01":true},"hm":1234.5,"at":"2020-03-01T22:06:00.000Z"}`
	var id int64
	err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, p2h)
	  VALUES ('DT-101', 'OPR-1001', $1::date, 'DS', $2, $3::jsonb) RETURNING id`, testDay, ds.Start.Add(5*time.Minute), p2h).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO fit_check (session_id, operator_id, unit_id, slept_6h, on_medication, has_problem, ready, risks, submitted_at)
	  VALUES ($1, 'OPR-1001', 'DT-101', false, false, false, true, '{slept6h}', $2)`, id, ds.Start.Add(7*time.Minute))
	return id
}

type rawSheet struct {
	Name    string            `json:"name"`
	Summary *bool             `json:"summary"`
	Rows    []json.RawMessage `json:"rows"`
}

func rawSheets(t *testing.T, body []byte) []rawSheet {
	t.Helper()
	var got struct {
		Data struct {
			Sheets []rawSheet `json:"sheets"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	return got.Data.Sheets
}

// The p2h report: one summary row (summary: true) and one row per operator per shift in the old key order.
func TestReportP2H(t *testing.T) {
	e := newHTTP(t)
	id := e.p2hData(t)
	rec := e.get(t, "/api/reports/p2h?"+dayQuery, "dispatcher")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	s := rawSheets(t, rec.Body.Bytes())
	if len(s) != 2 || s[0].Summary == nil || !*s[0].Summary || s[1].Summary != nil {
		t.Fatalf("sheets %+v", s)
	}
	wantSum := `{"total":2,"done":1,"donePct":0.5,"failed":1,"notDone":1,"unfit":1,"fitMissing":1,"findings":2}`
	if len(s[0].Rows) != 1 || string(s[0].Rows[0]) != wantSum {
		t.Errorf("summary %s\nwant %s", s[0].Rows, wantSum)
	}
	want := []string{
		`{"date":"2020-03-02","shift":"Shift Siang","crew":"A","name":"Agus","employeeNo":null,"unitId":"DT-101","p2h":"Gagal","findingCount":2,` +
			`"findings":"Kondisi ban dan baut roda: bocor; Lampu [B]","p2hAt":"2020-03-01T22:06:00.000Z","fit":"Belum fit","fitRisks":"tidur kurang dari 6 jam",` +
			`"fitAt":"2020-03-01T22:07:00.000Z","p2hState":"fail","fitState":"unfit","sessionId":` + strconv.FormatInt(id, 10) + `}`,
		`{"date":"2020-03-02","shift":"Shift Siang","crew":"A","name":"Budi","employeeNo":null,"unitId":"DT-102","p2h":"Belum P2H","findingCount":0,` +
			`"findings":"","p2hAt":null,"fit":"Belum isi","fitRisks":"","fitAt":null,"p2hState":"none","fitState":"none","sessionId":null}`,
	}
	if len(s[1].Rows) != len(want) {
		t.Fatalf("rows %s", s[1].Rows)
	}
	for i, w := range want {
		if string(s[1].Rows[i]) != w {
			t.Errorf("row %d\n got %s\nwant %s", i, s[1].Rows[i], w)
		}
	}
	// the workbook: the P2H time is the wall clock of the display zone (06:06 WITA)
	book := openBook(t, e.get(t, "/api/reports/p2h?format=xlsx&"+dayQuery, "dispatcher"))
	if got, _ := book.GetCellValue("P2H per operator", "D5"); got != "Agus" {
		t.Errorf("D5 = %q", got)
	}
	if got, _ := book.GetCellValue("P2H per operator", "J4"); got != "Waktu P2H (WITA)" {
		t.Errorf("J4 = %q", got)
	}
}

// GET /api/reports/p2h/{id}: a session without a template lists its stored answers in Object.entries order (the jsonb
// key order), labels from the snapshot or the old checklist.
func TestReportP2HDetail(t *testing.T) {
	e := newHTTP(t)
	id := e.p2hData(t)
	sid := strconv.FormatInt(id, 10)
	want := `{"data":{"sessionId":` + sid + `,"shiftDate":"2020-03-02","shiftName":"Shift Siang","crew":"A","operatorName":"Agus","employeeNo":null,` +
		`"unitId":"DT-101","source":"tablet","p2h":{"state":"fail","at":"2020-03-01T22:06:00.000Z","hm":1234.5,"note":null,"template":null,"items":[` +
		`{"key":"x1","section":null,"label":"Lampu","ok":false,"reason":null,"code":"B","action":"fix_24h"},` +
		`{"key":"a01","section":null,"label":"Level oli engine","ok":true,"reason":null,"code":null,"action":null},` +
		`{"key":"a16","section":null,"label":"Kondisi ban dan baut roda","ok":false,"reason":"bocor","code":null,"action":null}],"findings":[` +
		`{"key":"a16","label":"Kondisi ban dan baut roda","code":null,"action":null,"reason":"bocor"},` +
		`{"key":"x1","label":"Lampu","code":"B","action":"fix_24h","reason":null}]},` +
		`"fit":{"at":"2020-03-01T22:07:00.000Z","answers":{"slept6h":false,"medication":false,"problem":false,"ready":true}}}}`
	expect(t, e.get(t, "/api/reports/p2h/"+sid, "dispatcher"), http.StatusOK, want)

	// a session with a template: the template items in sort order, the action from the template's danger codes
	e.exec(t, `INSERT INTO p2h_template (id, doc_no, revision, title, unit_classes, danger_codes)
	  VALUES ('T1', 'FR-1', '003', 'P2H DT', '{dump_truck}', '{"A":{"action":"fix_shift","label":"x"}}')`)
	e.exec(t, `INSERT INTO p2h_item (template_id, item_key, section_code, section_title, sort, label, danger_code)
	  VALUES ('T1', 'k2', 'A', 'Bagian A', 2, 'Rem', 'AA'), ('T1', 'k1', 'B', NULL, 1, 'Ban', 'A')`)
	ds := e.dsInfo(t, testDay)
	var id2 int64
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, p2h)
	  VALUES ('DT-102', 'OPR-1002', $1::date, 'DS', $2, '{"templateId":"T1","items":{"k1":false},"failed":[],"warnings":["k1"]}') RETURNING id`,
		testDay, ds.Start.Add(9*time.Minute)).Scan(&id2); err != nil {
		t.Fatal(err)
	}
	sid2 := strconv.FormatInt(id2, 10)
	want2 := `{"data":{"sessionId":` + sid2 + `,"shiftDate":"2020-03-02","shiftName":"Shift Siang","crew":"A","operatorName":"Budi","employeeNo":null,` +
		`"unitId":"DT-102","source":"tablet","p2h":{"state":"pass","at":"2020-03-01T22:09:00.000Z","hm":null,"note":null,` +
		`"template":{"title":"P2H DT","docNo":"FR-1","revision":"003"},"items":[` +
		`{"key":"k1","section":"B","label":"Ban","ok":false,"reason":null,"code":"A","action":"fix_shift"},` +
		`{"key":"k2","section":"Bagian A","label":"Rem","ok":null,"reason":null,"code":"AA","action":"stop"}],"findings":[` +
		`{"key":"k1","label":"k1","code":null,"action":null,"reason":null}]},"fit":null}}`
	expect(t, e.get(t, "/api/reports/p2h/"+sid2, "dispatcher"), http.StatusOK, want2)

	// 401, 403 before the input, then the type literal, the id, and 404
	expect(t, e.get(t, "/api/reports/fuel/abc", ""), http.StatusUnauthorized, wantUnauthorized)
	expect(t, e.get(t, "/api/reports/fuel/abc", "nokeys"), http.StatusForbidden, wantForbidden)
	expect(t, e.get(t, "/api/reports/fuel/1", "dispatcher"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan \"p2h\"."}}`)
	expect(t, e.get(t, "/api/reports/p2h/abc", "dispatcher"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan number, diterima NaN."}}`)
	expect(t, e.get(t, "/api/reports/p2h/0", "dispatcher"), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Terlalu kecil: diharapkan number menjadi >0."}}`)
	expect(t, e.get(t, "/api/reports/p2h/999999", "dispatcher"), http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Sesi P2H tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	expect(t, e.do(t, http.MethodGet, "/api/reports/p2h/999999", "dispatcher", "", "en"), http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"P2H session not found. Reload the page, then try again."}}`)
}

// format=csv: the same sheets as text, BOM, CRLF, the wall clock of the display zone, the .csv file name.
func TestReportCSV(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	rec := e.get(t, "/api/reports/ritase?format=csv&"+dayQuery, "dispatcher")
	h := rec.Header()
	if rec.Code != http.StatusOK || h.Get("Content-Type") != "text/csv; charset=utf-8" ||
		h.Get("Content-Disposition") != `attachment; filename="laporan-ritase-per-unit.csv"` || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d headers %v", rec.Code, h)
	}
	body := rec.Body.String()
	lines := strings.Split(body, "\r\n")
	if lines[0] != "\uFEFFLaporan Ritase per Unit" || !strings.HasSuffix(lines[1], `, periode 2 Mar 2020"`) || lines[len(lines)-1] != "" {
		t.Errorf("head %q, last %q", lines[:2], lines[len(lines)-1])
	}
	for _, w := range []string{
		"\r\n\r\nRitase per unit\r\nUnit,Operator,Fleet,Front loading,Ritase,Volume,Payload rata-rata,CT rata-rata (mnt),Rit/jam\r\nDT-101,Agus,F1,GF-LZ-01,1,100,100,12,0.1\r\n",
		"\r\n\r\nPerlu dicek\r\nWaktu,Unit,Fleet,Alasan\r\n2020-03-02 06:10,DT-102,F1,payload_rendah\r\n",
	} {
		if !strings.Contains(body, w) {
			t.Errorf("body has no %q:\n%s", w, body)
		}
	}
	en := e.do(t, http.MethodGet, "/api/reports/ritase?format=csv&"+dayQuery, "dispatcher", "", "en")
	if got := en.Header().Get("Content-Disposition"); got != `attachment; filename="trips-by-unit-report.csv"` {
		t.Errorf("en file %q", got)
	}
}

func TestCSVCell(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{0.1, "0.1"},
		{1e21, "1e+21"},
		{int64(7), "7"},
		{true, "true"},
		{time.Date(2026, 11, 14, 0, 30, 59, 0, time.UTC), "2026-11-14 07:30"},
		{"plain", "plain"},
		{"=SUM(A1)", "'=SUM(A1)"},
		{"-5", "'-5"},
		{"a,b", `"a,b"`},
		{`say "hi"`, `"say ""hi"""`},
		{"+a,\"b\"", `"'+a,""b"""`},
		{"line\nbreak", "\"line\nbreak\""},
	}
	for _, c := range cases {
		if got := csvCell(c.in, loc); got != c.want {
			t.Errorf("csvCell(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Enum codes and material names as labels (0abd20e): overspeed status, unit class, the daily material name.
func TestReportLabels(t *testing.T) {
	e := newHTTP(t)
	e.excelData(t)
	ov := rawSheets(t, e.get(t, "/api/reports/overspeed?"+dayQuery, "dispatcher").Body.Bytes())
	if len(ov[0].Rows) != 1 || !strings.Contains(string(ov[0].Rows[0]), `"status":"Baru"`) {
		t.Errorf("overspeed rows %s", ov[0].Rows)
	}
	av := rawSheets(t, e.get(t, "/api/reports/availability?"+dayQuery, "dispatcher").Body.Bytes())
	if len(av[0].Rows) == 0 || !strings.Contains(string(av[0].Rows[0]), `"cls":"Dump truck"`) {
		t.Errorf("availability rows %s", av[0].Rows)
	}
	prod := rawSheets(t, e.get(t, "/api/reports/production?"+dayQuery, "dispatcher").Body.Bytes())
	daily := prod[len(prod)-1]
	if len(daily.Rows) == 0 || !strings.HasSuffix(string(daily.Rows[0]), `"materialName":"Coal","material":"Coal"}`) {
		t.Errorf("daily rows %s", daily.Rows)
	}
	fuel := rawSheets(t, e.get(t, "/api/reports/fuel?"+dayQuery, "dispatcher").Body.Bytes())
	if len(fuel[1].Rows) == 0 || !strings.Contains(string(fuel[1].Rows[0]), `"material":"Overburden"`) {
		t.Errorf("fuel ratio rows %s", fuel[1].Rows)
	}
	en := rawSheets(t, e.do(t, http.MethodGet, "/api/reports/overspeed?"+dayQuery, "dispatcher", "", "en").Body.Bytes())
	if strings.Contains(string(en[0].Rows[0]), `"status":"Baru"`) || strings.Contains(string(en[0].Rows[0]), `"status":"new"`) {
		t.Errorf("en overspeed rows %s", en[0].Rows)
	}
}
