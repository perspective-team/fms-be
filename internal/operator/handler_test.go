package operator

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

// srv is the Operator routes on a migrated database with one user per role that matters: admin (master and operators),
// safety (operators, no master), maintenance (master, no operators) and nobody (no key at all).
type srv struct {
	pool   *pgxpool.Pool
	h      http.Handler
	tokens map[string]string
}

func newSrv(t *testing.T) *srv {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	for _, q := range []string{
		`INSERT INTO test_role (id, name, sort, full_access, home_key) VALUES ('nobody', 'Nobody', 9, false, 'live')`,
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('admin', 'Andi', 'admin', 'x', true), ('safety', 'Dewi', 'safety', 'x', true),
		   ('maintenance', 'Maya', 'maintenance', 'x', true), ('nobody', 'Nana', 'nobody', 'x', true)`,
		`INSERT INTO operator (id, full_name, employee_no, crew, role, title, is_active) VALUES
		   ('OPR-1001', 'Agus', 'BKA-1001', 'A', 'operator', 'Operator DT', true),
		   ('OPR-1002', 'Budi', NULL, 'B', 'operator', NULL, true),
		   ('OPR-1003', 'Citra', 'BKA-1003', 'A', 'operator', NULL, false)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	store := auth.NewStore(pool, rdb, config.Config{})
	tokens := map[string]string{}
	for _, u := range []string{"admin", "safety", "maintenance", "nobody"} {
		tok, err := store.IssueControl(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		tokens[u] = tok
	}
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(pool, rdb)))
	RegisterRoutes(api, NewHandler(NewService(pool)), store)
	return &srv{pool: pool, h: httpx.Wrap(mux), tokens: tokens}
}

type call struct {
	method, path, user string
	body               []byte
	header             map[string]string
}

func (s *srv) do(t *testing.T, c call) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), c.method, c.path, bytes.NewReader(c.body))
	if c.user != "" {
		req.Header.Set("Authorization", "Bearer "+s.tokens[c.user])
	}
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func body(rec *httptest.ResponseRecorder) string { return strings.TrimSpace(rec.Body.String()) }

func check(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status || body(rec) != want {
		t.Errorf("got %d %s\nwant %d %s", rec.Code, body(rec), status, want)
	}
}

func patch(user, id, payload string) call {
	return call{method: http.MethodPatch, path: "/api/operators/" + id, user: user, body: []byte(payload), header: map[string]string{"Content-Type": "application/json"}}
}

func put(user, id, mime string, data []byte, contentLength int) call {
	h := map[string]string{"Content-Type": mime}
	if contentLength >= 0 {
		h["Content-Length"] = strconv.Itoa(contentLength)
	}
	return call{method: http.MethodPut, path: "/api/operators/" + id + "/photo", user: user, body: data, header: h}
}

var png = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

const (
	errType  = `{"error":{"code":"BAD_REQUEST","message":"Foto harus JPG, PNG, atau WebP."}}`
	errEmpty = `{"error":{"code":"BAD_REQUEST","message":"File foto kosong. Pilih foto lain."}}`
	errBig   = `{"error":{"code":"BAD_REQUEST","message":"Foto lebih dari 200 KB. Pilih foto lain atau potong dulu."}}`
)

// TestPhotoRejects: the old texts for a wrong type, a declared and a real size over 200 KiB, and an empty file; nothing
// is stored.
func TestPhotoRejects(t *testing.T) {
	s := newSrv(t)
	big := bytes.Repeat([]byte{1}, PhotoMaxBytes+1)
	for _, c := range []struct {
		name string
		call call
		want string
	}{
		{"wrong type", put("admin", "OPR-1001", "image/gif", png, len(png)), errType},
		{"type is case sensitive", put("admin", "OPR-1001", "IMAGE/PNG", png, len(png)), errType},
		{"no type", put("admin", "OPR-1001", "", png, len(png)), errType},
		{"declared over", put("admin", "OPR-1001", "image/png", png, PhotoMaxBytes+1), errBig},
		{"actual over", put("admin", "OPR-1001", "image/png", big, -1), errBig},
		{"actual over, declared small", put("admin", "OPR-1001", "image/png", big, 10), errBig},
		{"empty", put("admin", "OPR-1001", "image/png", nil, 0), errEmpty},
		{"wrong type wins over declared size", put("admin", "OPR-1001", "text/plain", png, PhotoMaxBytes+1), errType},
		{"type with charset", put("admin", "OPR-1001", "image/gif; charset=x", png, -1), errType},
	} {
		rec := s.do(t, c.call)
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("%s: got %d %s\nwant 400 %s", c.name, rec.Code, body(rec), c.want)
		}
	}
	var n int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM operator WHERE photo IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Errorf("photos stored %d (%v), want 0", n, err)
	}
	// English
	rec := s.do(t, call{
		method: http.MethodPut, path: "/api/operators/OPR-1001/photo", user: "admin", body: png,
		header: map[string]string{"Content-Type": "image/gif", "Cookie": "fms_lang=en"},
	})
	check(t, rec, http.StatusBadRequest, `{"error":{"code":"BAD_REQUEST","message":"Photo must be JPG, PNG, or WebP."}}`)
}

