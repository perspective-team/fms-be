package auth

import (
	"regexp"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/site"
)

// CookieLastSite is LAST_SITE_COOKIE: the site last opened in this browser, set by the frontend. Only a first choice, the
// access is still checked.
const CookieLastSite = "fms_last_site"

var (
	nextRE = regexp.MustCompile(`^(/[A-Za-z0-9/_\-=&.%]*)(?:\?[ -\[\]-~]*)?$`)
	// unsafeRE is UNSAFE_PATH: `//`, the segments `.` and `..`, and encoded dots, slashes and control characters.
	unsafeRE = regexp.MustCompile(`(?i)//|/\.{1,2}(?:/|$)|%(?:[01]|2[ef]|5c|7f)`)
)

// safeNext is safeNextPath (A:lib/nav.ts): the page asked for before the login, only when it is a menu page, with or
// without a site in front, or the address of a site alone. It prevents an open redirect (`//host`, `/\host`) and a
// switch of site through `..`. The caller checks the access to the site.
func safeNext(raw string) (siteID, path string, ok bool) {
	m := nextRE.FindStringSubmatch(raw)
	if m == nil || unsafeRE.MatchString(m[1]) {
		return "", "", false
	}
	siteID, path = site.SplitPath(raw)
	page, _, _ := strings.Cut(path, "?")
	if access.MenuForPath(page) == "" && (siteID == "" || page != "/") {
		return "", "", false
	}
	return siteID, path, true
}

// landingPath is the first page of an account, after a login without `next` and at `/`. An account without a site goes to
// /sites, which explains why it sees nothing; /login would send it round in circles.
func (s *Session) landingPath() string {
	switch {
	case s.Account.MustChangePassword:
		return "/password"
	case s.Account.GlobalRole != nil || len(s.Sites) != 1:
		return "/sites"
	}
	return "/" + s.Sites[0].ID
}

// landingSite is the site for a page without one in its address: the last one opened when it is still allowed, else the
// first, "" without any.
func (s *Session) landingSite(last string) string {
	if slices.ContainsFunc(s.Sites, func(x AccountSite) bool { return x.ID == last }) {
		return last
	}
	if len(s.Sites) == 0 {
		return ""
	}
	return s.Sites[0].ID
}

// redirectTarget is where the browser goes after a login; s is nil when the account was switched off during it.
func redirectTarget(s *Session, next, last string) string {
	if s == nil {
		return "/" // brings it back to the login page
	}
	siteID, path, ok := safeNext(next)
	if !ok {
		return s.landingPath()
	}
	if siteID == "" {
		siteID = s.landingSite(last)
	}
	if !slices.ContainsFunc(s.Sites, func(x AccountSite) bool { return x.ID == siteID }) {
		return s.landingPath()
	}
	return site.WithSite(siteID, path)
}
