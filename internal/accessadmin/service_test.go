package accessadmin

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

const uiAccessChanged = `PUBLISH bka:ui:events {"type":"site_changed","data":{"kind":"access"}}`

func (e *env) hasKey(t *testing.T, role, key string) bool {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM role_access WHERE role_id = $1 AND access_key = $2`, role, key) == 1
}

func (e *env) accessVersion(t *testing.T) string {
	t.Helper()
	v, err := e.rdb.Get(t.Context(), "access:version").Result()
	if err != nil && err != redis.Nil {
		t.Fatal(err)
	}
	return v
}

// The old "simpan menambah BBM ke Safety": the keys, who changed the role, the audit row, the new version, the answer,
// INCR access:version and site_changed after the commit.
func TestSaveAccessBumpsVersion(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newEnv(t)
	h := e.server()
	before := e.get(t, h)
	if before.Version != 0 || before.UpdatedAt != nil || before.UpdatedBy != nil {
		t.Fatalf("a fresh database has version 0 and no author: %+v", before)
	}
	safety := before.keys("safety")
	e.rec.Reset()

	after := data[accessData](t, e.save(t, h, saveBody(before.Version, "safety", append(slices.Clone(safety), "fuel"), "live")))

	if !e.hasKey(t, "safety", "fuel") {
		t.Error("safety did not get the fuel key")
	}
	var updatedBy *string
	if err := e.core.QueryRow(t.Context(), `SELECT updated_by FROM role WHERE id = 'safety'`).Scan(&updatedBy); err != nil || updatedBy == nil || *updatedBy != "admin" {
		t.Errorf("role.updated_by = %v, %v", updatedBy, err)
	}
	var action, changes string
	if err := e.core.QueryRow(t.Context(), `SELECT action, data->'changes'::text FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&action, &changes); err != nil {
		t.Fatal(err)
	}
	// jsonb keeps the keys sorted by length, then by name
	if want := `[{"added": ["fuel"], "homeTo": "live", "roleId": "safety", "removed": [], "homeFrom": "live"}]`; action != "access_update" || changes != want {
		t.Errorf("audit %s %s\nwant access_update %s", action, changes, want)
	}
	if after.Version <= before.Version || after.UpdatedBy == nil || *after.UpdatedBy != "Admin Sistem" || after.UpdatedAt == nil {
		t.Errorf("after save: %+v", after)
	}
	if !slices.Contains(after.keys("safety"), "fuel") {
		t.Errorf("answer keys of safety %v", after.keys("safety"))
	}
	if v := e.accessVersion(t); v != "1" {
		t.Errorf("access:version = %q, want 1 (INCR)", v)
	}
	e.published(t, uiAccessChanged)
}

// Without Redis the save still counts at once in this process: the cache would keep the old map for 30 s without the
// invalidate.
func TestSaveWithoutRedis(t *testing.T) {
	e := newEnv(t)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = dead.Close()
	e.store = authtest.Store(t, e.pool, dead)
	h := e.server()
	before := e.get(t, h)
	data[accessData](t, e.save(t, h, saveBody(before.Version, "safety", append(slices.Clone(before.keys("safety")), "fuel"), "live")))
	m, err := e.store.Access().Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m["safety"].Keys, "fuel") {
		t.Error("the access cache still has the old map after the save")
	}
}

