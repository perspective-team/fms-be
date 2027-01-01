package accessadmin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Custom roles: port of the role cases of M:access/access.service.test.ts and access.controller.test.ts.

func roleBody(name, base string, keys []string, home string) string {
	b, _ := json.Marshal(map[string]any{"name": name, "baseRole": base, "keys": keys, "homeKey": home})
	return string(b)
}

func editBody(name, base string, version int64) string {
	b, _ := json.Marshal(map[string]any{"name": name, "baseRole": base, "version": version})
	return string(b)
}

func (e *env) role(t *testing.T, h http.Handler, method, id, b string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/api/access/roles"
	if id != "" {
		path += "/" + id
	}
	return do(t, h, call{method: method, path: path, token: e.admin, body: b})
}

// create adds the role "Pengawas uji" and returns its id.
func (e *env) create(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := e.role(t, h, http.MethodPost, "", roleBody("  Pengawas   uji ", "safety", []string{"live", "units", "live"}, "units"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, body(rec))
	}
	a := e.get(t, h)
	return a.Roles[len(a.Roles)-1].ID
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || !strings.Contains(body(rec), `"code":"`+code+`"`) {
		t.Errorf("got %d %s, want %d %s", rec.Code, body(rec), status, code)
	}
}

func (e *env) lastAudit(t *testing.T) (action, data string) {
	t.Helper()
	if err := e.core.QueryRow(t.Context(), `SELECT action, data::text FROM audit_log WHERE entity = 'role' ORDER BY id DESC LIMIT 1`).Scan(&action, &data); err != nil {
		t.Fatal(err)
	}
	return action, data
}

func TestCreateRole(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	e.rec.Reset()
	id := e.create(t, h)
	e.published(t, uiAccessChanged)
	if !regexp.MustCompile(`^c_[0-9a-f]{8}$`).MatchString(id) {
		t.Errorf("id %q", id)
	}
	a := e.get(t, h)
	r := a.Roles[len(a.Roles)-1]
	if r.Name != "Pengawas uji" || r.BaseRole != "safety" || r.IsBuiltin || r.FullAccess || r.HomeKey != "units" || !slices.Equal(r.Keys, []string{"live", "units"}) {
		t.Errorf("role %+v", r)
	}
	if action, d := e.lastAudit(t); action != "role_create" || d != `{"keys": ["live", "units"], "name": "Pengawas uji", "homeKey": "units", "baseRole": "safety"}` {
		t.Errorf("audit %s %s", action, d)
	}
	// a save on the version from before the role is stale
	wantCode(t, e.save(t, h, saveBody(0, "safety", []string{"live"}, "live")), http.StatusConflict, "ACCESS_STALE")
	// the menus of a custom role are saved like the others, with its name in the history
	data[accessData](t, e.save(t, h, saveBody(a.Version, id, []string{"live", "fuel"}, "live")))
	if _, d := e.lastAudit(t); !strings.Contains(d, `"roleName": "Pengawas uji"`) {
		t.Errorf("audit of the save: %s", d)
	}
}

