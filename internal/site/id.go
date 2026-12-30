// Package site is the multi-site layer: which site a request belongs to, and the database pool, Redis number and
// Redis channels of each site (port of server/site-context.ts, server/sites.ts and shared/site-id.ts).
package site

import (
	"regexp"
	"slices"
)

// idRE is SITE_ID_RE: the id is a schema name and the first part of the web address (`/mbma/live`).
var idRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,15}$`)

// reserved is RESERVED_SITE_IDS: names of schemas, page folders, web assets and compose projects.
var reserved = []string{
	"core", "public", "sites", "tv", "users", "password", "be", "fe", "api", "login", "tablet", "brand", "map",
	"media", "access", "activity", "alerts", "attendance", "cameras", "chat", "cutover", "dispatch", "fuel",
	"geofences", "live", "maintenance", "master", "operators", "overview", "performance", "playback",
	"production", "reports", "safety", "settings", "shifts", "site", "units",
}

// ValidID reports whether id may name a site.
func ValidID(id string) bool { return idRE.MatchString(id) && !slices.Contains(reserved, id) }
