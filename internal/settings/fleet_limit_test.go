package settings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

func (e *env) limit(t *testing.T, method, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/settings/fleet-limit", strings.NewReader(body))
	if user != "" {
		req.Header.Set("Cookie", auth.CookieControl+"="+e.tok[user])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestFleetLimitDeveloperOnly(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		wantBody(t, e.limit(t, m, "", `{`), http.StatusUnauthorized, wantUnauthorized)
		for _, u := range []string{"admin", "dispatcher", "central", "owner"} {
			if rec := e.limit(t, m, u, `{"maxTrucks":5}`); rec.Code != http.StatusForbidden {
				t.Errorf("%s as %s: %d %s", m, u, rec.Code, rec.Body)
			}
		}
	}
	if n := queryString(t, e.pool, `SELECT count(*)::text FROM site_setting`); n != "0" {
		t.Errorf("a refused save stored %s settings", n)
	}
}

// The save is stored and audited once, the open screens are told, the other site and "last changed" of the rules are
// left alone.
func TestFleetLimitSave(t *testing.T) {
	e := newEnv(t)
	other := migratetest.AddSite(t, e.pool, "wbn")
	wantBody(t, e.limit(t, http.MethodGet, "developer", ""), http.StatusOK, `{"data":{"maxTrucks":60}}`)
	e.rec.Reset()
	for range 2 {
		wantBody(t, e.limit(t, http.MethodPut, "developer", `{"maxTrucks":80}`), http.StatusOK, `{"data":{"maxTrucks":80}}`)
	}
	const told = `PUBLISH ui:events {"type":"site_changed","data":{"kind":"fleets"}}`
	if got := e.rec.Lines(); len(got) != 2 || got[0] != told || got[1] != told {
		t.Errorf("published %q", got)
	}
	wantBody(t, e.limit(t, http.MethodGet, "developer", ""), http.StatusOK, `{"data":{"maxTrucks":80}}`)
	if got := queryString(t, e.pool, `SELECT string_agg(concat_ws('|', actor, action, entity, entity_id, data::text), ';') FROM audit_log`); got !=
		`developer|fleet_limit_update|site_setting|fleet_limit|{"to": 80, "from": 60}` {
		t.Errorf("audit %s", got)
	}
	if n, err := FleetLimit(t.Context(), other); n != 60 || err != nil {
		t.Errorf("limit of the other site = %d, %v", n, err)
	}
	if rec := e.do(t, http.MethodGet, "admin", "", ""); !strings.HasSuffix(strings.TrimSpace(rec.Body.String()), `"updatedAt":null,"updatedBy":null}}`) {
		t.Errorf("the fleet limit counts as a change of the rules: %s", rec.Body)
	}
}

func TestFleetLimitBody(t *testing.T) {
	e := newEnv(t)
	for body, text := range map[string]string{
		`{}`:                 "Input tidak valid: diharapkan number, diterima undefined.",
		`{"maxTrucks":0}`:    "Batas hauler minimal 1..",
		`{"maxTrucks":201}`:  "Batas hauler maksimal 200..",
		`{"maxTrucks":1.5}`:  "Batas hauler harus angka bulat..",
		`{"maxTrucks":"80"}`: "Input tidak valid: diharapkan number, diterima string.",
	} {
		wantBody(t, e.limit(t, http.MethodPut, "developer", body), http.StatusBadRequest,
			`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (maxTrucks): `+text+`"}}`)
	}
	for _, stored := range []string{`{"maxTrucks":0}`, `{"maxTrucks":"80"}`, `{"maxTrucks":1.5}`, `{}`, `[]`, `null`} {
		exec(t, e.pool, `INSERT INTO site_setting (key, value) VALUES ('fleet_limit', $1::text::jsonb)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, stored)
		if n, err := FleetLimit(t.Context(), e.pool); n != 60 || err != nil {
			t.Errorf("stored %s: %d, %v", stored, n, err)
		}
	}
}