// The old "versi lama ditolak": someone else's change in between is a 409 with their name, and nothing is written.
func TestUpdateStaleAccess(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	before := e.get(t, h)
	if _, err := e.core.Exec(t.Context(), `INSERT INTO audit_log (actor, action, entity, entity_id, data)
	  VALUES ('admin', 'access_update', 'role', 'safety', '{"changes": []}')`); err != nil {
		t.Fatal(err)
	}
	b := saveBody(before.Version, "safety", append(slices.Clone(before.keys("safety")), "fuel"), "live")
	expect(t, e.save(t, h, b), http.StatusConflict,
		`{"error":{"code":"ACCESS_STALE","message":"Hak akses baru saja diubah Admin Sistem. Muat ulang untuk melihat versi terbaru."}}`)
	if e.hasKey(t, "safety", "fuel") {
		t.Error("a stale save wrote the keys")
	}
	rec := do(t, h, call{method: http.MethodPut, path: "/api/access", token: e.admin, lang: "en", body: b})
	expect(t, rec, http.StatusConflict,
		`{"error":{"code":"ACCESS_STALE","message":"Access rights were just changed by Admin Sistem. Reload to see the latest version."}}`)
	e.published(t)

	// the author is gone (no such user): "pengguna lain"
	if _, err := migratetest.Admin(t, e.pool).Exec(t.Context(), `UPDATE core.audit_log SET actor = NULL WHERE action = 'access_update'`); err != nil {
		t.Fatal(err)
	}
	expect(t, e.save(t, h, b), http.StatusConflict,
		`{"error":{"code":"ACCESS_STALE","message":"Hak akses baru saja diubah pengguna lain. Muat ulang untuk melihat versi terbaru."}}`)
}

