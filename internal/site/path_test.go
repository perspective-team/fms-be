package site

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSplitPath(t *testing.T) {
	for in, want := range map[string][2]string{
		"/mbma/live":           {"mbma", "/live"},
		"/mbma":                {"mbma", "/"},
		"/mbma?tab=x":          {"mbma", "/?tab=x"},
		"/mbma//evil.id":       {"mbma", "/evil.id"},
		`/mbma/\evil.id`:       {"mbma", "/evil.id"},
		"/live":                {"", "/live"},
		"/api/units":           {"", "/api/units"},
		"//evil.id":            {"", "/evil.id"},
		"/MBMA/live":           {"", "/MBMA/live"},
		"/%6dbma/live":         {"", "/%6dbma/live"},
		"/":                    {"", "/"},
		"/a/live":              {"", "/a/live"},
		"/mbma/api/units/a%20": {"mbma", "/api/units/a%20"},
	} {
		if id, rest := SplitPath(in); id != want[0] || rest != want[1] {
			t.Errorf("SplitPath(%q) = %q %q, want %q %q", in, id, rest, want[0], want[1])
		}
	}
}

func TestWithSite(t *testing.T) {
	for in, want := range map[string]string{
		"/live": "/mbma/live", "/": "/mbma", "/?a=1": "/mbma?a=1", "/sites": "/sites", "/wbn/live": "/wbn/live",
		"?tab=x": "?tab=x", "https://x.id/a": "https://x.id/a", "/api/map/site": "/mbma/api/map/site", "/map/x": "/map/x",
	} {
		if got := WithSite("mbma", in); got != want {
			t.Errorf("WithSite(%q) = %q, want %q", in, got, want)
		}
	}
	if got := WithSite("", "/live"); got != "/live" {
		t.Error(got)
	}
}

func TestIsGlobalPath(t *testing.T) {
	for in, want := range map[string]bool{
		"/api/auth/login": true, "/api/auth": true, "/api/users?x": true, "/api/usersx": false, "/api/map/site": false,
		"/api/sites/tv": true, "/api/units": false,
	} {
		if IsGlobalPath(in) != want {
			t.Errorf("%s: want %v", in, want)
		}
	}
}

func TestListCachesAndKeepsTheLastList(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	loads, fail := 0, false
	l := &List{now: func() time.Time { return now }, load: func(context.Context) ([]Row, error) {
		loads++
		if fail {
			return nil, errors.New("db mati")
		}
		return []Row{{ID: "bka", IsActive: loads < 4}, {ID: "wbn"}}, nil
	}}
	active := func(id string, want bool, wantLoads int) {
		t.Helper()
		_, ok, err := l.Active(t.Context(), id)
		if err != nil || ok != want || loads != wantLoads {
			t.Fatalf("%s active %v (%v) after %d loads, want %v after %d", id, ok, err, loads, want, wantLoads)
		}
	}
	fail = true
	if _, err := l.All(t.Context()); err == nil {
		t.Fatal("no earlier list: want the error")
	}
	fail = false
	active("bka", true, 2) // the failure is not cached
	active("wbn", false, 2)
	now = now.Add(9 * time.Second)
	active("bka", true, 2)
	now = now.Add(time.Second)
	fail = true
	active("bka", true, 3)
	fail = false
	active("bka", false, 4) // tried again at once
}
