package useradmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

// Port of A:modules/users/users.service.test.ts: the real routes, the real session check and the database account
// fms_core. Sites bka and wbn, one account per kind of caller; `dua` has access rows on both.
type env struct {
	h     http.Handler
	svc   *Service
	core  *pgxpool.Pool
	admin *pgxpool.Pool
	store *auth.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	migratetest.AddSite(t, pool, "wbn")
	e := &env{admin: migratetest.Admin(t, pool), store: authtest.Store(t, pool, testenv.Redis(t))}
	e.core = e.store.Core().Pool()
	e.svc = NewService(e.store.Core())
	e.exec(t, `INSERT INTO core.account (id, full_name, password_hash, global_role, is_demo) VALUES
		('dev', 'Dev', 'x', 'developer', false), ('pusat', 'Pusat', 'x', 'central_admin', false),
		('admin-a', 'Admin A', 'x', NULL, false), ('demo', 'Demo', 'x', NULL, true),
		('disp', 'Disp A', 'x', NULL, false), ('lain', 'Orang B', 'x', NULL, false),
		('dua', 'Dua Site', 'x', NULL, false), ('owner', 'Owner A', 'x', NULL, false)`)
	e.exec(t, `INSERT INTO core.account_site (account_id, site_id, role_id, is_active) VALUES
		('admin-a', 'bka', 'admin', true), ('demo', 'bka', 'admin', true), ('disp', 'bka', 'dispatcher', true),
		('lain', 'wbn', 'dispatcher', true), ('dua', 'bka', 'manager', true), ('dua', 'wbn', 'manager', false),
		('owner', 'bka', 'owner', true), ('owner', 'wbn', 'admin', false)`)
	e.exec(t, `INSERT INTO core.app_setting (quick_login_enabled) VALUES (true) ON CONFLICT DO NOTHING`)
	e.exec(t, `UPDATE core.app_setting SET quick_login_enabled = true`)
	mux := http.NewServeMux()
	RegisterRoutes(httpx.NewAPI(mux), NewHandler(e.svc), auth.RequireSession(e.store.Core()))
	e.h = httpx.Wrap(mux)
	return e
}

