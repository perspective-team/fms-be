package access

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

// match compares got with the expected JSON after both pass through the same Go encoder.
func match(t *testing.T, out json.RawMessage, got any) {
	t.Helper()
	g, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal got: %v", err)
	}
	if want, have := canon(t, out), canon(t, g); want != have {
		t.Errorf("got  %s\nwant %s", have, want)
	}
}

func canon(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("canon %s: %v", raw, err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("canon: %v", err)
	}
	return string(b)
}

// fixtureMaps loads the named maps of a vector file once; cases refer to them by name.
func fixtureMaps(t *testing.T, module string, names ...string) map[string]Map {
	t.Helper()
	out := map[string]Map{}
	for _, n := range names {
		var m Map
		testvec.Fixture(t, module, n, &m)
		out[n] = m
	}
	return out
}

// resolve returns the map a case uses: a fixture name (JSON string) or an inline map.
func resolve(t *testing.T, fx map[string]Map, raw json.RawMessage) Map {
	t.Helper()
	var name string
	if json.Unmarshal(raw, &name) == nil {
		m, ok := fx[name]
		if !ok {
			t.Fatalf("no fixture map %q", name)
		}
		return m
	}
	var m Map
	testvec.Decode(t, raw, &m)
	return m
}

func TestAccessVectors(t *testing.T) {
	fx := fixtureMaps(t, "access", "seed", "testMap", "none", "all", "listed")
	testvec.Run(t, "access", map[string]testvec.Handler{
		"constants":     vecConstants,
		"canAccess":     vecCanAccess(fx),
		"accessKeysOf":  vecKeysOf(fx),
		"seesAllAlerts": vecSeesAllAlerts,
		"homeFor":       vecHomeFor(fx),
	})
}

func vecConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	var want struct {
		Roles      []string `json:"ROLES"`
		AccessKeys []string `json:"ACCESS_KEYS"`
		Locked     []struct {
			Key      string
			LockedTo []string
		} `json:"LOCKED"`
		Menu []struct{ Key, Href string } `json:"MENU"`
	}
	testvec.Decode(t, out, &want)
	if !slices.Equal(Catalog, want.AccessKeys) {
		t.Errorf("Catalog %v, want %v", Catalog, want.AccessKeys)
	}
	if len(want.Locked) != len(Catalog) {
		t.Fatalf("catalog has %d items, want %d", len(Catalog), len(want.Locked))
	}
	for i, l := range want.Locked {
		if l.Key != Catalog[i] || !slices.Equal(LockedTo(l.Key), l.LockedTo) {
			t.Errorf("lock of %s: got %v, want %v (key %s)", Catalog[i], LockedTo(Catalog[i]), l.LockedTo, l.Key)
		}
	}
	if len(want.Menu) != len(Catalog) {
		t.Fatalf("menu has %d items, want %d", len(Catalog), len(want.Menu))
	}
	for i, m := range want.Menu {
		href, ok := Href(m.Key)
		if m.Key != Catalog[i] || !ok || href != m.Href {
			t.Errorf("menu %d: got %s %q, want %s %q", i, Catalog[i], href, m.Key, m.Href)
		}
	}
	// the roles RoleAdmin and RoleDeveloper must be real roles of the old enum
	for _, r := range []string{RoleAdmin, RoleDeveloper} {
		if !slices.Contains(want.Roles, r) {
			t.Errorf("role %q is not in ROLES %v", r, want.Roles)
		}
	}
}

func vecCanAccess(fx map[string]Map) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct {
			Map       json.RawMessage
			Role, Key string
		}
		testvec.Decode(t, in, &i)
		match(t, out, CanAccess(resolve(t, fx, i.Map), i.Role, i.Key))
	}
}

func vecKeysOf(fx map[string]Map) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct {
			Map  json.RawMessage
			Role string
		}
		testvec.Decode(t, in, &i)
		match(t, out, KeysOf(resolve(t, fx, i.Map), i.Role))
	}
}

func vecSeesAllAlerts(t *testing.T, in, out json.RawMessage) {
	var i struct{ Role string }
	testvec.Decode(t, in, &i)
	match(t, out, SeesAllAlerts(i.Role))
}

func vecHomeFor(fx map[string]Map) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct {
			Map  json.RawMessage
			Role string
		}
		testvec.Decode(t, in, &i)
		href, ok := HomeFor(resolve(t, fx, i.Map), i.Role)
		if !ok {
			match(t, out, nil)
			return
		}
		match(t, out, href)
	}
}

func TestLiveFilterVectors(t *testing.T) {
	fx := fixtureMaps(t, "live-filter", "seed", "testMap", "none", "loneChat", "loneDispatch", "loneLive", "loneAttendance")
	testvec.Run(t, "live-filter", map[string]testvec.Handler{
		"filterForRole": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Map         json.RawMessage
				Type        string
				TargetRoles []string
				Role        string
				BaseRole    string
			}
			testvec.Decode(t, in, &i)
			match(t, out, FilterForRole(i.Type, i.TargetRoles, i.Role, i.BaseRole, resolve(t, fx, i.Map)))
		},
		"alertVisibleTo": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				TargetRoles []string
				Role        string
			}
			testvec.Decode(t, in, &i)
			match(t, out, AlertVisibleTo(i.TargetRoles, i.Role))
		},
	})
}
