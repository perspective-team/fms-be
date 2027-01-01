package corrective

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	simNow          = "2026-12-05T02:00:00Z" // 10.00 WITA
	pathAll         = "/api/corrective-actions"
	bad             = "Data yang dikirim tidak valid"
	badEN           = "The submitted data is not valid"
	notJSON         = "Body permintaan bukan JSON yang valid."
	wantUnauthorize = "Sesi berakhir. Silakan masuk lagi."
	wantForbid      = "Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."
)

type httpEnv struct {
	*svcEnv
	h      http.Handler
	tokens map[string]string
}

// newHTTP serves the three routes behind the real access middleware and the site state, like cmd/api, on the fake problems.
func newHTTP(t *testing.T) *httpEnv {
	t.Helper()
	e := newSvcEnv(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	rdb.Del(ctx, realtime.KeySimClock)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeySimClock) })
	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", simNow).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES
	   ('safety1', 'Dewi', 'safety', 'x'), ('maint1', 'Yoga', 'maintenance', 'x'), ('dispatcher1', 'Rizky', 'dispatcher', 'x')`); err != nil {
		t.Fatal(err)
	}
	store := authtest.Store(t, e.pool, rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, rdb)))
	RegisterRoutes(api, NewHandler(e.svc, rdb), store)
	h := &httpEnv{svcEnv: e, h: httpx.Wrap(mux), tokens: map[string]string{}}
	for _, id := range []string{testUser, "safety1", "maint1", "dispatcher1"} {
		tok, err := authtest.IssueControl(ctx, store, id)
		if err != nil {
			t.Fatal(err)
		}
		h.tokens[id] = tok
	}
	return h
}

func (e *httpEnv) do(t *testing.T, method, path, user, body string, en bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tokens[user])
	}
	if en {
		req.Header.Set("Cookie", "fms_lang=en")
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, message string) {
	t.Helper()
	var b struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Errorf("body %s: %v", rec.Body, err)
		return
	}
	if rec.Code != status || b.Error.Code != code || b.Error.Message != message {
		t.Errorf("got %d %s %q\nwant %d %s %q", rec.Code, b.Error.Code, b.Error.Message, status, code, message)
	}
}

// requireAccess('performance') runs first on all three routes: no session is 401, a role without `performance` (safety,
// and maintenance cut down to the old `overview` key) is 403, also with a body or id that would fail (never a 400); the
// roles with the key reach the handler.
func TestAccessCorrective(t *testing.T) {
	e := newHTTP(t)
	for _, q := range []string{
		`DELETE FROM test_role_access WHERE role_id IN ('safety', 'maintenance') AND access_key = 'performance'`,
		`INSERT INTO test_role_access (role_id, access_key) VALUES ('maintenance', 'overview') ON CONFLICT DO NOTHING`,
	} {
		if _, err := e.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, pathAll, ""},
		{http.MethodPost, pathAll, "nope"},
		{http.MethodPatch, pathAll + "/abc", "nope"},
		{http.MethodPatch, pathAll + "/1", `{"status":"done"}`},
	} {
		wantError(t, e.do(t, c.method, c.path, "", c.body, false), http.StatusUnauthorized, "UNAUTHORIZED", wantUnauthorize)
		for _, u := range []string{"safety1", "maint1"} {
			wantError(t, e.do(t, c.method, c.path, u, c.body, false), http.StatusForbidden, "FORBIDDEN", wantForbid)
		}
	}
	for _, u := range []string{testUser, "dispatcher1"} {
		if rec := e.do(t, http.MethodGet, pathAll, u, "", false); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"data":[]}` {
			t.Errorf("list for %s = %d %s", u, rec.Code, rec.Body)
		}
	}
}

const okBody = `"problemKey":"dc:D01","title":"Judul ok","pic":"Budi","dueDate":"2026-12-20"`

