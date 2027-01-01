package access

import "strings"

// hrefs is the page of every menu key. Copied from the NAV table of A:lib/nav.ts:26-49 (dev); the Indonesian
// short labels there are UI only and not needed here. Every catalog key has a page.
var hrefs = map[string]string{
	KeyLive:        "/live",
	KeyUnits:       "/units",
	KeyOverview:    "/overview",
	KeyAlerts:      "/alerts",
	KeyAttendance:  "/attendance",
	KeyOperators:   "/operators",
	KeyCameras:     "/cameras",
	KeyDispatch:    "/dispatch",
	KeyChat:        "/chat",
	KeyGeofences:   "/site",
	KeySiteEditor:  "/site/editor",
	KeyMaintenance: "/maintenance",
	KeyCutover:     "/cutover",
	KeyPerformance: "/performance",
	KeyProduction:  "/production",
	KeyFuel:        "/fuel",
	KeySafety:      "/safety",
	KeyPlayback:    "/playback",
	KeyReports:     "/reports",
	KeyMaster:      "/master",
	KeySettings:    "/settings",
	KeyShifts:      "/shifts",
	KeyAccess:      "/access",
	KeyActivity:    "/activity",
}

// Href returns the page of a menu key; ok is false for a key without a page.
func Href(key string) (href string, ok bool) {
	href, ok = hrefs[key]
	return href, ok
}

// MenuForPath is the menu key of a page address without query, "" when it is no menu page. The longest page wins
// (`/site/editor`, not `/site`).
func MenuForPath(path string) string {
	best := ""
	for k, h := range hrefs {
		if (path == h || strings.HasPrefix(path, h+"/")) && len(h) > len(hrefs[best]) {
			best = k
		}
	}
	return best
}

// HomeFor is the first page after login (old homeFor): the role's home page when it may open it, else the
// first menu item it may open. ok is false when the role has no entry or no page at all (the caller must not
// redirect, which prevents a redirect loop).
func HomeFor(m Map, role string) (href string, ok bool) {
	entry, found := m[role]
	if !found {
		return "", false
	}
	if home, has := Href(entry.HomeKey); has && CanAccess(m, role, entry.HomeKey) {
		return home, true
	}
	for _, k := range Catalog {
		if h, has := Href(k); has && CanAccess(m, role, k) {
			return h, true
		}
	}
	return "", false
}
