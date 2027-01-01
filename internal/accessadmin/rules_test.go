package accessadmin

import (
	"reflect"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// testMap is MAP of packages/domain/src/access.test.ts.
func testMap() access.Map {
	withoutActivity := slices.DeleteFunc(slices.Clone(access.Catalog), func(k string) bool { return k == access.KeyActivity })
	return access.Map{
		"dispatcher":  {HomeKey: "live", Keys: []string{"live", "overview", "alerts", "cameras", "dispatch", "chat", "geofences", "maintenance", "production", "fuel", "safety", "playback", "reports", "master"}},
		"safety":      {HomeKey: "live", Keys: safetyKeys()},
		"manager":     {HomeKey: "overview", Keys: []string{"live", "overview", "maintenance", "production", "fuel", "safety", "reports", "master"}},
		"maintenance": {HomeKey: "maintenance", Keys: []string{"live", "alerts", "maintenance", "fuel", "reports", "master"}},
		"admin":       {HomeKey: "live", Keys: withoutActivity},
		"developer":   {FullAccess: true, HomeKey: "live"},
	}
}

func safetyKeys() []string {
	return []string{"live", "alerts", "cameras", "chat", "safety", "playback", "reports"}
}

// page is PAGE of the old test: every key except `shifts` has a page.
func page() []string {
	return slices.DeleteFunc(slices.Clone(access.Catalog), func(k string) bool { return k == access.KeyShifts })
}

func change(role string, added, removed []string, from, to string) Change {
	if added == nil {
		added = []string{}
	}
	if removed == nil {
		removed = []string{}
	}
	return Change{RoleID: role, Added: added, Removed: removed, HomeFrom: from, HomeTo: to}
}

// The cases of `validateAccessSave` in packages/domain/src/access.test.ts, one to one.
func TestValidate(t *testing.T) {
	m := testMap()
	sameAsMap := func() []RoleInput {
		var out []RoleInput
		for _, r := range []string{"dispatcher", "safety", "manager", "maintenance", "admin"} {
			out = append(out, RoleInput{ID: r, Keys: m[r].Keys, HomeKey: m[r].HomeKey})
		}
		return out
	}
	tests := []struct {
		name    string
		input   []RoleInput
		changes []Change
		issues  []Issue
	}{
		{
			"safety tambah BBM: ok dengan perubahan",
			[]RoleInput{{ID: "safety", Keys: append(safetyKeys(), "fuel"), HomeKey: "live"}},
			[]Change{change("safety", []string{"fuel"}, nil, "live", "live")},
			nil,
		},
		{
			"tanpa menu: satu issue no_menu",
			[]RoleInput{{ID: "safety", Keys: []string{}, HomeKey: "live"}},
			nil,
			[]Issue{{RoleID: "safety", Code: "no_menu"}},
		},
		{
			"cuma kunci tanpa halaman: no_menu",
			[]RoleInput{{ID: "safety", Keys: []string{"shifts"}, HomeKey: "shifts"}},
			nil,
			[]Issue{{RoleID: "safety", Code: "no_menu"}},
		},
		{
			"halaman awal tidak dicentang",
			[]RoleInput{{ID: "safety", Keys: []string{"live", "fuel"}, HomeKey: "cameras"}},
			nil,
			[]Issue{{RoleID: "safety", Code: "home_not_checked"}},
		},
		{
			"kunci terkunci",
			[]RoleInput{{ID: "safety", Keys: append(safetyKeys(), "access"), HomeKey: "live"}},
			nil,
			[]Issue{{RoleID: "safety", Code: "locked_key", Key: "access"}},
		},
		{
			"role full access tidak bisa diubah",
			[]RoleInput{{ID: "developer", Keys: []string{"live"}, HomeKey: "live"}},
			nil,
			[]Issue{{RoleID: "developer", Code: "full_access_role"}},
		},
		{
			"role dikirim dua kali",
			[]RoleInput{{ID: "safety", Keys: safetyKeys(), HomeKey: "live"}, {ID: "safety", Keys: safetyKeys(), HomeKey: "live"}},
			nil,
			[]Issue{{RoleID: "safety", Code: "duplicate_role"}},
		},
		{"input sama dengan map: ok tanpa perubahan", sameAsMap(), []Change{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changes, issues := Validate(m, tt.input, page())
			if !reflect.DeepEqual(changes, tt.changes) || !reflect.DeepEqual(issues, tt.issues) {
				t.Errorf("got %+v %+v\nwant %+v %+v", changes, issues, tt.changes, tt.issues)
			}
		})
	}
}

// diffAccess keeps the input order, removes in catalog order, drops duplicate keys and reports a home move alone.
func TestDiff(t *testing.T) {
	m := testMap()
	got := diff(m, []RoleInput{
		{ID: "manager", Keys: m["manager"].Keys, HomeKey: "live"},                               // home only
		{ID: "dispatcher", Keys: []string{"live", "live", "fuel", "overview"}, HomeKey: "live"}, // many removed, duplicates
		{ID: "safety", Keys: safetyKeys(), HomeKey: "live"},                                     // no change
	})
	// dispatcher had all of live, fuel and overview already: nothing added, the rest removed in catalog order
	want := []Change{
		change("manager", nil, nil, "overview", "live"),
		change("dispatcher", nil, []string{"alerts", "cameras", "dispatch", "chat", "geofences", "maintenance", "production", "safety", "playback", "reports", "master"}, "live", "live"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestIssueText(t *testing.T) {
	ctx := t.Context()
	en := i18n.WithLocale(ctx, i18n.LocaleEN)
	tests := []struct {
		issue  Issue
		id, en string
	}{
		{Issue{RoleID: "safety", Code: "no_menu"}, "Safety: pilih minimal satu menu.", "Safety: select at least one menu."},
		{Issue{RoleID: "manager", Code: "home_not_checked"}, "Manajemen: halaman awal harus menu yang dicentang.", "Management: the home page must be a checked menu."},
		{Issue{RoleID: "safety", Code: "locked_key", Key: "access"}, "Safety: menu Hak akses khusus Admin, Admin pusat, dan Developer.", "Safety: the Access rights menu is only for Admin, Central admin, and Developer."},
		{Issue{RoleID: "developer", Code: "full_access_role"}, "Developer selalu punya semua akses dan tidak bisa diubah.", "Developer always has full access and cannot be changed."},
		{Issue{RoleID: "safety", Code: "duplicate_role"}, "Safety dikirim dua kali. Muat ulang lalu coba lagi.", "Safety was sent twice. Reload and try again."},
	}
	for _, tt := range tests {
		if got := issueText(ctx, tt.issue, ""); got != tt.id {
			t.Errorf("id %s: got %q want %q", tt.issue.Code, got, tt.id)
		}
		if got := issueText(en, tt.issue, ""); got != tt.en {
			t.Errorf("en %s: got %q want %q", tt.issue.Code, got, tt.en)
		}
	}
}

// The catalog texts and the lock table of internal/access stay in step with the key list.
func TestCatalogMatchesKeys(t *testing.T) {
	keys := make([]string, len(catalog))
	for i, c := range catalog {
		keys[i] = c.Key
	}
	if !slices.Equal(keys, access.Catalog) {
		t.Errorf("catalog keys %v, access.Catalog %v", keys, access.Catalog)
	}
}