func (e *env) exec(t *testing.T, sql string) {
	t.Helper()
	if _, err := e.admin.Exec(t.Context(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

type answer struct {
	status int
	header http.Header
	body   string
	Data   struct {
		User              UserAdminRowDTO
		TemporaryPassword string
	}
	Error struct{ Code, Message string }
}

func (e *env) send(t *testing.T, as, method, path, body string) answer {
	t.Helper()
	tok, err := authtest.IssueControl(t.Context(), e.store, as)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	out := answer{status: rec.Code, header: rec.Header(), body: rec.Body.String()}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil && path != "/api/users" {
		t.Fatalf("%s: %v", out.body, err)
	}
	return out
}

func (e *env) list(t *testing.T, as string) (answer, UsersDTO) {
	t.Helper()
	a := e.send(t, as, "GET", "/api/users", "")
	var out struct{ Data UsersDTO }
	if err := json.Unmarshal([]byte(a.body), &out); err != nil {
		t.Fatal(err)
	}
	return a, out.Data
}

func (e *env) create(t *testing.T, as, rest string) answer {
	t.Helper()
	return e.send(t, as, "POST", "/api/users", `{"username":"baru","fullName":"Baru",`+rest+`}`)
}

func (e *env) grant(t *testing.T, as, id, siteID, body string) answer {
	t.Helper()
	return e.send(t, as, "PUT", "/api/users/"+id+"/sites/"+siteID, body)
}

func (e *env) status(t *testing.T, as, id string, on bool) answer {
	t.Helper()
	b, _ := json.Marshal(map[string]bool{"isActive": on})
	return e.send(t, as, "PUT", "/api/users/"+id+"/status", string(b))
}

func (e *env) globalRole(t *testing.T, as, id, value string) answer {
	t.Helper()
	return e.send(t, as, "PUT", "/api/users/"+id+"/global-role", `{"globalRole":`+value+`}`)
}

func (e *env) reset(t *testing.T, as, id string) answer {
	t.Helper()
	return e.send(t, as, "POST", "/api/users/"+id+"/password", "")
}

const (
	safetyAtBka = `"grants":[{"siteId":"bka","roleId":"safety"}]`
	safetyOn    = `{"roleId":"safety","isActive":true}`
)

// everyWrite is each change once, on disp or a new account.
func (e *env) everyWrite(t *testing.T, as string) map[string]answer {
	t.Helper()
	return map[string]answer{
		"create": e.create(t, as, safetyAtBka), "grant": e.grant(t, as, "disp", "bka", safetyOn),
		"status": e.status(t, as, "disp", false), "global role": e.globalRole(t, as, "disp", `"central_admin"`),
		"password": e.reset(t, as, "disp"),
	}
}

// audits is one line per audit row on an account: action, site and data.
func (e *env) audits(t *testing.T) []string {
	t.Helper()
	rows, err := e.admin.Query(t.Context(), `SELECT concat_ws(' ', action, site_id, actor, entity, entity_id, data::text) FROM core.audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// access is one line per access row of an account.
func (e *env) access(t *testing.T, id string) []string {
	t.Helper()
	var out []string
	if err := e.admin.QueryRow(t.Context(), `SELECT coalesce(array_agg(concat_ws(' ', site_id, role_id, is_active) ORDER BY site_id), '{}')
		FROM core.account_site WHERE account_id = $1`, id).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantStatus(t *testing.T, what string, a answer, status int) {
	t.Helper()
	if a.status != status {
		t.Errorf("%s: %d %s, want %d", what, a.status, a.body, status)
	}
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s\n got  %+v\n want %+v", what, got, want)
	}
}

func TestCreate(t *testing.T) {
	e := newEnv(t)
	a := e.send(t, "admin-a", "POST", "/api/users", `{"username":" BARU ","fullName":" Budi S. ","title":"",`+safetyAtBka+`}`)
	pw := a.Data.TemporaryPassword
	if a.status != 201 || a.header.Get("Cache-Control") != "no-store" || !regexp.MustCompile(`^[\w-]{12}$`).MatchString(pw) || strings.Count(a.body, pw) != 1 {
		t.Fatalf("%d %v %s", a.status, a.header, a.body)
	}
	want := `{"data":{"user":{"id":"baru","fullName":"Budi S.","title":null,"isActive":true,"globalRole":null,"isDemo":false,"mustChangePassword":true,` +
		`"grants":[{"siteId":"bka","roleId":"safety","isActive":true}],"otherSites":false,"denied":{"global_role":"developer_only"}},"temporaryPassword":"` + pw + `"}}`
	same(t, "answer", strings.TrimSpace(a.body), want)
	var hash string
	var must bool
	if err := e.admin.QueryRow(t.Context(), `SELECT password_hash, must_change_password FROM core.account WHERE id = 'baru'`).Scan(&hash, &must); err != nil {
		t.Fatal(err)
	}
	if !must || bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) != nil {
		t.Errorf("saved account: must change %v, hash %s", must, hash)
	}
	taken := e.send(t, "admin-a", "POST", "/api/users", `{"username":"lain","fullName":"x",`+safetyAtBka+`}`)
	if taken.status != 409 || taken.Error.Code != "USERNAME_TAKEN" || strings.Contains(taken.body, "wbn") {
		t.Errorf("username of another site: %d %s", taken.status, taken.body)
	}
}

func TestCreateBody(t *testing.T) {
	e := newEnv(t)
	for name, tc := range map[string]struct{ body, want string }{
		"short username":   {`{"username":"ab","fullName":"x",` + safetyAtBka + `}`, "(username): Username harus 3 sampai 32"},
		"space":            {`{"username":"budi s","fullName":"x",` + safetyAtBka + `}`, "(username): Username harus"},
		"slash":            {`{"username":"budi/x","fullName":"x",` + safetyAtBka + `}`, "(username): Username harus"},
		"no username":      {`{"fullName":"x",` + safetyAtBka + `}`, "(username): Input tidak valid: diharapkan string, diterima undefined"},
		"no name":          {`{"username":"budi","fullName":" ",` + safetyAtBka + `}`, "(fullName): Nama wajib diisi"},
		"no access":        {`{"username":"budi","fullName":"x","grants":[]}`, "Pilih minimal satu site"},
		"no grants":        {`{"username":"budi","fullName":"x"}`, "(grants): Input tidak valid: diharapkan array"},
		"global and site":  {`{"username":"budi","fullName":"x","globalRole":"central_admin",` + safetyAtBka + `}`, "tidak butuh akses per site"},
		"site twice":       {`{"username":"budi","fullName":"x","grants":[{"siteId":"bka","roleId":"safety"},{"siteId":"bka","roleId":"manager"}]}`, "Satu site hanya boleh dipilih sekali"},
		"role missing":     {`{"username":"budi","fullName":"x","grants":[{"siteId":"bka"}]}`, "(grants.0.roleId): Input tidak valid"},
		"global role made": {`{"username":"budi","fullName":"x","globalRole":"raja","grants":[]}`, "(globalRole): Pilihan tidak valid"},
	} {
		if a := e.send(t, "dev", "POST", "/api/users", tc.body); a.status != 400 || !strings.Contains(a.Error.Message, tc.want) {
			t.Errorf("%s: %d %s, want %s", name, a.status, a.body, tc.want)
		}
	}
	for name, a := range map[string]answer{
		"empty grant": e.grant(t, "dev", "disp", "bka", `{}`), "new site without a role": e.grant(t, "dev", "disp", "wbn", `{"isActive":true}`),
		"status": e.send(t, "dev", "PUT", "/api/users/disp/status", `{}`), "global role": e.send(t, "dev", "PUT", "/api/users/disp/global-role", `{}`),
	} {
		wantStatus(t, name, a, 400)
	}
	for _, role := range []string{"developer", "central_admin", "c_tidakada"} {
		wantStatus(t, "grant "+role, e.grant(t, "admin-a", "disp", "bka", `{"roleId":"`+role+`","isActive":true}`), 400)
		wantStatus(t, "create "+role, e.create(t, "admin-a", `"grants":[{"siteId":"bka","roleId":"`+role+`"}]`), 400)
	}
	same(t, "audit", e.audits(t), []string{})
	wantStatus(t, "global role, no site", e.create(t, "dev", `"globalRole":"central_admin","grants":[]`), 201)
}

// An admin of one site sees its people only, and nothing that names another site.
func TestListOfSiteAdmin(t *testing.T) { //nolint:cyclop // one answer, many independent assertions
	e := newEnv(t)
	// once of this site, now a developer: the row is still there but the account is not listed
	e.exec(t, `INSERT INTO core.account_site (account_id, site_id, role_id) VALUES ('dev', 'bka', 'dispatcher')`)
	a, d := e.list(t, "admin-a")
	by := map[string]UserAdminRowDTO{}
	var ids []string
	for _, u := range d.Users {
		by[u.ID] = u
		ids = append(ids, u.ID)
	}
	same(t, "accounts by name", ids, []string{"admin-a", "demo", "disp", "dua", "owner"})
	if strings.Contains(a.body, "wbn") || strings.Contains(strings.ToLower(a.body), "hash") {
		t.Errorf("answer names another site or a hash: %s", a.body)
	}
	same(t, "sites", d.Sites, []UserSiteDTO{{ID: "bka", Name: "Site bka"}})
	same(t, "me", d.Me, UserMeDTO{ID: "admin-a", CanEdit: true})
	var roles []string
	for _, r := range d.Roles {
		roles = append(roles, r.ID)
	}
	same(t, "roles", roles, []string{"admin", "owner", "manager", "dispatcher", "safety", "maintenance"})
	code := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for id, want := range map[string][4]string{ // grant, status, reset, global_role
		"dua": {"", "other_site", "other_site", "developer_only"}, "disp": {"", "", "", "developer_only"},
		"admin-a": {"self", "self", "self", "developer_only"},
	} {
		x := by[id].Denied
		if got := [4]string{code(x.Grant), code(x.Status), code(x.Reset), code(x.GlobalRole)}; got != want {
			t.Errorf("denied of %s = %v, want %v", id, got, want)
		}
	}
	if !by["dua"].OtherSites || by["disp"].OtherSites {
		t.Error("otherSites")
	}
	same(t, "grants of dua", by["dua"].Grants, []UserGrantDTO{{SiteID: "bka", RoleID: "manager", IsActive: true}})
}

func TestListOfGlobalRole(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE core.site SET is_active = false WHERE id = 'wbn'`)
	for _, id := range []string{"pusat", "dev"} {
		_, d := e.list(t, id)
		same(t, id+" sites", d.Sites, []UserSiteDTO{{ID: "bka", Name: "Site bka"}})
		if len(d.Users) != 8 {
			t.Errorf("%s sees %d accounts, want 8", id, len(d.Users))
		}
	}
}

// Who is no admin reads and writes nothing; a demo admin may look.
func TestNotAdminAndDemo(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO core.role (id, name, sort, home_key, base_role) VALUES ('c_uji', 'Uji', 99, 'live', 'manager')`)
	if a := e.grant(t, "admin-a", "disp", "bka", `{"roleId":"c_uji"}`); a.status != 200 || a.Data.User.Grants[0].RoleID != "c_uji" {
		t.Fatalf("custom role can be given: %d %s", a.status, a.body)
	}
	before := e.audits(t)
	for _, id := range []string{"disp", "owner"} { // disp has the custom role now
		a, _ := e.list(t, id)
		wantStatus(t, id+" list", a, 403)
	}
	a, d := e.list(t, "demo")
	if a.status != 200 || d.Me.CanEdit || *d.Users[0].Denied.Grant != "demo_actor" || *d.Users[0].Denied.GlobalRole != "demo_actor" {
		t.Errorf("demo list %d %+v", a.status, d)
	}
	for _, id := range []string{"disp", "owner", "demo"} {
		for name, a := range e.everyWrite(t, id) {
			wantStatus(t, id+" "+name, a, 403)
		}
	}
	same(t, "audit", e.audits(t), before)
}

// Another site, a site that does not exist and an account that does not exist read the same.
func TestNotVisible(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO core.account_site (account_id, site_id, role_id) VALUES ('pusat', 'bka', 'dispatcher')`)
	want := e.status(t, "admin-a", "tidak-ada", false)
	wantStatus(t, "no such account", want, 404)
	for name, a := range map[string]answer{
		"other site": e.grant(t, "admin-a", "disp", "wbn", safetyOn), "no such site": e.grant(t, "admin-a", "disp", "zzz", safetyOn),
		"account of another site": e.grant(t, "admin-a", "lain", "bka", safetyOn), "reset there": e.reset(t, "admin-a", "lain"),
		"create there": e.create(t, "admin-a", `"grants":[{"siteId":"wbn","roleId":"safety"}]`),
		"global grant": e.grant(t, "admin-a", "pusat", "bka", safetyOn), "global status": e.status(t, "admin-a", "pusat", false),
		"global role": e.globalRole(t, "admin-a", "pusat", "null"), "global reset": e.reset(t, "admin-a", "pusat"),
		"central admin, no such site": e.grant(t, "pusat", "disp", "zzz", safetyOn), "central admin, no such account": e.status(t, "pusat", "tidak-ada", false),
	} {
		if a.status != 404 || a.Error != want.Error {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
	// a site that is switched off, while the admin still has another one
	e.exec(t, `UPDATE core.site SET is_active = false WHERE id = 'bka'`)
	e.exec(t, `INSERT INTO core.account_site (account_id, site_id, role_id) VALUES ('admin-a', 'wbn', 'admin')`)
	for _, id := range []string{"admin-a", "pusat"} {
		wantStatus(t, id+" grant", e.grant(t, id, "disp", "bka", safetyOn), 404)
		wantStatus(t, id+" create", e.create(t, id, safetyAtBka), 404)
	}
	same(t, "access", e.access(t, "disp"), []string{"bka dispatcher t"})
	same(t, "audit", e.audits(t), []string{})
}

func TestRefusedByState(t *testing.T) {
	e := newEnv(t)
	if a := e.status(t, "admin-a", "dua", false); a.status != 409 || a.Error.Message != "Akun ini juga dipakai di site lain. Minta admin pusat yang mengubahnya." {
		t.Errorf("other site: %d %s", a.status, a.body)
	}
	wantStatus(t, "reset, other site", e.reset(t, "admin-a", "dua"), 409)
	wantStatus(t, "self", e.status(t, "admin-a", "admin-a", false), 409)
	wantStatus(t, "demo", e.reset(t, "admin-a", "demo"), 409)
	wantStatus(t, "developer", e.reset(t, "pusat", "dev"), 403)
	wantStatus(t, "central admin", e.reset(t, "pusat", "dua"), 200)

	// a temporary password opens nothing more; a new role or less access is fine
	e.exec(t, `UPDATE core.account SET must_change_password = true WHERE id = 'disp'`)
	for name, a := range map[string]answer{
		"site": e.grant(t, "dev", "disp", "wbn", `{"roleId":"dispatcher"}`), "global role": e.globalRole(t, "dev", "disp", `"central_admin"`),
	} {
		if a.status != 409 || !strings.HasPrefix(a.Error.Message, "Password akun ini masih sementara") {
			t.Errorf("%s: %d %s", name, a.status, a.body)
		}
	}
	for _, b := range []string{`{"roleId":"safety"}`, `{"isActive":false}`, `{"isActive":true}`} {
		wantStatus(t, b, e.grant(t, "dev", "disp", "bka", b), 200)
	}
	e.exec(t, `UPDATE core.account SET must_change_password = false WHERE id = 'disp'`)
	wantStatus(t, "after the change", e.grant(t, "dev", "disp", "wbn", `{"roleId":"dispatcher"}`), 200)
}

// Only what is sent changes, taken from the row now; saving the same writes nothing.
func TestGrantKeepsWhatIsNotSent(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct{ body, want string }{
		{`{"isActive":false}`, "bka dispatcher f"},
		{`{"isActive":false}`, "bka dispatcher f"},
		{`{"roleId":"safety"}`, "bka safety f"},
		{`{"isActive":true}`, "bka safety t"},
	} {
		wantStatus(t, tc.body, e.grant(t, "admin-a", "disp", "bka", tc.body), 200)
		same(t, tc.body, e.access(t, "disp"), []string{tc.want})
	}
	same(t, "audit", e.audits(t), []string{
		`user_access bka admin-a account disp {"to": {"roleId": "dispatcher", "isActive": false}, "from": {"roleId": "dispatcher", "isActive": true}}`,
		`user_access bka admin-a account disp {"to": {"roleId": "safety", "isActive": false}, "from": {"roleId": "dispatcher", "isActive": false}}`,
		`user_access bka admin-a account disp {"to": {"roleId": "safety", "isActive": true}, "from": {"roleId": "safety", "isActive": false}}`,
	})
}

func TestGlobalRole(t *testing.T) {
	e := newEnv(t)
	wantStatus(t, "none to none", e.globalRole(t, "dev", "disp", "null"), 200)
	same(t, "untouched", e.access(t, "disp"), []string{"bka dispatcher t"})
	same(t, "audit", e.audits(t), []string{})
	for _, role := range []string{"developer", "central_admin"} {
		e.exec(t, `UPDATE core.account_site SET is_active = true WHERE account_id = 'disp'`)
		if a := e.globalRole(t, "dev", "disp", `"`+role+`"`); a.status != 200 || *a.Data.User.GlobalRole != role {
			t.Errorf("give %s: %d %s", role, a.status, a.body)
		}
		if a := e.globalRole(t, "dev", "disp", "null"); a.status != 200 || a.Data.User.GlobalRole != nil {
			t.Errorf("take %s: %d %s", role, a.status, a.body)
		}
		same(t, "every site closed", e.access(t, "disp"), []string{"bka dispatcher f", "wbn dispatcher f"})
	}
}

// A reset ends the session at once; no audit row holds a password or a hash.
func TestResetAndAudit(t *testing.T) {
	e := newEnv(t)
	made := e.create(t, "dev", `"title":"Safety",`+safetyAtBka)
	tok, err := authtest.IssueControl(t.Context(), e.store, "baru")
	if err != nil {
		t.Fatal(err)
	}
	again := e.reset(t, "dev", "baru")
	if again.status != 200 || again.header.Get("Cache-Control") != "no-store" || again.Data.TemporaryPassword == made.Data.TemporaryPassword {
		t.Errorf("reset: %d %s", again.status, again.body)
	}
	if s, err := e.store.Core().Session(t.Context(), tok); s != nil || err != nil {
		t.Errorf("session after the reset = %+v, %v", s, err)
	}
	e.exec(t, `UPDATE core.account SET must_change_password = false WHERE id = 'baru'`) // else its access cannot grow
	wantStatus(t, "grant", e.grant(t, "dev", "baru", "wbn", `{"roleId":"manager","isActive":true}`), 200)
	wantStatus(t, "off", e.status(t, "dev", "baru", false), 200)
	wantStatus(t, "global", e.globalRole(t, "dev", "baru", `"central_admin"`), 200)
	got := e.audits(t)
	same(t, "audit", got, []string{
		`user_create dev account baru {"title": "Safety", "grants": [{"roleId": "safety", "siteId": "bka"}], "fullName": "Baru", "globalRole": null}`,
		`user_password_reset dev account baru {}`,
		`user_access wbn dev account baru {"to": {"roleId": "manager", "isActive": true}, "from": null}`,
		`user_status dev account baru {"to": false, "from": true}`,
		`user_global_role dev account baru {"to": "central_admin", "from": null}`,
	})
	for _, secret := range []string{made.Data.TemporaryPassword, again.Data.TemporaryPassword, "$2"} {
		if strings.Contains(strings.Join(got, ""), secret) {
			t.Errorf("audit holds %q", secret)
		}
	}
}

// The caller is read again inside the transaction, and a change without its audit row does not happen.
func TestCallerReadInsideAndAuditTogether(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `ALTER TABLE core.audit_log ADD CONSTRAINT uji CHECK (action NOT LIKE 'user_%') NOT VALID`)
	for name, a := range e.everyWrite(t, "dev") {
		wantStatus(t, name, a, 500)
	}
	same(t, "access", e.access(t, "disp"), []string{"bka dispatcher t"})
	if acc, err := readAccount(t.Context(), e.core, "baru"); acc != nil || err != nil {
		t.Errorf("account made without audit: %+v, %v", acc, err)
	}
	code := func() apperr.Code {
		_, err := e.svc.SetStatus(t.Context(), "pusat", "disp", false)
		var ae *apperr.Error
		if !errors.As(err, &ae) {
			t.Fatalf("err = %v", err)
		}
		return ae.Code
	}
	e.exec(t, `UPDATE core.account SET must_change_password = true WHERE id = 'pusat'`)
	same(t, "password reset", code(), apperr.CodePasswordChangeRequired)
	e.exec(t, `UPDATE core.account SET is_active = false WHERE id = 'pusat'`)
	same(t, "switched off", code(), apperr.CodeUnauthorized)
}

// Two developers switch each other off at once: one wins, the other is no longer allowed, one stays active.
func TestDevelopersCannotBothGo(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO core.account (id, full_name, password_hash, global_role) VALUES ('dev-b', 'B', 'x', 'developer')`)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// the lock is held until both wait for it, so they do run at once
	tx, err := e.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockAccounts(ctx, tx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for a, b := range map[string]string{"dev": "dev-b", "dev-b": "dev"} {
		go func() { _, err := e.svc.SetStatus(ctx, a, b, false); done <- err }()
	}
	for n := 0; n < 2; time.Sleep(20 * time.Millisecond) {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	errs := []error{<-done, <-done}
	i := slices.IndexFunc(errs, func(err error) bool { return errors.As(err, &ae) })
	if i < 0 || ae.Code != apperr.CodeUnauthorized || errs[1-i] != nil {
		t.Errorf("errors %v, want one UNAUTHORIZED", errs)
	}
	var active int
	if err := e.admin.QueryRow(ctx, `SELECT count(*) FROM core.account WHERE global_role = 'developer' AND is_active`).Scan(&active); err != nil || active != 1 {
		t.Errorf("%d active developers, %v", active, err)
	}
}
