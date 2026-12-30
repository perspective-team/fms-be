package site

import (
	"regexp"
	"strings"
)

// globalPaths is GLOBAL_PATHS (A:lib/site-path.ts): the same address for every site, never under one. `/api/map` is not
// here, its content is per site.
var globalPaths = []string{
	"/login", "/sites", "/tv", "/users", "/password", "/api/auth", "/api/health", "/api/brand", "/api/users",
	"/api/sites", "/map", "/brand", "/media", "/_next",
}

// IsGlobalPath reports whether path (query and hash allowed) has no site in its address.
func IsGlobalPath(path string) bool {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	for _, p := range globalPaths {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

var (
	firstSegmentRE = regexp.MustCompile(`^/([^/?#]+)(.*)$`)
	leadSlashesRE  = regexp.MustCompile(`^[/\\]+`)
	leadSlashRE    = regexp.MustCompile(`^[/\\]*`)
)

// SplitPath is splitSite: `/mbma/live?x` gives mbma and `/live?x`. A first segment that cannot name a site means no
// site. The path starts with exactly one `/`: a browser reads `//host` and `/\host` as another host.
func SplitPath(path string) (id, rest string) {
	m := firstSegmentRE.FindStringSubmatch(path)
	if m == nil || !ValidID(m[1]) {
		return "", leadSlashesRE.ReplaceAllString(path, "/")
	}
	return m[1], leadSlashRE.ReplaceAllString(m[2], "/")
}

// WithSite is withSite: path under the address of a site. An address outside the app, relative, global or already under
// a site is not changed.
func WithSite(id, path string) string {
	if id == "" || !strings.HasPrefix(path, "/") || IsGlobalPath(path) {
		return path
	}
	if other, _ := SplitPath(path); other != "" {
		return path
	}
	if path == "/" || strings.HasPrefix(path, "/?") || strings.HasPrefix(path, "/#") {
		path = path[1:]
	}
	return "/" + id + path
}