// actionCreateSchema: the first zod issue, in zod's words and its own messages, in both languages.
func TestCreateValidation(t *testing.T) {
	e := newHTTP(t)
	long := func(n int) string { return strings.Repeat("x", n) }
	const (
		periodID = `Pilihan tidak valid: diharapkan salah satu dari "shift"|"today"|"7d"|"30d"|"mtd"|"custom"`
		periodEN = `Invalid option: expected one of "shift"|"today"|"7d"|"30d"|"mtd"|"custom"`
		undefID  = "Input tidak valid: diharapkan string, diterima undefined"
		undefEN  = "Invalid input: expected string, received undefined"
		isoEN    = "Invalid ISO date"
		rangeID  = "Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"
		rangeEN  = "Custom period is at most 92 days, and the end date cannot be before the start date"
		atID     = "Waktu akhir harus setelah waktu awal, maksimal 92 hari"
		atEN     = "End time must be after start time, at most 92 days"
	)
	typeID := func(got string) string { return "Input tidak valid: diharapkan string, diterima " + got }
	obj := func(rest ...string) string { return "{" + okBody + "," + strings.Join(rest, ",") + "}" }
	without := func(key string) string { // the valid body without one key
		fields := map[string]string{"problemKey": `"dc:D01"`, "title": `"Judul ok"`, "pic": `"Budi"`, "dueDate": `"2026-12-20"`}
		delete(fields, key)
		var parts []string
		for k, v := range fields {
			parts = append(parts, `"`+k+`":`+v)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	for _, c := range []struct{ name, body, where, id, en string }{
		{"null", `null`, "", "Input tidak valid: diharapkan object, diterima null", "Invalid input: expected object, received undefined"},
		{"array", `[]`, "", "Input tidak valid: diharapkan object, diterima array", "Invalid input: expected object, received undefined"},
		{"number", `5`, "", "Input tidak valid: diharapkan object, diterima number", "Invalid input: expected object, received undefined"},
		{"string", `"x"`, "", "Input tidak valid: diharapkan object, diterima string", "Invalid input: expected object, received undefined"},
		{"period number", obj(`"period":5`), " (period)", periodID, periodEN},
		{"period null", obj(`"period":null`), " (period)", periodID, periodEN},
		{"period word", obj(`"period":"x"`), " (period)", periodID, periodEN},
		{"from number", obj(`"from":5`), " (from)", typeID("number"), undefEN},
		{"from null", obj(`"from":null`), " (from)", typeID("null"), undefEN},
		{"from date", obj(`"from":"2026-02-30"`), " (from)", "tanggal format ISO tidak valid", isoEN},
		{"from empty", obj(`"from":""`), " (from)", "tanggal format ISO tidak valid", isoEN},
		{"to date", obj(`"to":"abc"`), " (to)", "tanggal format ISO tidak valid", isoEN},
		{"fromAt null", obj(`"fromAt":null`), " (fromAt)", typeID("null"), undefEN},
		{"fromAt date", obj(`"fromAt":"2026-12-01","to":"2026-12-01"`), " (fromAt)", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"toAt no offset", obj(`"toAt":"2026-12-01T00:00:00"`), " (toAt)", "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime"},
		{"problem missing", without("problemKey"), " (problemKey)", undefID, undefEN},
		{"problem number", `{"problemKey":5,"title":"Judul ok","pic":"Budi","dueDate":"2026-12-20"}`, " (problemKey)", typeID("number"), undefEN},
		{"problem pattern", `{"problemKey":"dc:d01","title":"Judul ok","pic":"Budi","dueDate":"2026-12-20"}`, " (problemKey)", "Kendala tidak dikenal", "Unknown problem"},
		{"title missing", without("title"), " (title)", undefID, undefEN},
		{"title number", `{"problemKey":"dc:D01","title":5,"pic":"Budi","dueDate":"2026-12-20"}`, " (title)", typeID("number"), undefEN},
		{"title short", `{"problemKey":"dc:D01","title":" ab ","pic":"Budi","dueDate":"2026-12-20"}`, " (title)", "Judul minimal 3 huruf", "Title needs at least 3 characters"},
		{"title long", `{"problemKey":"dc:D01","title":"` + long(121) + `","pic":"Budi","dueDate":"2026-12-20"}`, " (title)", "Judul maksimal 120 huruf", "Title can have at most 120 characters"},
		{"description null", obj(`"description":null`), " (description)", typeID("null"), undefEN},
		{"description number", obj(`"description":5`), " (description)", typeID("number"), undefEN},
		{"description long", obj(`"description":"` + long(1001) + `"`), " (description)", "Deskripsi maksimal 1000 huruf", "Description can have at most 1000 characters"},
		{"pic missing", without("pic"), " (pic)", undefID, undefEN},
		{"pic short", `{"problemKey":"dc:D01","title":"Judul ok","pic":" a ","dueDate":"2026-12-20"}`, " (pic)", "PIC minimal 2 huruf", "PIC needs at least 2 characters"},
		{"pic long", `{"problemKey":"dc:D01","title":"Judul ok","pic":"` + long(81) + `","dueDate":"2026-12-20"}`, " (pic)", "PIC maksimal 80 huruf", "PIC can have at most 80 characters"},
		{"due missing", without("dueDate"), " (dueDate)", "Tanggal jatuh tempo tidak valid", "The due date is not valid"},
		{"due number", `{"problemKey":"dc:D01","title":"Judul ok","pic":"Budi","dueDate":5}`, " (dueDate)", "Tanggal jatuh tempo tidak valid", "The due date is not valid"},
		{"due month", `{"problemKey":"dc:D01","title":"Judul ok","pic":"Budi","dueDate":"2026-13-01"}`, " (dueDate)", "Tanggal jatuh tempo tidak valid", "The due date is not valid"},
		{"due datetime", `{"problemKey":"dc:D01","title":"Judul ok","pic":"Budi","dueDate":"2026-12-20T00:00:00Z"}`, " (dueDate)", "Tanggal jatuh tempo tidak valid", "The due date is not valid"},
		{"range reversed", obj(`"period":"custom","from":"2026-12-10","to":"2026-12-01"`), " (to)", rangeID, rangeEN},
		{"range without from", obj(`"period":"custom","to":"2026-12-01"`), " (to)", rangeID, rangeEN},
		{"range 92 days", obj(`"period":"custom","from":"2026-01-01","to":"2026-04-03"`), " (to)", rangeID, rangeEN},
		{"fromAt alone", obj(`"fromAt":"2026-12-01T00:00:00Z"`), " (toAt)", atID, atEN},
		{"times reversed", obj(`"period":"custom","fromAt":"2026-12-02T00:00:00Z","toAt":"2026-12-01T00:00:00Z"`), " (toAt)", atID, atEN},
		// the refine runs after the fields: a bad title wins over a bad range
		{"field before range", `{"problemKey":"dc:D01","title":"a","pic":"Budi","dueDate":"2026-12-20","period":"custom","to":"2026-12-01"}`, " (title)", "Judul minimal 3 huruf", "Title needs at least 3 characters"},
	} {
		wantError(t, e.do(t, http.MethodPost, pathAll, testUser, c.body, false), http.StatusBadRequest, "VALIDATION", bad+c.where+": "+c.id+".")
		wantError(t, e.do(t, http.MethodPost, pathAll, testUser, c.body, true), http.StatusBadRequest, "VALIDATION", badEN+c.where+": "+c.en+".")
	}
	// a body that is not JSON, or empty, is the 400 of parseJson
	for _, body := range []string{"nope", "", "{"} {
		wantError(t, e.do(t, http.MethodPost, pathAll, testUser, body, false), http.StatusBadRequest, "BAD_REQUEST", notJSON)
	}
	if n := len(e.fake.calls); n != 0 {
		t.Errorf("%d report queries for refused bodies", n)
	}
}

// actionPatchSchema and the id: the id is read before the body, a bad id wins over a body that is empty or not JSON; at least
// one key; each key as in create (null is not "not sent").
func TestUpdateValidation(t *testing.T) {
	e := newHTTP(t)
	a := e.create(t)
	path := pathAll + "/" + strconv.FormatInt(a.ID, 10)
	const (
		undefID  = "Input tidak valid: diharapkan string, diterima "
		undefEN  = "Invalid input: expected string, received undefined"
		statusID = `Pilihan tidak valid: diharapkan salah satu dari "open"|"in_progress"|"done"`
		statusEN = `Invalid option: expected one of "open"|"in_progress"|"done"`
		dueID    = "Tanggal jatuh tempo tidak valid"
		dueEN    = "The due date is not valid"
	)
	for _, c := range []struct{ name, body, where, id, en string }{
		{"null", `null`, "", "Input tidak valid: diharapkan object, diterima null", "Invalid input: expected object, received undefined"},
		{"array", `[]`, "", "Input tidak valid: diharapkan object, diterima array", "Invalid input: expected object, received undefined"},
		{"empty object", `{}`, "", "Tidak ada yang diubah", "Nothing was changed"},
		{"unknown keys only", `{"foo":1}`, "", "Tidak ada yang diubah", "Nothing was changed"},
		{"title null", `{"title":null}`, " (title)", undefID + "null", undefEN},
		{"title number", `{"title":5}`, " (title)", undefID + "number", undefEN},
		{"title short", `{"title":"a"}`, " (title)", "Judul minimal 3 huruf", "Title needs at least 3 characters"},
		{"description long", `{"description":"` + strings.Repeat("x", 1001) + `"}`, " (description)", "Deskripsi maksimal 1000 huruf", "Description can have at most 1000 characters"},
		{"pic short", `{"pic":"a"}`, " (pic)", "PIC minimal 2 huruf", "PIC needs at least 2 characters"},
		{"due bad", `{"dueDate":"x"}`, " (dueDate)", dueID, dueEN},
		{"due number", `{"dueDate":5}`, " (dueDate)", dueID, dueEN},
		{"due null", `{"dueDate":null}`, " (dueDate)", dueID, dueEN},
		{"status word", `{"status":"x"}`, " (status)", statusID, statusEN},
		{"status number", `{"status":5}`, " (status)", statusID, statusEN},
		{"status null", `{"status":null}`, " (status)", statusID, statusEN},
		// keys are checked in schema order: title before status, whatever the order in the body
		{"order", `{"status":"x","title":"a"}`, " (title)", "Judul minimal 3 huruf", "Title needs at least 3 characters"},
	} {
		wantError(t, e.do(t, http.MethodPatch, path, testUser, c.body, false), http.StatusBadRequest, "VALIDATION", bad+c.where+": "+c.id+".")
		wantError(t, e.do(t, http.MethodPatch, path, testUser, c.body, true), http.StatusBadRequest, "VALIDATION", badEN+c.where+": "+c.en+".")
	}
	for _, body := range []string{"nope", ""} {
		wantError(t, e.do(t, http.MethodPatch, path, testUser, body, false), http.StatusBadRequest, "BAD_REQUEST", notJSON)
	}
	// the id first, also over a body that is empty or not JSON
	for _, c := range []struct{ id, msgID, msgEN string }{
		{"abc", "Input tidak valid: diharapkan number, diterima NaN", "Invalid input: expected number, received undefined"},
		{"0", "Terlalu kecil: diharapkan number menjadi >0", "Too small: expected number to be >0"},
		{"1.5", "Input tidak valid: diharapkan int, diterima number", "Invalid input: expected int, received undefined"},
	} {
		for _, body := range []string{`{"status":"done"}`, "nope", ""} {
			wantError(t, e.do(t, http.MethodPatch, pathAll+"/"+c.id, testUser, body, false), http.StatusBadRequest, "VALIDATION", bad+": "+c.msgID+".")
			wantError(t, e.do(t, http.MethodPatch, pathAll+"/"+c.id, testUser, body, true), http.StatusBadRequest, "VALIDATION", badEN+": "+c.msgEN+".")
		}
	}
	wantError(t, e.do(t, http.MethodPatch, pathAll+"/999999", testUser, `{"status":"done"}`, false), http.StatusNotFound, "NOT_FOUND",
		"Tindakan perbaikan #999999 tidak ditemukan. Muat ulang halaman lalu coba lagi.")
	wantError(t, e.do(t, http.MethodPatch, pathAll+"/999999", testUser, `{"status":"done"}`, true), http.StatusNotFound, "NOT_FOUND",
		"Corrective action #999999 not found. Reload the page, then try again.")
	repo := repository{e.pool}
	if r, _ := repo.find(t.Context(), a.ID); r.Status != "open" || r.Title != "Tambah loader cadangan" {
		t.Errorf("a refused patch changed the row: %+v", r)
	}
}

// create answers 201 with the old object in the old key order: the baseline is worked out from the period (here `today`:
// 06.00 to 10.00 WITA, 4 hours, 3 hours of the problem), the description "" is null, the title and PIC are trimmed.
func TestCorrectiveRoutes(t *testing.T) {
	e := newHTTP(t)
	rec := e.do(t, http.MethodPost, pathAll, testUser, `{"problemKey":"dc:D01","title":"  Tambah loader cadangan ","description":"","pic":" Budi ","dueDate":"2026-12-20","extra":1}`, false)
	want := `{"data":{"id":1,"problemKey":"dc:D01","problemLabel":"Antri muat","title":"Tambah loader cadangan","description":null,"pic":"Budi",` +
		`"dueDate":"2026-12-20","status":"open","createdByName":"Manager","createdAt":"2026-12-05T02:00:00.000Z","updatedAt":"2026-12-05T02:00:00.000Z",` +
		`"doneAt":null,"baselineHours":3,"baselineWindowH":4,"afterHours":0,"afterWindowH":0,` +
		`"improvement":{"beforePerDay":18,"afterPerDay":null,"deltaPct":null,"better":null}}}`
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusCreated || got != want {
		t.Errorf("create\n got %d %s\nwant 201 %s", rec.Code, got, want)
	}
	// patch: the sent fields only; done at the clock; the answer is the whole object
	rec = e.do(t, http.MethodPatch, pathAll+"/1", "dispatcher1", `{"status":"done","pic":"Sari"}`, false)
	var got struct {
		Data struct {
			PIC       string `json:"pic"`
			Status    string
			Title     string
			DoneAt    string
			UpdatedAt string
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("patch = %d %s (%v)", rec.Code, rec.Body, err)
	}
	if got.Data.PIC != "Sari" || got.Data.Status != "done" || got.Data.Title != "Tambah loader cadangan" || got.Data.DoneAt != "2026-12-05T02:00:00.000Z" {
		t.Errorf("patch answer = %+v", got.Data)
	}
	// list: the finished action; a delay code outside the pareto never gets an action
	if rec := e.do(t, http.MethodGet, pathAll, testUser, "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"done"`) {
		t.Errorf("list = %d %s", rec.Code, rec.Body)
	}
	wantError(t, e.do(t, http.MethodPost, pathAll, testUser, `{"problemKey":"dc:S03","title":"Judul","pic":"Budi","dueDate":"2026-12-20"}`, false),
		http.StatusBadRequest, "BAD_REQUEST", "Kendala tidak dikenal. Muat ulang Performance lalu pilih kendala dari pareto.")
	wantError(t, e.do(t, http.MethodPost, pathAll, testUser, `{"problemKey":"dc:S03","title":"Judul","pic":"Budi","dueDate":"2026-12-20"}`, true),
		http.StatusBadRequest, "BAD_REQUEST", "Unknown problem. Reload Performance, then pick a problem from the pareto.")
}
