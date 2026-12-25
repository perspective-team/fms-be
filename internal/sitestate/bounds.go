package sitestate

// The site box of the coordinate validations (A:server/site-bounds.ts).

import (
	"context"

	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// marginDeg is MARGIN_DEG: how far outside the map a stored coordinate may lie (degrees, about 1 km).
const marginDeg = 0.01

// OutsideSite is the refine message of siteLon and siteLat. It is not in the old dictionary, so English is zod's own text.
var OutsideSite = zodx.Issue{ID: "Titik di luar area site", EN: "Invalid input"}

// SiteMeta is siteFiles.meta() of the active profile of the request.
func SiteMeta(ctx context.Context) siteconfig.SiteMeta { return siteconfig.Meta(From(ctx).Profile) }

// LonInSite is the rule of siteLon: inside the site map plus the margin.
func LonInSite(ctx context.Context, lon float64) bool {
	b := SiteMeta(ctx).Bounds
	return lon >= b[0]-marginDeg && lon <= b[2]+marginDeg
}

// LatInSite is the rule of siteLat.
func LatInSite(ctx context.Context, lat float64) bool {
	b := SiteMeta(ctx).Bounds
	return lat >= b[1]-marginDeg && lat <= b[3]+marginDeg
}

// OutsideMap is outside() of basemap.service.ts: the box [w, s, e, n] does not touch the site map (no margin here).
func OutsideMap(ctx context.Context, b [4]float64) bool {
	m := SiteMeta(ctx).Bounds
	return b[2] < m[0] || b[0] > m[2] || b[3] < m[1] || b[1] > m[3]
}
