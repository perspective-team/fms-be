package haulplan

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const simNow = "2026-12-24T04:00:00.000Z"

type env struct {
	pool *pgxpool.Pool
	h    http.Handler
	tok  map[string]string
}

// serve is the haul plan routes of one site with a session per user.
func serve(t *testing.T, pool *pgxpool.Pool, users ...string) *env {
	t.Helper()
	rdb := testenv.Redis(t)
	rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simNow)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), realtime.KeySimClock) })
	store := authtest.Store(t, pool, rdb)
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterRoutes(api, NewHandler(NewService(pool, rdb)), store)
	e := &env{pool: pool, h: httpx.Wrap(mux), tok: map[string]string{}}
	for _, u := range users {
		tok, err := authtest.IssueControl(t.Context(), store, u)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[u] = tok
	}
	return e
}

// newEnv has one account per role; dispatcher, manager and owner hold `performance` but not `settings`.
func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	var users []string
	for _, role := range []string{"admin", "dispatcher", "owner", "safety"} {
		mustExec(t, pool, `INSERT INTO test_account (id, full_name, role, password_hash) VALUES ($1, initcap($1), $1, 'x')`, role)
		users = append(users, role)
	}
	return serve(t, pool, users...)
}

func mustExec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) do(t *testing.T, method, path, user, contentType, body, lang string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+e.tok[user])
	}
	if lang != "" {
		req.Header.Set("Cookie", "fms_lang="+lang)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func (e *env) save(t *testing.T, body string) (int, string) {
	t.Helper()
	return e.do(t, http.MethodPost, plansPath, "admin", "application/json", body, "")
}

// form is a multipart body of file (nil: no file part) and group ("": no group part).
func form(t *testing.T, file []byte, group string) (contentType, body string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	if file != nil {
		w, err := mw.CreateFormFile("file", "plan.xlsx")
		setCell(t, err)
		_, err = w.Write(file)
		setCell(t, err)
	}
	if group != "" {
		setCell(t, mw.WriteField("group", group))
	}
	setCell(t, mw.Close())
	return mw.FormDataContentType(), b.String()
}

func want(t *testing.T, name string, code int, got string, wantCode int, wantBody string) {
	t.Helper()
	if code != wantCode || got != wantBody {
		t.Errorf("%s: got %d %s\nwant %d %s", name, code, got, wantCode, wantBody)
	}
}

// Read with `settings` or `performance`, write with `settings`; the owner role never writes. The check runs before the body
// is read.
func TestAccessHaulPlans(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		user      string
		get, post int
	}{
		{"", 401, 401}, {"safety", 403, 403}, {"owner", 200, 403}, {"dispatcher", 200, 403}, {"admin", 200, 400},
	} {
		if code, body := e.do(t, http.MethodGet, plansPath, c.user, "", "", ""); code != c.get {
			t.Errorf("GET %q: %d %s", c.user, code, body)
		}
		for _, p := range []string{plansPath, previewPath} {
			if code, body := e.do(t, http.MethodPost, p, c.user, "application/json", "{", ""); code != c.post {
				t.Errorf("POST %s %q: %d %s", p, c.user, code, body)
			}
		}
	}
	// `settings` alone opens the writes for another role, but never for owner
	mustExec(t, e.pool, `INSERT INTO test_role_access (role_id, access_key) VALUES ('owner', 'settings')`)
	if code, body := e.do(t, http.MethodPost, plansPath, "owner", "application/json", "{", ""); code != http.StatusForbidden {
		t.Errorf("owner with settings: %d %s", code, body)
	}
}

const jan = `{"month":"2026-01","productionTon":100,"reportedTon":90.5,"distanceM":28000,"fuelL":1000,"fuelRatio":0.07,"ewhH":40000,` +
	`"paUnits":null,"uaUnits":82,"rainH":null,"fogH":null,"slipperyH":null}`

