package activity

import (
	"bytes"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// The old "menggabungkan login, perubahan data, login gagal, dan tablet, terbaru dulu".
func TestTimeline(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newEnv(t)
	e.seed(t)
	h := e.server()
	d := e.get(t, h, "period=today")
	if want := []string{"tablet_out", "login", "change", "login_failed", "logout", "tablet_in"}; !slices.Equal(d.kinds(), want) {
		t.Fatalf("kinds %v, want %v", d.kinds(), want)
	}
	if d.Total != 6 {
		t.Errorf("total %d", d.Total)
	}
	tablet, login := d.Items[0], d.Items[1]
	if login.Actor == nil || login.Actor.ID != "admin" || *login.Actor.Role != "admin" || *login.Actor.Name != "Admin Sistem" ||
		login.IP == nil || *login.IP != "10.1.2.3" || login.UA == nil || !strings.Contains(*login.UA, "Chrome") {
		t.Errorf("login row %+v", login)
	}
	if tablet.Action != "tablet_logout" || tablet.EntityID == nil || *tablet.EntityID != "DT-101" || tablet.Actor == nil ||
		tablet.Actor.ID != "OPR-1001" || *tablet.Actor.Role != "operator" || *tablet.Actor.Name != "Agus" ||
		!reflect.DeepEqual(tablet.Data, map[string]any{"shift": "DS", "hm": 108.0}) || tablet.IP != nil {
		t.Errorf("tablet row %+v", tablet)
	}
	if d.Items[3].Actor != nil || d.Items[3].EntityID != nil {
		t.Errorf("failed login has no actor and no entity id: %+v", d.Items[3])
	}
	if d.Summary.Logins != 1 || d.Summary.Failed != 1 || d.Summary.Users != 1 || d.Summary.Changes != 1 || d.Summary.Tablet != 1 {
		t.Errorf("summary %+v", d.Summary)
	}
	if !slices.ContainsFunc(d.Users, func(u struct {
		ID, Name string
		Role     *string
	},
	) bool {
		return u.ID == "admin"
	}) {
		t.Errorf("users %+v", d.Users)
	}
	if d.PeriodLabel != "Hari ini, 15 Jan 2030" {
		t.Errorf("period label %q", d.PeriodLabel)
	}
}

// The wire form: key order of the old object, ids as text, `data` in jsonb key order with JS numbers (108.0 is 108).
func TestWireForm(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	h := e.server()
	got := body(do(t, h, call{path: "/api/activity?period=today&kind=tablet&limit=1", token: e.dev}))
	for _, want := range []string{
		`{"data":{"periodLabel":"Hari ini, 15 Jan 2030","total":2,"items":[{"id":"s1o","at":"2030-01-15T05:30:00.000Z","kind":"tablet_out",` +
			`"actor":{"id":"OPR-1001","name":"Agus","role":"operator"},"action":"tablet_logout","entity":"unit","entityId":"DT-101","ip":null,"ua":null,` +
			`"data":{"hm":108,"shift":"DS"}}],"summary":{"logins":1,"failed":1,"users":1,"changes":1,"tablet":1},"users":[`,
	} {
		if !strings.HasPrefix(got, want) {
			t.Errorf("wire form\n got  %s\n want %s...", got, want)
		}
	}
	if !strings.HasSuffix(got, `]}}`) {
		t.Errorf("tail: %s", got)
	}
	// a failed login: actor null, ip and username in data (key order of jsonb: ip, reason, username)
	got = body(do(t, h, call{path: "/api/activity?period=today&kind=failed", token: e.dev}))
	if want := `"actor":null,"action":"login_failed","entity":"app_user","entityId":null,"ip":"10.9.9.9","ua":null,"data":{"ip":"10.9.9.9","reason":"unknown_user","username":"tamu"}`; !strings.Contains(got, want) {
		t.Errorf("failed login\n got  %s\n want ...%s...", got, want)
	}
}

// The old "filter jenis, pengguna, cari (% bukan wildcard), dan batas baris".
func TestFilters(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	h := e.server()
	kinds := func(q string) []string { return e.get(t, h, "period=today&"+q).kinds() }
	tests := []struct {
		query string
		want  []string
	}{
		{"kind=auth", []string{"login", "logout"}},
		{"kind=failed", []string{"login_failed"}},
		{"kind=change", []string{"change"}},
		{"kind=tablet", []string{"tablet_out", "tablet_in"}},
		{"user=admin", []string{"login", "change"}},
		{"q=10.9.9", []string{"login_failed"}},
		{"q=tamu", []string{"login_failed"}},
		{"q=F2", []string{"change"}},
		{"q=%25", []string{}}, // % is a character, not a wildcard (the audit data has "100%" but ids, names and ips do not)
		// _ is a character too: only the actions with an underscore match (login has none), a wildcard would match all
		{"q=_", []string{"tablet_out", "change", "login_failed", "tablet_in"}},
		{"q=%5C", []string{}}, // a backslash
		{"user=admin&kind=auth", []string{"login"}},
		{"kind=all&user=&q=", []string{"tablet_out", "login", "change", "login_failed", "logout", "tablet_in"}},
		{"user=%20admin%20", []string{"login", "change"}}, // trimmed
	}
	for _, tt := range tests {
		if got := kinds(tt.query); !slices.Equal(got, tt.want) && (len(got) != 0 || len(tt.want) != 0) {
			t.Errorf("%s: %v, want %v", tt.query, got, tt.want)
		}
	}
	limited := e.get(t, h, "period=today&limit=2")
	if len(limited.Items) != 2 || limited.Total != 6 {
		t.Errorf("limit 2: %d items of total %d", len(limited.Items), limited.Total)
	}
	// the summary is the whole period, whatever the filter says
	if s := e.get(t, h, "period=today&kind=failed").Summary; s.Logins != 1 || s.Tablet != 1 {
		t.Errorf("summary with a filter %+v", s)
	}
	// a repeated key: the last one counts
	if got := kinds("kind=auth&kind=failed"); !slices.Equal(got, []string{"login_failed"}) {
		t.Errorf("repeated kind: %v", got)
	}
}

// The old "periode kosong: tanpa baris, ringkasan nol".
func TestEmptyPeriod(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	e.clock = time.Date(2031, 6, 1, 6, 0, 0, 0, time.UTC)
	d := e.get(t, e.server(), "period=today")
	if len(d.Items) != 0 || d.Total != 0 || d.Summary.Logins+d.Summary.Failed+d.Summary.Users+d.Summary.Changes+d.Summary.Tablet != 0 {
		t.Errorf("%+v", d)
	}
	if got := body(do(t, e.server(), call{path: "/api/activity?period=today", token: e.dev})); !strings.Contains(got, `"items":[]`) {
		t.Errorf("empty items must be []: %s", got)
	}
}

// A custom range and the other presets reach the same rows.
func TestPeriods(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	h := e.server()
	for q, wantLabel := range map[string]string{
		"period=custom&from=2030-01-15&to=2030-01-15":                         "15 Jan 2030",
		"period=custom&from=2030-01-14&to=2030-01-15":                         "14 Jan 2030 sampai 15 Jan 2030",
		"period=custom&fromAt=2030-01-14T22:00:00Z&toAt=2030-01-15T05:31:00Z": "15 Jan 2030 06.00 sampai 15 Jan 2030 13.31",
		"period=7d": "7 hari terakhir",
	} {
		d := e.get(t, h, q)
		if d.Total != 6 || d.PeriodLabel != wantLabel {
			t.Errorf("%s: total %d label %q, want label %q", q, d.Total, d.PeriodLabel, wantLabel)
		}
	}
	for _, q := range []string{"period=custom&from=2030-01-10&to=2030-01-12", "period=custom&fromAt=2030-01-14T00:00:00Z&toAt=2030-01-14T01:30:00Z"} {
		if d := e.get(t, h, q); d.Total != 0 {
			t.Errorf("an earlier range %s holds %d rows", q, d.Total)
		}
	}
}

// The old "login gagal tercatat dengan alasan, IP, dan browser; login berhasil menyimpan browser": the rows that the
// auth service writes show up in the timeline.
func TestLoginRowsShowUp(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newEnv(t)
	svc := auth.NewService(authtest.Store(t, e.pool, e.rdb).Core(), e.rdb)
	name := "zz-tes-" + time.Now().Format("150405.000")
	if _, err := svc.Login(t.Context(), name, "salah", "10.7.7.7", "curl/8"); err == nil {
		t.Fatal("unknown user logged in")
	}
	if _, err := svc.Login(t.Context(), "admin", "salah", "10.7.7.8", ""); err == nil {
		t.Fatal("wrong password logged in")
	}
	if _, err := svc.Login(t.Context(), "admin", "benar", "10.7.7.9", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/131.0 Safari/537.36"); err != nil {
		t.Fatal(err)
	}
	// The real clock, after the rows: "today" ends at this time and the rows carry Postgres now(), which can run a few
	// ms ahead of the Go clock (CI service container), so give it slack.
	e.clock = time.Now().Add(2 * time.Second)
	h := e.server()
	d := e.get(t, h, "period=today&kind=failed&q="+name)
	if len(d.Items) != 1 || d.Items[0].Actor != nil || *d.Items[0].IP != "10.7.7.7" || d.Items[0].Data["reason"] != "unknown_user" || *d.Items[0].UA != "curl/8" {
		t.Fatalf("unknown user: %+v", d.Items)
	}
	d = e.get(t, h, "period=today&kind=failed&q=10.7.7.8")
	if len(d.Items) != 1 || d.Items[0].Actor == nil || d.Items[0].Actor.ID != "admin" || d.Items[0].Data["reason"] != "wrong_password" {
		t.Fatalf("wrong password: %+v", d.Items)
	}
	d = e.get(t, h, "period=today&kind=auth&q=10.7.7.9")
	if len(d.Items) != 1 || d.Items[0].Kind != "login" || !strings.Contains(*d.Items[0].UA, "Macintosh") {
		t.Fatalf("login: %+v", d.Items)
	}
}

// core inserts rows of schema core.
func (e *env) core(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.store.Core().Pool().Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// Rows of core: of this site and without a site, never of another site; same id numbers do not clash.
func TestCoreRowsOfThisSiteOnly(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	e.core(t, `INSERT INTO core.site (id, name, redis_db, sort) VALUES ('zz', 'Lain', 9, 9)`)
	e.core(t, `INSERT INTO core.audit_log (id, ts, site_id, action, entity_id) OVERRIDING SYSTEM VALUE VALUES
		(900001, $1, 'zz', 'access_update', 'lain'), (900002, $2, NULL, 'access_update', 'semua'),
		(900003, $3, $4, 'access_update', 'ini')`, at(1), at(2), at(3), e.store.SiteID())
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO audit_log (id, ts, action, entity_id) OVERRIDING SYSTEM VALUE VALUES (900002, $1, 'uji', 'site')`, at(4)); err != nil {
		t.Fatal(err)
	}
	d := e.get(t, h, "period=today")
	var got []string
	for _, it := range d.Items {
		got = append(got, it.ID+" "+*it.EntityID)
	}
	if want := []string{"c900002 semua", "c900003 ini", "a900002 site"}; !slices.Equal(got, want) || d.Total != 3 || d.Summary.Changes != 3 {
		t.Errorf("rows %v total %d summary %+v, want %v", got, d.Total, d.Summary, want)
	}
}

// A role made by an admin shows with its name; an account without access to this site keeps its name, can be searched,
// and is a choice of the User filter when it has a row.
func TestActorNames(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	e.core(t, `INSERT INTO core.role (id, name, sort, home_key, base_role) VALUES ('c_uji_log', 'Pengawas uji', 99, 'live', 'safety')`)
	e.core(t, `INSERT INTO core.account (id, full_name, password_hash) VALUES
		('uji.custom', 'Uji', 'x'), ('uji.lain', 'Uji Site Lain', 'x'), ('uji.dulu', 'Uji Pernah Akses', 'x'), ('uji.diam', 'Uji Diam', 'x')`)
	e.core(t, `INSERT INTO core.account_site (account_id, site_id, role_id) VALUES ('uji.custom', $1, 'c_uji_log')`, e.store.SiteID())
	e.core(t, `INSERT INTO core.audit_log (ts, actor, action) VALUES ($1, 'uji.custom', 'login'), ($2, 'uji.lain', 'login')`, at(1), at(2))
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO audit_log (ts, actor, action) VALUES ($1, 'uji.dulu', 'fleet_update')`, at(3)); err != nil {
		t.Fatal(err)
	}
	e.store.Access().Invalidate()
	d := e.get(t, h, "period=today")
	role := func(r *string) string {
		if r == nil {
			return "-"
		}
		return *r
	}
	var got []string
	for _, it := range d.Items {
		got = append(got, it.Actor.ID+"/"+*it.Actor.Name+"/"+role(it.Actor.Role))
	}
	if want := []string{"uji.custom/Uji/Pengawas uji", "uji.lain/Uji Site Lain/-", "uji.dulu/Uji Pernah Akses/-"}; !slices.Equal(got, want) {
		t.Errorf("actors %v, want %v", got, want)
	}
	var users []string
	for _, u := range d.Users {
		if strings.HasPrefix(u.ID, "uji.") {
			users = append(users, u.ID+"/"+role(u.Role))
		}
	}
	if want := []string{"uji.custom/c_uji_log", "uji.dulu/-", "uji.lain/-"}; !slices.Equal(users, want) {
		t.Errorf("users %v, want %v", users, want)
	}
	if found := e.get(t, h, "period=today&q=site%20lain"); len(found.Items) != 1 || found.Items[0].Actor.ID != "uji.lain" {
		t.Errorf("search: %+v", found.Items)
	}
}

// A flood of failed logins does not push other rows out of the log.
func TestFailedLoginFlood(t *testing.T) {
	e := newEnv(t)
	e.core(t, `INSERT INTO core.audit_log (ts, action, entity_id) VALUES ($1, 'access_update', 'semua')`, at(2))
	e.core(t, `INSERT INTO core.audit_log (ts, action) SELECT $1, 'login_failed' FROM generate_series(1, 20001)`, at(1))
	d := e.get(t, e.server(), "period=today&kind=change")
	if len(d.Items) != 1 || *d.Items[0].EntityID != "semua" || d.Summary.Failed != 20000 || d.Summary.Changes != 1 {
		t.Errorf("items %+v summary %+v", d.Items, d.Summary)
	}
}

// The Excel of the old controller: the headers, the file name with the site date, and every cell.
func TestActivityXLSX(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	h := e.server()
	rec := do(t, h, call{path: "/api/activity?period=today&format=xlsx&limit=abc", token: e.dev})
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, body(rec))
	}
	for k, want := range map[string]string{
		"Content-Type": xlsx.ContentType, "Content-Disposition": `attachment; filename="log-aktivitas-2030-01-15.xlsx"`, "Cache-Control": "no-store",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	rows := sheetRows(t, rec.Body.Bytes(), "Log aktivitas")
	want := [][]string{
		{"Log aktivitas: Log aktivitas"},
		{"Site Bukit Arang, periode Hari ini, 15 Jan 2030"},
		{},
		{"Waktu", "Jenis", "Nama", "Username", "Role", "Aksi", "Detail", "IP", "Perangkat"},
		{"15 Jan 2030 13:30", "Keluar tablet", "Agus", "OPR-1001", "Operator", "Operator keluar unit", "DT-101, shift DS, HM 108", "", ""},
		{"15 Jan 2030 13:00", "Masuk", "Admin Sistem", "admin", "Admin", "Masuk ke control room", "", "10.1.2.3", "Chrome"},
		{"15 Jan 2030 12:00", "Ubah data", "Admin Sistem", "admin", "Admin", "Ubah fleet", "F2", "", ""},
		{"15 Jan 2030 11:00", "Login gagal", "", "tamu", "", "Percobaan masuk gagal", `Username tidak terdaftar, username "tamu"`, "10.9.9.9", ""},
		{"15 Jan 2030 10:00", "Keluar", "Rizky", "dispatcher", "Dispatcher", "Keluar dari control room", "", "Tidak diketahui", ""},
		{"15 Jan 2030 09:00", "Masuk tablet", "Agus", "OPR-1001", "Operator", "Operator masuk unit", "DT-101, shift DS, HM 100.5", "", ""},
	}
	if len(rows) < len(want) {
		t.Fatalf("rows %q", rows)
	}
	for i, w := range want {
		// the title block rows hold the text in column A only; trailing empty cells are cut by excelize
		got := strings.TrimRight(strings.Join(rows[i], "\x00"), "\x00")
		if strings.TrimRight(strings.Join(w, "\x00"), "\x00") != got {
			t.Errorf("row %d\n got  %q\n want %q", i+1, rows[i], w)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("%d rows, want %d", len(rows), len(want))
	}

	// English: the labels, the headers and the sheet name follow the language
	rec = do(t, h, call{path: "/api/activity?period=today&format=xlsx", token: e.dev, lang: "en"})
	en := sheetRows(t, rec.Body.Bytes(), "Activity log")
	if en[3][0] != "Time" || en[3][1] != "Type" || en[3][5] != "Actions" || en[4][1] != "Tablet sign-out" ||
		en[4][5] != "Operator signed out of unit" || en[7][1] != "Failed sign-ins" || en[1][0] != "Site Bukit Arang, period Today, 15 Jan 2030" {
		t.Errorf("english rows %q", en)
	}
}

// With more rows than the export carries, the sheet says so (the old note).
func TestExportNote(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	st, err := sitestate.NewProvider(e.pool, e.rdb).Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx := sitestate.WithState(t.Context(), st)
	file, name, err := NewService(e.pool, e.store).Export(ctx, Filter{Period: report.PeriodQuery{Period: report.PresetToday}, Kind: filterAll, Limit: 2}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if name != "log-aktivitas-2030-01-15.xlsx" {
		t.Errorf("name %q", name)
	}
	rows := sheetRows(t, file, "Log aktivitas")
	if len(rows) < 3 || len(rows[2]) == 0 || rows[2][0] != "2 dari 6 baris (batas export). Persempit periode atau filter." {
		t.Errorf("note row %q", rows[2])
	}
}

func sheetRows(t *testing.T, file []byte, sheet string) [][]string {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if f.GetSheetList()[0] != sheet {
		t.Fatalf("sheets %v, want %q", f.GetSheetList(), sheet)
	}
	rows, err := f.GetRows(sheet)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// A time cell is the wall clock of the site zone as an Excel date.
func TestExcelTimeCell(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	rec := do(t, e.server(), call{path: "/api/activity?period=today&format=xlsx", token: e.dev})
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.GetCellValue("Log aktivitas", "A5", excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	// 2030-01-15 13:30 WITA as 25569 + ms since 1970 / 86 400 000 (the ExcelJS serial)
	want := jsjsonSerial(time.Date(2030, 1, 15, 13, 30, 0, 0, time.UTC))
	if raw != want {
		t.Errorf("A5 raw %q, want %q", raw, want)
	}
}

func jsjsonSerial(wall time.Time) string {
	b, _ := jsjson.Marshal(jsjson.Num(25569 + float64(wall.UnixMilli())/86400000))
	return string(b)
}

// Every request needs a session (401) and the `activity` key, which only the developer role can own: an admin gets 403
// too, also with a query that is not valid (403 comes before the query is read).
func TestAccessActivity(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	for _, q := range []string{"/api/activity", "/api/activity?kind=zzz", "/api/activity?format=xlsx&limit=x"} {
		expect(t, do(t, h, call{path: q}), http.StatusUnauthorized, wantUnauthorized)
		expect(t, do(t, h, call{path: q, token: "nonsense"}), http.StatusUnauthorized, wantUnauthorized)
		expect(t, do(t, h, call{path: q, token: e.disp}), http.StatusForbidden, wantForbidden)
		expect(t, do(t, h, call{path: q, token: e.admin}), http.StatusForbidden, wantForbidden)
	}
	if rec := do(t, h, call{path: "/api/activity", token: e.dev}); rec.Code != http.StatusOK {
		t.Errorf("developer: %d %s", rec.Code, body(rec))
	}
}

// The query checks in zod's order and words.
func TestQueryValidation(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	const (
		rangeID = "Data yang dikirim tidak valid (to): Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal."
		atID    = "Data yang dikirim tidak valid (toAt): Waktu akhir harus setelah waktu awal, maksimal 92 hari."
		kindID  = `Data yang dikirim tidak valid (kind): Pilihan tidak valid: diharapkan salah satu dari "all"|"auth"|"failed"|"change"|"tablet".`
	)
	tests := []struct {
		name, query, id, en string
	}{
		{"bad kind", "kind=zzz", kindID, `The submitted data is not valid (kind): Invalid option: expected one of "all"|"auth"|"failed"|"change"|"tablet".`},
		{"empty kind", "kind=", kindID, ""},
		{"user with a space", "user=a%20b", "Data yang dikirim tidak valid (user): String tidak valid: harus sesuai pola /^[A-Za-z0-9._-]*$/.", ""},
		{"user too long", "user=" + strings.Repeat("a", 65), "Data yang dikirim tidak valid (user): Terlalu besar: diharapkan string memiliki <=64 karakter.", ""},
		{"user too long and bad", "user=" + strings.Repeat("!", 65), "Data yang dikirim tidak valid (user): Terlalu besar: diharapkan string memiliki <=64 karakter.", ""},
		{"q too long", "q=" + strings.Repeat("a", 101), "Data yang dikirim tidak valid (q): Terlalu besar: diharapkan string memiliki <=100 karakter.", ""},
		{"limit 0", "limit=0", "Data yang dikirim tidak valid (limit): Terlalu kecil: diharapkan number menjadi >=1.", ""},
		{"limit empty", "limit=", "Data yang dikirim tidak valid (limit): Terlalu kecil: diharapkan number menjadi >=1.", ""},
		{"limit 5001", "limit=5001", "Data yang dikirim tidak valid (limit): Terlalu besar: diharapkan number menjadi <=5000.", ""},
		{"limit text", "limit=abc", "Data yang dikirim tidak valid (limit): Input tidak valid: diharapkan number, diterima NaN.", ""},
		{"limit fraction", "limit=1.5", "Data yang dikirim tidak valid (limit): Input tidak valid: diharapkan int, diterima number.", ""},
		{"bad period", "period=year", `Data yang dikirim tidak valid (period): Pilihan tidak valid: diharapkan salah satu dari "shift"|"today"|"7d"|"30d"|"mtd"|"custom".`, ""},
		{"bad range", "period=custom&from=2026-01-01&to=2025-01-01", rangeID, ""},
		{"bad toAt", "toAt=besok&kind=zzz", "Data yang dikirim tidak valid (toAt): tanggal dan waktu format ISO tidak valid.", ""},
		{"fromAt alone", "fromAt=2026-01-01T00:00:00Z", atID, "The submitted data is not valid (toAt): End time must be after start time, at most 92 days."},
		{"bad kind and bad times", "fromAt=2026-01-01T00:00:00Z&kind=zzz", kindID, ""},
		// the range is the last check: a bad kind comes first, a bad date of the period before both
		{"bad kind and bad range", "period=custom&from=2026-01-01&to=2025-01-01&kind=zzz", kindID, ""},
		{"bad limit and bad range", "period=custom&from=2026-01-01&to=2025-01-01&limit=0", "Data yang dikirim tidak valid (limit): Terlalu kecil: diharapkan number menjadi >=1.", ""},
		{"bad date and bad kind", "from=2026-13-01&kind=zzz", "Data yang dikirim tidak valid (from): tanggal format ISO tidak valid.", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, h, call{path: "/api/activity?" + tt.query, token: e.dev})
			want := `{"error":{"code":"VALIDATION","message":` + jsonString(tt.id) + `}}`
			if rec.Code != http.StatusBadRequest || body(rec) != want {
				t.Errorf("got %d %s\nwant 400 %s", rec.Code, body(rec), want)
			}
			if tt.en != "" {
				rec = do(t, h, call{path: "/api/activity?" + tt.query, token: e.dev, lang: "en"})
				if want := `{"error":{"code":"VALIDATION","message":` + jsonString(tt.en) + `}}`; body(rec) != want {
					t.Errorf("en: got %s\nwant %s", body(rec), want)
				}
			}
		})
	}
	// format=xlsx replaces the limit, so a bad limit does not matter there; any other format is ignored
	if rec := do(t, h, call{path: "/api/activity?format=xlsx&limit=0", token: e.dev}); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != xlsx.ContentType {
		t.Errorf("xlsx with a bad limit: %d", rec.Code)
	}
	if rec := do(t, h, call{path: "/api/activity?format=csv", token: e.dev}); rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("format=csv: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	// an xlsx request still checks the other fields
	expect(t, do(t, h, call{path: "/api/activity?format=xlsx&kind=zzz", token: e.dev}), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":`+jsonString(kindID)+`}}`)
}

// jsonString is s as JSON.stringify writes it (the messages hold "<=" and ">=", which encoding/json would escape).
func jsonString(s string) string {
	b, _ := jsjson.Marshal(s)
	return string(b)
}