// The old "tidak valid": 400 ACCESS_INVALID with the texts of the issues, nothing written.
func TestSaveInvalid(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	before := e.get(t, h)
	v := before.Version
	expect(t, e.save(t, h, saveBody(v, "safety", []string{}, "live")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Safety: pilih minimal satu menu."}}`)
	expect(t, e.save(t, h, saveBody(v, "developer", []string{"live"}, "live")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Developer selalu punya semua akses dan tidak bisa diubah."}}`)
	// `access` is for admin and developer only
	expect(t, e.save(t, h, saveBody(v, "safety", append(slices.Clone(before.keys("safety")), "access"), "live")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Safety: menu Hak akses khusus Admin, Admin pusat, dan Developer."}}`)
	expect(t, e.save(t, h, saveBody(v, "safety", []string{"live", "fuel"}, "cameras")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Safety: halaman awal harus menu yang dicentang."}}`)
	expect(t, do(t, h, call{method: http.MethodPut, path: "/api/access", token: e.admin, lang: "en", body: saveBody(v, "safety", []string{}, "live")}),
		http.StatusBadRequest, `{"error":{"code":"ACCESS_INVALID","message":"Safety: select at least one menu."}}`)
	expect(t, e.save(t, h, saveBody(v, "ghost", []string{"live"}, "live")), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Role ghost sudah tidak ada. Muat ulang lalu coba lagi."}}`)
	// two issues are joined with a space, in input order
	two := `{"version":` + "0" + `,"roles":[{"id":"safety","keys":[],"homeKey":"live"},{"id":"manager","keys":["live"],"homeKey":"fuel"}]}`
	expect(t, e.save(t, h, two), http.StatusBadRequest,
		`{"error":{"code":"ACCESS_INVALID","message":"Safety: pilih minimal satu menu. Manajemen: halaman awal harus menu yang dicentang."}}`)
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'access_update'`); n != 0 {
		t.Errorf("%d audit rows after refused saves", n)
	}
	e.published(t)
}

// The old "tanpa perubahan": nothing is written, no version, no INCR and no event.
func TestSaveNoChange(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	before := e.get(t, h)
	e.rec.Reset()
	after := data[accessData](t, e.save(t, h, saveBody(before.Version, "safety", before.keys("safety"), "live")))
	if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'access_update'`); n != 0 {
		t.Errorf("%d audit rows", n)
	}
	if after.Version != before.Version || !reflect.DeepEqual(after.Roles, before.Roles) {
		t.Errorf("answer changed: %+v", after)
	}
	if v := e.accessVersion(t); v != "" {
		t.Errorf("access:version = %q after a save without a change", v)
	}
	e.published(t)
}

// A key listed twice is stored once (it would break the primary key of role_access).
func TestSaveDuplicateKey(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	after := data[accessData](t, e.save(t, h, saveBody(0, "safety", []string{"live", "live", "fuel"}, "live")))
	if got := after.keys("safety"); !slices.Equal(got, []string{"live", "fuel"}) {
		t.Errorf("keys %v", got)
	}
}

// The old "riwayat": newest first, at most 20, the author's name, and the changes as stored.
func TestHistory(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newEnv(t)
	h := e.server()
	before := e.get(t, h)
	rec := do(t, h, call{method: http.MethodGet, path: "/api/access/history", token: e.admin})
	expect(t, rec, http.StatusOK, `{"data":[]}`)

	r := e.save(t, h, saveBody(before.Version, "safety", append(slices.Clone(before.keys("safety")), "fuel"), "live"))
	v := data[accessData](t, r).Version
	// a second change that moves a home page and removes a key
	manager := before.keys("manager")
	data[accessData](t, e.save(t, h, saveBody(v, "manager", slices.DeleteFunc(slices.Clone(manager), func(k string) bool { return k == "master" }), "live")))

	rec = do(t, h, call{method: http.MethodGet, path: "/api/access/history", token: e.admin})
	type item struct {
		ID      int64   `json:"id"`
		At      string  `json:"at"`
		By      *string `json:"by"`
		Changes []struct {
			Added    []string `json:"added"`
			Removed  []string `json:"removed"`
			RoleID   string   `json:"roleId"`
			HomeFrom string   `json:"homeFrom"`
			HomeTo   string   `json:"homeTo"`
		} `json:"changes"`
	}
	h2 := data[[]item](t, rec)
	if len(h2) != 2 || h2[0].ID <= h2[1].ID || h2[0].By == nil || *h2[0].By != "Admin Sistem" {
		t.Fatalf("history %+v", h2)
	}
	if c := h2[1].Changes; len(c) != 1 || c[0].RoleID != "safety" || !slices.Equal(c[0].Added, []string{"fuel"}) || len(c[0].Removed) != 0 {
		t.Errorf("oldest change %+v", c)
	}
	if c := h2[0].Changes; len(c) != 1 || c[0].RoleID != "manager" || !slices.Equal(c[0].Removed, []string{"master"}) || c[0].HomeFrom != "overview" || c[0].HomeTo != "live" {
		t.Errorf("newest change %+v", c)
	}
	// keys come in the order jsonb stores them
	if got := body(rec); !strings.Contains(got, `"changes":[{"added":[`) || !strings.Contains(got, `"homeTo":"live","roleId":"manager","removed":["master"],"homeFrom":"overview"`) {
		t.Errorf("key order of a change: %s", got)
	}

	// the limit: 20 of 27 rows, newest first
	if _, err := e.core.Exec(t.Context(), `INSERT INTO audit_log (actor, action, entity, entity_id, data)
	  SELECT 'admin', 'access_update', 'role', 'safety', '{"changes": []}' FROM generate_series(1, 25)`); err != nil {
		t.Fatal(err)
	}
	h20 := data[[]item](t, do(t, h, call{method: http.MethodGet, path: "/api/access/history", token: e.admin}))
	if len(h20) != 20 || !slices.IsSortedFunc(h20, func(a, b item) int { return int(b.ID - a.ID) }) {
		t.Errorf("%d rows, want 20 newest first", len(h20))
	}
	if h20[0].Changes == nil || len(h20[0].Changes) != 0 {
		t.Errorf("an empty changes list is [] not null: %+v", h20[0].Changes)
	}
}

// jsonString is s as JSON.stringify writes it (the messages hold "<=" and ">=", which encoding/json would escape).
func jsonString(s string) string {
	b, _ := jsjson.Marshal(s)
	return string(b)
}

// Every route needs a session (401) and the `access` key (403, also with a body that is not valid, which proves 403
// comes before the body is read). Developer and admin have the key, the other roles do not.
func TestAccessAccessAdmin(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	routes := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/access", ""},
		{http.MethodPut, "/api/access", `{"version":"x"}`},
		{http.MethodGet, "/api/access/history", ""},
		{http.MethodPost, "/api/access/roles", `{`},
		{http.MethodPatch, "/api/access/roles/c_1", `{`},
		{http.MethodDelete, "/api/access/roles/c_1", ""},
	}
	for _, r := range routes {
		expect(t, do(t, h, call{method: r.method, path: r.path, body: r.body}), http.StatusUnauthorized, wantUnauthorized)
		expect(t, do(t, h, call{method: r.method, path: r.path, body: r.body, token: e.disp}), http.StatusForbidden, wantForbidden)
		expect(t, do(t, h, call{method: r.method, path: r.path, body: r.body, token: "nonsense"}), http.StatusUnauthorized, wantUnauthorized)
		if r.method != http.MethodGet { // the roles count for every site: a site admin may only look
			expect(t, do(t, h, call{method: r.method, path: r.path, body: r.body, token: e.site}), http.StatusForbidden,
				`{"error":{"code":"FORBIDDEN","message":"Hanya Admin pusat dan Developer yang bisa mengubah menu per role, karena berlaku di semua site."}}`)
		}
	}
	for tok, canEdit := range map[string]bool{e.admin: true, e.site: false} {
		if d := data[accessData](t, do(t, h, call{method: http.MethodGet, path: "/api/access", token: tok})); d.CanEdit != canEdit {
			t.Errorf("canEdit = %v, want %v", d.CanEdit, canEdit)
		}
	}
}

// GET /api/access: the roles in `sort` order with their keys, the catalog with its locks, version 0.
func TestGetAccess(t *testing.T) { //nolint:cyclop // one scenario, many independent assertions
	e := newEnv(t)
	h := e.server()
	a := e.get(t, h)
	var ids []string
	for _, r := range a.Roles {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []string{"dispatcher", "safety", "manager", "maintenance", "admin", "central_admin", "developer", "owner"}) {
		t.Errorf("role order %v", ids)
	}
	for _, r := range a.Roles {
		switch r.ID {
		case "developer":
			if !r.FullAccess || len(r.Keys) != len(access.Catalog) {
				t.Errorf("developer %+v", r)
			}
		case "admin":
			if r.UserCount != 1 || r.Name != "Admin" || slices.Contains(r.Keys, "activity") || !slices.Contains(r.Keys, "access") {
				t.Errorf("admin %+v", r)
			}
		case "dispatcher":
			if r.UserCount != 1 || r.FullAccess {
				t.Errorf("dispatcher %+v", r)
			}
		}
		if !slices.IsSorted(indexes(r.Keys)) {
			t.Errorf("%s keys not in catalog order: %v", r.ID, r.Keys)
		}
	}
	if len(a.Catalog) != 24 || a.Catalog[22].Key != "access" || !slices.Equal(a.Catalog[22].LockedTo, []string{"admin", "central_admin", "developer"}) ||
		!slices.Equal(a.Catalog[23].LockedTo, []string{"developer"}) || a.Catalog[0].LockedTo != nil {
		t.Errorf("catalog %+v", a.Catalog)
	}
	if got := body(do(t, h, call{method: http.MethodGet, path: "/api/access", token: e.admin})); !strings.Contains(got, `"lockedTo":null`) ||
		!strings.Contains(got, `"version":0,"updatedAt":null,"updatedBy":null,"canEdit":true}}`) {
		t.Errorf("wire form: %s", got)
	}
}

func indexes(keys []string) []int {
	out := make([]int, len(keys))
	for i, k := range keys {
		out[i] = slices.Index(access.Catalog, k)
	}
	return out
}

// The body checks in zod's order and words, for both languages.
func TestBodyValidation(t *testing.T) {
	e := newEnv(t)
	h := e.server()
	tests := []struct {
		name, body, id, en string
	}{
		{"no version", `{"roles":[]}`, "Data yang dikirim tidak valid (version): Input tidak valid: diharapkan number, diterima undefined.", "The submitted data is not valid (version): Invalid input: expected number, received undefined."},
		{"null version", `{"version":null,"roles":[]}`, "Data yang dikirim tidak valid (version): Input tidak valid: diharapkan number, diterima null.", ""},
		{"fraction", `{"version":1.5,"roles":[]}`, "Data yang dikirim tidak valid (version): Input tidak valid: diharapkan int, diterima number.", ""},
		{"negative", `{"version":-1,"roles":[]}`, "Data yang dikirim tidak valid (version): Terlalu kecil: diharapkan number menjadi >=0.", ""},
		{"no roles", `{"version":0}`, "Data yang dikirim tidak valid (roles): Input tidak valid: diharapkan array, diterima undefined.", ""},
		{"empty roles", `{"version":0,"roles":[]}`, "Data yang dikirim tidak valid (roles): Terlalu kecil: diharapkan array memiliki >=1 item.", ""},
		{
			"101 roles", `{"version":0,"roles":[` + strings.Repeat(`{"id":"safety","keys":["live"],"homeKey":"live"},`, 100) + `{"id":"safety","keys":["live"],"homeKey":"live"}]}`,
			"Data yang dikirim tidak valid (roles): Terlalu besar: diharapkan array memiliki <=100 item.", "",
		},
		{
			"no role id", `{"version":0,"roles":[{"keys":["live"],"homeKey":"live"}]}`,
			`Data yang dikirim tidak valid (roles.0.id): Input tidak valid: diharapkan string, diterima undefined.`, "",
		},
		{
			"empty role id", `{"version":0,"roles":[{"id":"","keys":["live"],"homeKey":"live"}]}`,
			"Data yang dikirim tidak valid (roles.0.id): Terlalu kecil: diharapkan string memiliki >=1 karakter.", "",
		},
		{"no keys", `{"version":0,"roles":[{"id":"safety","homeKey":"live"}]}`, "Data yang dikirim tidak valid (roles.0.keys): Input tidak valid: diharapkan array, diterima undefined.", ""},
		{
			"unknown key", `{"version":0,"roles":[{"id":"safety","keys":["live","nope"],"homeKey":"live"}]}`,
			`Data yang dikirim tidak valid (roles.0.keys.1): Pilihan tidak valid: diharapkan salah satu dari "live"|"units"|"overview"|"alerts"|"attendance"|"operators"|"cameras"|"dispatch"|"chat"|"geofences"|"site_editor"|"maintenance"|"cutover"|"performance"|"production"|"fuel"|"safety"|"playback"|"reports"|"master"|"settings"|"shifts"|"access"|"activity".`, "",
		},
		{
			"25 keys", `{"version":0,"roles":[{"id":"safety","keys":[` + strings.Repeat(`"live",`, 24) + `"live"],"homeKey":"live"}]}`,
			"Data yang dikirim tidak valid (roles.0.keys): Terlalu besar: diharapkan array memiliki <=24 item.", "",
		},
		{
			"no home", `{"version":0,"roles":[{"id":"safety","keys":["live"]}]}`,
			`Data yang dikirim tidak valid (roles.0.homeKey): Pilihan tidak valid: diharapkan salah satu dari "live"|"units"|"overview"|"alerts"|"attendance"|"operators"|"cameras"|"dispatch"|"chat"|"geofences"|"site_editor"|"maintenance"|"cutover"|"performance"|"production"|"fuel"|"safety"|"playback"|"reports"|"master"|"settings"|"shifts"|"access"|"activity".`, "",
		},
		// the version is checked before the roles
		{"bad version and bad role", `{"version":-3,"roles":[{"id":"ghost"}]}`, "Data yang dikirim tidak valid (version): Terlalu kecil: diharapkan number menjadi >=0.", ""},
		// the first role's problems come in the order id, keys, homeKey, then the second role
		{
			"id before keys", `{"version":0,"roles":[{"keys":["nope"]},{"id":"safety"}]}`,
			`Data yang dikirim tidak valid (roles.0.id): Input tidak valid: diharapkan string, diterima undefined.`, "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := e.save(t, h, tt.body)
			want := `{"error":{"code":"VALIDATION","message":` + jsonString(tt.id) + `}}`
			if rec.Code != http.StatusBadRequest || body(rec) != want {
				t.Errorf("got %d %s\nwant 400 %s", rec.Code, body(rec), want)
			}
			if tt.en != "" {
				rec = do(t, h, call{method: http.MethodPut, path: "/api/access", token: e.admin, lang: "en", body: tt.body})
				if want := `{"error":{"code":"VALIDATION","message":` + jsonString(tt.en) + `}}`; body(rec) != want {
					t.Errorf("en: got %s\nwant %s", body(rec), want)
				}
			}
		})
	}
	// not JSON at all
	expect(t, e.save(t, h, `{`), http.StatusBadRequest, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
}