func TestSaveAndList(t *testing.T) {
	e := newEnv(t)
	feb := strings.Replace(jan, "2026-01", "2026-02", 1)
	code, got := e.save(t, `{"group":"internal","plans":[`+feb+`,`+jan+`]}`)
	want(t, "save", code, got, 200, `{"data":{"saved":2}}`)
	code, got = e.save(t, `{"group":"external","plans":[`+jan+`]}`)
	want(t, "save external", code, got, 200, `{"data":{"saved":1}}`)
	row := func(group, values string) string {
		return `{"group":"` + group + `",` + strings.Trim(values, "{}") + `,"updatedAt":"` + simNow + `","updatedBy":"Admin"}`
	}
	code, got = e.do(t, http.MethodGet, plansPath, "dispatcher", "", "", "")
	want(t, "list", code, got, 200, `{"data":[`+row("internal", jan)+`,`+row("internal", feb)+`,`+row("external", jan)+`]}`)

	// the same month is replaced, an empty (here: left out) actual keeps the stored one, the other group stays
	again := `{"month":"2026-01","productionTon":7,"distanceM":null,"fuelL":null,"fuelRatio":null,"ewhH":null,"paUnits":null,` +
		`"uaUnits":null,"rainH":1,"fogH":2,"slipperyH":3}`
	code, got = e.save(t, `{"group":"internal","plans":[`+again+`]}`)
	want(t, "save again", code, got, 200, `{"data":{"saved":1}}`)
	_, got = e.do(t, http.MethodGet, plansPath, "admin", "", "", "")
	changed := `{"month":"2026-01","productionTon":7,"reportedTon":90.5,"distanceM":null,"fuelL":null,"fuelRatio":null,"ewhH":null,` +
		`"paUnits":null,"uaUnits":null,"rainH":1,"fogH":2,"slipperyH":3}`
	if w := `{"data":[` + row("internal", changed) + `,` + row("internal", feb) + `,` + row("external", jan) + `]}`; got != w {
		t.Errorf("after replace\n got %s\nwant %s", got, w)
	}

	var n int
	var ok bool
	err := e.pool.QueryRow(t.Context(), `SELECT count(*), bool_or(data->'before'->0->>'productionTon' = '100' AND data->'before'->0->>'group' = 'internal'
	    AND NOT data->'before'->0 ? 'updatedAt' AND data->'after'->0->>'productionTon' = '7' AND data->'after'->0->'reportedTon' = 'null')
	  FROM audit_log WHERE action = 'haul_plan_import' AND entity = 'haul_plan' AND actor = 'admin'`).Scan(&n, &ok)
	if err != nil || n != 3 || !ok {
		t.Errorf("audit rows %d, old and new plan kept %v, err %v", n, ok, err)
	}
}