func TestCreateRoleRefused(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	e.create(t, h)
	n := e.count(t, `SELECT count(*) FROM audit_log`)
	e.rec.Reset()
	for _, key := range []string{"access", "activity"} {
		wantCode(t, e.role(t, h, http.MethodPost, "", roleBody("Baru", "safety", []string{"units", key}, "units")), http.StatusBadRequest, "ACCESS_INVALID")
	}
	expect(t, e.role(t, h, http.MethodPost, "", roleBody("Baru", "safety", []string{"live"}, "fuel")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Baru: halaman awal harus menu yang dicentang."}}`)
	for _, name := range []string{"PENGAWAS UJI", "MANAGER", "manajemen", "Management", "central_admin", "Central Admin", "Operator", "Owner"} {
		wantCode(t, e.role(t, h, http.MethodPost, "", roleBody(name, "safety", []string{"live"}, "live")), http.StatusConflict, "ROLE_NAME_TAKEN")
	}
	for _, b := range []string{
		roleBody("   ", "safety", []string{"live"}, "live"), roleBody(strings.Repeat("x", 41), "safety", []string{"live"}, "live"),
		roleBody("Baru", "admin", []string{"live"}, "live"), roleBody("Baru", "central_admin", []string{"live"}, "live"),
		roleBody("Baru", "developer", []string{"live"}, "live"), roleBody("Baru", "owner", []string{"live"}, "live"),
		roleBody("Baru", "c_1", []string{"live"}, "live"),
	} {
		wantCode(t, e.role(t, h, http.MethodPost, "", b), http.StatusBadRequest, "VALIDATION")
	}
	if got := e.count(t, `SELECT count(*) FROM audit_log`); got != n {
		t.Errorf("%d audit rows, want %d", got, n)
	}
	e.published(t)
}

func TestUpdateRole(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	id := e.create(t, h)
	v := e.get(t, h).Version
	e.rec.Reset()
	after := data[accessData](t, e.role(t, h, http.MethodPatch, id, editBody("Pengawas baru", "dispatcher", v)))
	r := after.Roles[len(after.Roles)-1]
	if r.ID != id || r.Name != "Pengawas baru" || r.BaseRole != "dispatcher" || r.HomeKey != "units" || !slices.Equal(r.Keys, []string{"live", "units"}) {
		t.Errorf("role %+v", r)
	}
	e.published(t, uiAccessChanged)
	hist := body(do(t, h, call{method: http.MethodGet, path: "/api/access/history", token: e.admin}))
	if !strings.Contains(hist, `"action":"role_update","roleName":"Pengawas baru","roleEdit":{"name":"Pengawas baru","baseRole":"dispatcher","previousName":"Pengawas uji","previousBaseRole":"safety"},"changes":[]`) {
		t.Errorf("history %s", hist)
	}
	// no change: nothing written
	if again := data[accessData](t, e.role(t, h, http.MethodPatch, id, editBody("Pengawas baru", "dispatcher", after.Version))); again.Version != after.Version {
		t.Errorf("version %d after no change, want %d", again.Version, after.Version)
	}
	// an old version does not overwrite
	wantCode(t, e.role(t, h, http.MethodPatch, id, editBody("Menimpa", "safety", v)), http.StatusConflict, "ACCESS_STALE")
	wantCode(t, e.role(t, h, http.MethodPatch, id, editBody("safety", "safety", after.Version)), http.StatusConflict, "ROLE_NAME_TAKEN")
	wantCode(t, e.role(t, h, http.MethodPatch, id, `{"name":"Baru","baseRole":"safety"}`), http.StatusBadRequest, "VALIDATION")
	wantCode(t, e.role(t, h, http.MethodPatch, "safety", editBody("Baru", "safety", after.Version)), http.StatusBadRequest, "ROLE_BUILTIN")
	wantCode(t, e.role(t, h, http.MethodPatch, "c_00000000", editBody("Baru", "safety", after.Version)), http.StatusNotFound, "NOT_FOUND")
	e.published(t, uiAccessChanged)
}

func TestDeleteRole(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	id := e.create(t, h)
	// access that is switched off still holds the role
	if _, err := e.core.Exec(t.Context(), `INSERT INTO account (id, full_name, password_hash) VALUES ('uji.role', 'Uji', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.Exec(t.Context(), `INSERT INTO account_site (account_id, site_id, role_id, is_active) VALUES ('uji.role', 'bka', $1, false)`, id); err != nil {
		t.Fatal(err)
	}
	e.rec.Reset()
	expect(t, e.role(t, h, http.MethodDelete, id, ""), http.StatusConflict, `{"error":{"code":"ROLE_IN_USE","message":`+
		jsonString("Role Pengawas uji masih dipakai 1 akun, termasuk akses yang nonaktif. Ganti role akun itu dulu di halaman Pengguna.")+`}}`)
	e.published(t)
	if a := e.get(t, h); a.Roles[len(a.Roles)-1].UserCount != 0 {
		t.Errorf("userCount counts access that is off: %+v", a.Roles[len(a.Roles)-1])
	}
	if _, err := e.core.Exec(t.Context(), `DELETE FROM account_site WHERE account_id = 'uji.role'`); err != nil {
		t.Fatal(err)
	}
	after := data[accessData](t, e.role(t, h, http.MethodDelete, id, ""))
	if len(after.Roles) != 8 || e.count(t, `SELECT count(*) FROM role_access WHERE role_id = $1`, id) != 0 {
		t.Errorf("role still there: %+v", after.Roles)
	}
	e.published(t, uiAccessChanged)
	if action, d := e.lastAudit(t); action != "role_delete" || !strings.Contains(d, "Pengawas uji") {
		t.Errorf("audit %s %s", action, d)
	}
	wantCode(t, e.role(t, h, http.MethodDelete, "safety", ""), http.StatusBadRequest, "ROLE_BUILTIN")
	wantCode(t, e.role(t, h, http.MethodDelete, "c_00000000", ""), http.StatusNotFound, "NOT_FOUND")
}