// TestPhotoPutThenGet: the PUT answers {id, photoUpdatedAt}, the GET gives the bytes with the type, the day cache and
// Last-Modified; DELETE brings the 404 back. Both writes leave an audit row.
func TestPhotoPutThenGet(t *testing.T) {
	s := newSrv(t)
	// a type with a parameter and a space is cut like the old split(';')[0].trim()
	rec := s.do(t, put("admin", "opr-1001", " image/png ; charset=x", png, -1))
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, body(rec))
	}
	var at time.Time
	if err := s.pool.QueryRow(t.Context(), `SELECT photo_updated_at FROM operator WHERE id = 'OPR-1001'`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	want := `{"data":{"id":"OPR-1001","photoUpdatedAt":"` + at.UTC().Format("2006-01-02T15:04:05.000Z") + `"}}`
	if body(rec) != want {
		t.Errorf("put body %s\nwant %s", body(rec), want)
	}
	rec = s.do(t, call{method: http.MethodGet, path: "/api/operators/OPR-1001/photo", user: "safety"})
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), png) {
		t.Fatalf("get: %d %x", rec.Code, rec.Body.Bytes())
	}
	for k, v := range map[string]string{
		"Content-Type": "image/png", "Cache-Control": "private, max-age=86400", "Last-Modified": at.UTC().Format(http.TimeFormat),
	} {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	rec = s.do(t, call{method: http.MethodDelete, path: "/api/operators/OPR-1001/photo", user: "admin"})
	check(t, rec, http.StatusOK, `{"data":{"id":"OPR-1001","photoUpdatedAt":null}}`)
	rec = s.do(t, call{method: http.MethodGet, path: "/api/operators/OPR-1001/photo", user: "admin"})
	check(t, rec, http.StatusNotFound, `{"error":{"code":"NOT_FOUND","message":"Foto operator OPR-1001 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	rows, err := s.pool.Query(t.Context(), `SELECT actor, action, entity, entity_id, data::text FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var actor, action, entity, id, data string
		if err := rows.Scan(&actor, &action, &entity, &id, &data); err != nil {
			t.Fatal(err)
		}
		got = append(got, actor+" "+action+" "+entity+" "+id+" "+data)
	}
	wantAudit := []string{
		`admin operator_photo_update operator OPR-1001 {"mime": "image/png", "bytes": 8}`,
		`admin operator_photo_delete operator OPR-1001 {"mime": null, "bytes": 0}`,
	}
	if strings.Join(got, "\n") != strings.Join(wantAudit, "\n") {
		t.Errorf("audit rows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantAudit, "\n"))
	}
}

// An unknown operator is the 404 "Operator <id>" for a write and writes nothing; a bad key is VALIDATION without a path.
func TestPhotoUnknownAndBadKey(t *testing.T) {
	s := newSrv(t)
	notFound := `{"error":{"code":"NOT_FOUND","message":"Operator OPR-9999 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	check(t, s.do(t, put("admin", "OPR-9999", "image/png", png, -1)), http.StatusNotFound, notFound)
	check(t, s.do(t, call{method: http.MethodDelete, path: "/api/operators/OPR-9999/photo", user: "admin"}), http.StatusNotFound, notFound)
	check(t, s.do(t, call{method: http.MethodGet, path: "/api/operators/OPR_1/photo", user: "admin"}), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola /^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$/."}}`)
	check(t, s.do(t, call{method: http.MethodGet, path: "/api/operators/X/photo", user: "admin"}), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Terlalu kecil: diharapkan string memiliki >=2 karakter."}}`)
	check(t, s.do(t, call{method: http.MethodGet, path: "/api/operators/" + strings.Repeat("A", 21) + "/photo", user: "admin"}), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Terlalu besar: diharapkan string memiliki <=20 karakter."}}`)
	// the key check comes before the headers: a bad key and a wrong type give the key error
	check(t, s.do(t, put("admin", "OPR_1", "text/plain", png, -1)), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: String tidak valid: harus sesuai pola /^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$/."}}`)
}

// TestAccessOperators: no session is 401 and a role without the key is 403 on every route, also with an invalid body
// (the old requireAccess ran before the body was read). The photo image needs only a session.
func TestAccessOperators(t *testing.T) {
	s := newSrv(t)
	for _, c := range []struct {
		name string
		call call
		user string // a user without the key, "" when every session passes
	}{
		{"list", call{method: http.MethodGet, path: "/api/operators"}, "nobody"},
		{"patch", patch("", "OPR-1001", `{`), "safety"},
		{"photo get", call{method: http.MethodGet, path: "/api/operators/OPR-1001/photo"}, ""},
		{"photo put", put("", "OPR-1001", "text/plain", nil, 0), "safety"},
		{"photo delete", call{method: http.MethodDelete, path: "/api/operators/OPR-1001/photo"}, "safety"},
	} {
		rec := s.do(t, c.call)
		if rec.Code != http.StatusUnauthorized || body(rec) != wantUnauthorized {
			t.Errorf("%s without session: %d %s", c.name, rec.Code, body(rec))
		}
		if c.user == "" {
			continue
		}
		c.call.user = c.user
		rec = s.do(t, c.call)
		if rec.Code != http.StatusForbidden || body(rec) != wantForbidden {
			t.Errorf("%s as %s: %d %s", c.name, c.user, rec.Code, body(rec))
		}
	}
	// the list takes `operators` or `master`: safety has the first, maintenance the second
	for _, u := range []string{"safety", "maintenance"} {
		if rec := s.do(t, call{method: http.MethodGet, path: "/api/operators", user: u}); rec.Code != http.StatusOK {
			t.Errorf("list as %s: %d %s", u, rec.Code, body(rec))
		}
	}
}

// TestList: every operator with the old key order, active first, then crew and id; the roster units and the times.
func TestList(t *testing.T) {
	s := newSrv(t)
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-102', 'M-DT', 'dump_truck'), ('DT-101', 'M-DT', 'dump_truck')`,
		`INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES ('DT-102', 'A', 'OPR-1001'), ('DT-101', 'B', 'OPR-1001')`,
		`UPDATE operator SET photo = '\x01', photo_mime = 'image/png', photo_updated_at = '2026-11-13T01:00:00.789Z' WHERE id = 'OPR-1002'`,
		`INSERT INTO audit_log (ts, actor, action, entity, entity_id) VALUES ('2026-11-14T02:03:04.5Z', 'x', 'operator_profile_update', 'operator', 'OPR-1001')`,
	} {
		if _, err := s.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	rec := s.do(t, call{method: http.MethodGet, path: "/api/operators", user: "admin"})
	check(t, rec, http.StatusOK, `{"data":[`+
		`{"id":"OPR-1001","name":"Agus","employeeNo":"BKA-1001","crew":"A","role":"operator","title":"Operator DT","isActive":true,"units":"DT-101, DT-102","photoUpdatedAt":null,"updatedAt":"2026-11-14T02:03:04.500Z"},`+
		`{"id":"OPR-1002","name":"Budi","employeeNo":null,"crew":"B","role":"operator","title":null,"isActive":true,"units":null,"photoUpdatedAt":"2026-11-13T01:00:00.789Z","updatedAt":"2026-11-13T01:00:00.789Z"},`+
		`{"id":"OPR-1003","name":"Citra","employeeNo":"BKA-1003","crew":"A","role":"operator","title":null,"isActive":false,"units":null,"photoUpdatedAt":null,"updatedAt":null}]}`)
}

// TestUpdateProfile: the trimmed name and the trimmed upper-case NIK are saved with an audit row; null clears the NIK.
func TestUpdateProfile(t *testing.T) {
	s := newSrv(t)
	check(t, s.do(t, patch("admin", "opr-1002", `{"name":"  Budi S  ","employeeNo":" bka-2002 "}`)), http.StatusOK, `{"data":{"id":"OPR-1002"}}`)
	var name, nik string
	if err := s.pool.QueryRow(t.Context(), `SELECT full_name, employee_no FROM operator WHERE id = 'OPR-1002'`).Scan(&name, &nik); err != nil {
		t.Fatal(err)
	}
	if name != "Budi S" || nik != "BKA-2002" {
		t.Errorf("saved %q %q", name, nik)
	}
	check(t, s.do(t, patch("admin", "OPR-1002", `{"name":"Budi","employeeNo":null}`)), http.StatusOK, `{"data":{"id":"OPR-1002"}}`)
	var data string
	var isNull bool
	if err := s.pool.QueryRow(t.Context(), `SELECT employee_no IS NULL FROM operator WHERE id = 'OPR-1002'`).Scan(&isNull); err != nil || !isNull {
		t.Errorf("NIK not cleared: %v", err)
	}
	if err := s.pool.QueryRow(t.Context(), `SELECT data::text FROM audit_log WHERE action = 'operator_profile_update' ORDER BY id DESC LIMIT 1`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if want := `{"name": "Budi", "employeeNo": null}`; data != want {
		t.Errorf("audit data %s, want %s", data, want)
	}
}

// The NIK of another operator is 409 NIK_TAKEN, in both languages; the same NIK on the same operator is fine; an unknown
// operator is 404 first.
func TestUpdateProfileNikTaken(t *testing.T) {
	s := newSrv(t)
	check(t, s.do(t, patch("admin", "OPR-1002", `{"name":"Budi","employeeNo":"BKA-1001"}`)), http.StatusConflict,
		`{"error":{"code":"NIK_TAKEN","message":"NIK BKA-1001 sudah dipakai operator lain. Cek lagi NIK-nya."}}`)
	check(t, s.do(t, call{
		method: http.MethodPatch, path: "/api/operators/OPR-1002", user: "admin", body: []byte(`{"name":"Budi","employeeNo":"bka-1001"}`),
		header: map[string]string{"Content-Type": "application/json", "Cookie": "fms_lang=en"},
	}), http.StatusConflict,
		`{"error":{"code":"NIK_TAKEN","message":"Employee no. BKA-1001 is already used by another operator. Check the number again."}}`)
	check(t, s.do(t, patch("admin", "OPR-1001", `{"name":"Agus 2","employeeNo":"BKA-1001"}`)), http.StatusOK, `{"data":{"id":"OPR-1001"}}`)
	check(t, s.do(t, patch("admin", "OPR-9999", `{"name":"Budi","employeeNo":"BKA-1001"}`)), http.StatusNotFound,
		`{"error":{"code":"NOT_FOUND","message":"Operator OPR-9999 tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`)
	var n int
	if err := s.pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE entity_id = 'OPR-1002'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a refused save left %d audit rows (%v)", n, err)
	}
}

// TestUpdateProfileValidation: the first zod issue in key order (name, then employeeNo), with the custom texts.
func TestUpdateProfileValidation(t *testing.T) {
	s := newSrv(t)
	v := func(where, text string) string {
		return `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid` + where + `: ` + text + `."}}`
	}
	for _, c := range []struct {
		name, payload, want string
	}{
		{"missing name", `{"employeeNo":null}`, v(" (name)", "Input tidak valid: diharapkan string, diterima undefined")},
		{"name type", `{"name":5,"employeeNo":null}`, v(" (name)", "Input tidak valid: diharapkan string, diterima number")},
		{"name short", `{"name":" a ","employeeNo":null}`, v(" (name)", "Nama minimal 2 huruf.")},
		{"name blank", `{"name":"   ","employeeNo":null}`, v(" (name)", "Nama minimal 2 huruf.")},
		{"name long", `{"name":"` + strings.Repeat("a", 81) + `","employeeNo":null}`, v(" (name)", "Terlalu panjang.")},
		{"missing nik", `{"name":"Budi"}`, v(" (employeeNo)", "Input tidak valid: diharapkan string, diterima undefined")},
		{"nik type", `{"name":"Budi","employeeNo":5}`, v(" (employeeNo)", "Input tidak valid: diharapkan string, diterima number")},
		{"nik empty", `{"name":"Budi","employeeNo":""}`, v(" (employeeNo)", "NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803.")},
		{"nik short", `{"name":"Budi","employeeNo":"AB1"}`, v(" (employeeNo)", "NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803.")},
		{"nik chars", `{"name":"Budi","employeeNo":"AB 12"}`, v(" (employeeNo)", "NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803.")},
		{"body array", `[]`, v("", "Input tidak valid: diharapkan object, diterima array")},
		{"body null", `null`, v("", "Input tidak valid: diharapkan object, diterima null")},
	} {
		rec := s.do(t, patch("admin", "OPR-1002", c.payload))
		if rec.Code != http.StatusBadRequest || body(rec) != c.want {
			t.Errorf("%s: got %d %s\nwant 400 %s", c.name, rec.Code, body(rec), c.want)
		}
	}
	check(t, s.do(t, patch("admin", "OPR-1002", `{`)), http.StatusBadRequest,
		`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
	check(t, s.do(t, patch("admin", "OPR-1002", ``)), http.StatusBadRequest,
		`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
	check(t, s.do(t, patch("admin", "OPR-1002", `{"name":"a","employeeNo":null}`)), http.StatusBadRequest,
		v(" (name)", "Nama minimal 2 huruf."))
	// English: custom messages come from the dictionary
	rec := s.do(t, call{
		method: http.MethodPatch, path: "/api/operators/OPR-1002", user: "admin", body: []byte(`{"name":"a","employeeNo":null}`),
		header: map[string]string{"Content-Type": "application/json", "Cookie": "fms_lang=en"},
	})
	check(t, rec, http.StatusBadRequest, `{"error":{"code":"VALIDATION","message":"The submitted data is not valid (name): Name of at least 2 characters.."}}`)
}