func TestSaveBadBodies(t *testing.T) {
	e := newEnv(t)
	item := func(from, to string) string {
		return `{"group":"internal","plans":[` + strings.Replace(jan, from, to, 1) + `]}`
	}
	many := make([]string, maxPlans+1)
	for i := range many {
		many[i] = strings.Replace(jan, "2026-01", fmt.Sprintf("20%02d-%02d", 10+i/12, i%12+1), 1)
	}
	oneOf := `Pilihan tidak valid: diharapkan salah satu dari \"internal\"|\"external\"`
	for body, msg := range map[string]string{
		`[1]`:                             `: Input tidak valid: diharapkan object, diterima array`,
		`{}`:                              ` (group): ` + oneOf,
		`{"group":"x","plans":[]}`:        ` (group): ` + oneOf,
		`{"group":"internal"}`:            ` (plans): Input tidak valid: diharapkan array, diterima undefined`,
		`{"group":"internal","plans":{}}`: ` (plans): Input tidak valid: diharapkan array, diterima object`,
		`{"group":"internal","plans":[]}`: ` (plans): Tidak ada plan untuk diimport.`,
		`{"group":"internal","plans":[` + strings.Join(many, ",") + `]}`: ` (plans): Terlalu besar: diharapkan array memiliki <=200 item`,
		`{"group":"internal","plans":[` + jan + `,` + jan + `]}`:         ` (plans): Ada bulan yang dobel.`,
		`{"group":"internal","plans":[5]}`:                               ` (plans.0): Input tidak valid: diharapkan object, diterima number`,
		item(`"2026-01"`, `"Jan-26"`):                                    ` (plans.0.month): String tidak valid: harus sesuai pola /^20\\d{2}-(0[1-9]|1[0-2])$/`,
		item(`"month":"2026-01",`, ``):                                   ` (plans.0.month): Input tidak valid: diharapkan string, diterima undefined`,
		item(`100`, `null`):                                              ` (plans.0.productionTon): Input tidak valid: diharapkan number, diterima null`,
		item(`100`, `-1`):                                                ` (plans.0.productionTon): Terlalu kecil: diharapkan number menjadi >=0`,
		item(`100`, `2e11`):                                              ` (plans.0.productionTon): Terlalu besar: diharapkan number menjadi <=100000000000`,
		item(`28000`, `"a"`):                                             ` (plans.0.distanceM): Input tidak valid: diharapkan number, diterima string`,
		item(`"distanceM":28000,`, ``):                                   ` (plans.0.distanceM): Input tidak valid: diharapkan number, diterima undefined`,
	} {
		code, got := e.save(t, body)
		want(t, body[:min(len(body), 60)], code, got, 400, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid`+msg+`."}}`)
	}
	for _, body := range []string{"", "{nope"} {
		code, got := e.save(t, body)
		want(t, "not JSON", code, got, 400, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
	}
	code, got := e.do(t, http.MethodPost, plansPath, "admin", "application/json", `{"group":"internal","plans":{}}`, "en")
	want(t, "english", code, got, 400, `{"error":{"code":"VALIDATION","message":"The submitted data is not valid (plans): Invalid input: expected array, received undefined."}}`)
}

func TestPreview(t *testing.T) {
	e := newEnv(t)
	upload := func(file []byte, group string) (int, string) {
		ct, body := form(t, file, group)
		return e.do(t, http.MethodPost, previewPath, "admin", ct, body, "")
	}
	noFile := `{"error":{"code":"BAD_REQUEST","message":"Pilih file Excel dulu."}}`
	code, got := upload(nil, "internal")
	want(t, "no file", code, got, 400, noFile)
	code, got = e.do(t, http.MethodPost, previewPath, "admin", "", "", "")
	want(t, "no form", code, got, 400, noFile)
	tooBig := `{"error":{"code":"HAUL_PLAN_TOO_BIG","message":"File lebih dari 2 MB."}}`
	code, got = upload(make([]byte, fileMaxBytes+1), "x") // the size is checked before the group
	want(t, "too big", code, got, 413, tooBig)
	badGroup := `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Pilihan tidak valid: diharapkan salah satu dari \"internal\"|\"external\"."}}`
	for _, g := range []string{"", "x"} {
		code, got = upload([]byte("x"), g)
		want(t, "group "+g, code, got, 400, badGroup)
	}
	for _, f := range [][]byte{[]byte("bukan excel"), zipBomb(t)} {
		code, got = upload(f, "internal")
		want(t, "bad file", code, got, 400, `{"error":{"code":"HAUL_PLAN_FILE","message":"File bukan Excel (.xlsx) yang valid. Simpan ulang sebagai .xlsx lalu coba lagi."}}`)
	}

	code, got = upload(book(t, nil, head, planRow("Jan-26", 100.004, 0.07), planRow("Foo", 1, 0.07), planRow("Q1 - 26", 1, 0.07)), "internal")
	want(t, "preview", code, got, 200, `{"data":{"group":"internal","rows":[{"n":2,"label":"Jan-26","plan":{"group":"internal","month":"2026-01","productionTon":100,`+
		`"reportedTon":1,"distanceM":28000,"fuelL":1000,"fuelRatio":0.07,"ewhH":40000,"paUnits":null,"uaUnits":82,"rainH":null,"fogH":null,"slipperyH":null},`+
		`"status":"new","errors":[],"warnings":[]},{"n":3,"label":"Foo","plan":null,"status":"error","errors":["Bulan Foo tidak dikenal. Tulis sebagai teks seperti Jan-26."],"warnings":[]}],`+
		`"skipped":["Q1 - 26"]}}`)
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM haul_plan`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a preview wrote %d plans (err %v)", n, err)
	}
}

// Another site has its own plans, and an account without a role there gets nothing from it.
func TestSiteIsolation(t *testing.T) {
	a := newEnv(t)
	other := migratetest.AddSite(t, a.pool, "wbn")
	b := serve(t, other)
	if code, got := a.save(t, `{"group":"internal","plans":[`+jan+`]}`); code != 200 {
		t.Fatalf("%d %s", code, got)
	}
	var n int
	if err := other.QueryRow(t.Context(), `SELECT count(*) FROM haul_plan`).Scan(&n); err != nil || n != 0 {
		t.Errorf("site wbn has %d plans (err %v)", n, err)
	}
	b.tok = a.tok
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if code, got := b.do(t, m, plansPath, "admin", "", "", ""); code < 400 || strings.Contains(got, "2026-01") {
			t.Errorf("%s with a login of site bka on wbn: %d %s", m, code, got)
		}
	}
}

func TestResponseTypesEncodeLikeJS(t *testing.T) {
	for _, v := range []any{HaulPlansOutput{}, HaulPlanPreviewOutput{}, auditData{}} {
		jsjson.CheckType(t, reflect.TypeOf(v))
	}
}
