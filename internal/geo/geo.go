// Package geo is the site geometry of the old domain (packages/domain/src/geo.ts and friends):
// a local equirectangular projection to metres, plane helpers, the geofence index, turf's
// point in polygon, pits and speed signs. Results match the TypeScript bit for bit except
// where cos/atan2 differ between V8 and Go in the last bit.
package geo

import (
	"math"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	mPerDegLat   = 110_574
	mPerDegLonEq = 111_320
	halfTurnDeg  = 180
	fullTurnDeg  = 360
	segmentEndT  = 1
)

// LonLat is a GeoJSON position [lon, lat] in degrees.
type LonLat [2]float64

// XY is a point in local metres (x east, y north).
type XY struct{ X, Y float64 }

// Projection is the old LocalProjection: equirectangular around an origin, error under 0.1%
// for a site of 6 x 5 km.
type Projection struct {
	Lon0, Lat0 float64
	kx, ky     float64
}

// SiteOrigin is the reference point of Site Bukit Arang (site-meta.json > center).
var SiteOrigin = LonLat{116.848748, -0.618634}

// NewProjection builds the projection around origin.
func NewProjection(origin LonLat) Projection {
	return Projection{
		Lon0: origin[0],
		Lat0: origin[1],
		kx:   mPerDegLonEq * math.Cos((origin[1]*math.Pi)/halfTurnDeg),
		ky:   mPerDegLat,
	}
}

// ToXY projects lon/lat to local metres.
func (p Projection) ToXY(lon, lat float64) XY {
	// float64() rounds each product: inlined callers subtract two ToXY results, which arm64 fused (FMSUBD).
	return XY{X: float64((lon - p.Lon0) * p.kx), Y: float64((lat - p.Lat0) * p.ky)}
}

// ToLonLat is the inverse of ToXY.
func (p Projection) ToLonLat(x, y float64) LonLat {
	return LonLat{p.Lon0 + x/p.kx, p.Lat0 + y/p.ky}
}

// Dist is the plane distance in metres.
func Dist(a, b XY) float64 {
	return jsmath.Hypot(a.X-b.X, a.Y-b.Y)
}

// HeadingDeg is the compass heading (0 = north, clockwise) from a to b, in [0, 360).
func HeadingDeg(a, b XY) float64 {
	deg := (math.Atan2(b.X-a.X, b.Y-a.Y) * halfTurnDeg) / math.Pi
	return math.Mod(deg+fullTurnDeg, fullTurnDeg)
}

// PointInRing is ray casting on a ring in XY (no special boundary rule).
func PointInRing(p XY, ring []XY) bool {
	inside := false
	for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
		a, b := ring[i], ring[j]
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < float64((b.X-a.X)*(p.Y-a.Y))/(b.Y-a.Y)+a.X {
			inside = !inside
		}
	}
	return inside
}

// DistToSegment is the distance from p to the segment ab in metres.
func DistToSegment(p, a, b XY) float64 {
	dx := b.X - a.X
	dy := b.Y - a.Y
	// float64() on every product stops FMA fusion, which V8 does not do.
	len2 := float64(dx*dx) + float64(dy*dy)
	t := 0.0
	if len2 != 0 {
		t = math.Max(0, math.Min(segmentEndT, (float64((p.X-a.X)*dx)+float64((p.Y-a.Y)*dy))/len2))
	}
	return jsmath.Hypot(p.X-(a.X+float64(t*dx)), p.Y-(a.Y+float64(t*dy)))
}

// BBox is an axis-aligned box in XY.
type BBox struct{ MinX, MinY, MaxX, MaxY float64 }

// BBoxOf is the bounding box of pts; empty input gives +Inf mins and -Inf maxes like the old code.
func BBoxOf(pts []XY) BBox {
	b := BBox{MinX: math.Inf(1), MinY: math.Inf(1), MaxX: math.Inf(-1), MaxY: math.Inf(-1)}
	for _, p := range pts {
		if p.X < b.MinX {
			b.MinX = p.X
		}
		if p.Y < b.MinY {
			b.MinY = p.Y
		}
		if p.X > b.MaxX {
			b.MaxX = p.X
		}
		if p.Y > b.MaxY {
			b.MaxY = p.Y
		}
	}
	return b
}

// InBBox reports whether p is inside b grown by pad on every side (edges count as inside).
func InBBox(p XY, b BBox, pad float64) bool {
	return p.X >= b.MinX-pad && p.X <= b.MaxX+pad && p.Y >= b.MinY-pad && p.Y <= b.MaxY+pad
}
