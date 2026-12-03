package interp

import (
	"math"

	"github.com/perspective-team/fms-be/internal/geo"
)

const (
	defaultRoadWidthM = 20
	// roadSlackM: a point farther than half the road width plus this is not on the road.
	roadSlackM = 15
	// roadSides: the centreline splits the width in two.
	roadSides = 2
	// sameDirectionDeg: a heading within this of the piece heading travels forward.
	sameDirectionDeg = 90
	halfTurnDeg      = 180
	fullTurnDeg      = 360
)

// RoadInput is one road segment row (prepareRoads input), coordinates in lon/lat.
type RoadInput struct {
	ID            string       `json:"id"`
	Road          string       `json:"road"`
	SpeedLimitKmh float64      `json:"speedLimitKmh"`
	WidthM        *float64     `json:"widthM"`
	Coordinates   []geo.LonLat `json:"coordinates"`
}

// RoadSegmentGeo is a road segment projected to metres, with its bounding box.
type RoadSegmentGeo struct {
	ID, Road      string
	SpeedLimitKmh float64
	WidthM        float64
	Pts           []geo.XY
	BBox          geo.BBox
}

// PrepareRoads projects the segments; a missing width is 20 m (D:interpreter.ts prepareRoads).
func PrepareRoads(p geo.Projection, in []RoadInput) []RoadSegmentGeo {
	out := make([]RoadSegmentGeo, len(in))
	for i, s := range in {
		pts := make([]geo.XY, len(s.Coordinates))
		for j, c := range s.Coordinates {
			pts[j] = p.ToXY(c[0], c[1])
		}
		w := float64(defaultRoadWidthM)
		if s.WidthM != nil {
			w = *s.WidthM
		}
		out[i] = RoadSegmentGeo{ID: s.ID, Road: s.Road, SpeedLimitKmh: s.SpeedLimitKmh, WidthM: w, Pts: pts, BBox: geo.BBoxOf(pts)}
	}
	return out
}

// RoadLimit is the speed limit at a spot: a sign id or the segment id in Ref.
type RoadLimit struct {
	Kmh       float64 `json:"kmh"`
	Ref       string  `json:"ref"`
	SegmentID string  `json:"segmentId"`
}

// RoadLimit is the limit of the nearest road if the point is on it. A speed sign already passed in
// the travel direction replaces the segment limit; without a heading only the segment limit counts.
func (it *Interpreter) RoadLimit(p geo.XY, headingDeg *float64) *RoadLimit {
	var best *RoadSegmentGeo
	bestD, bestI := 0.0, 0
	for k := range it.roads {
		s := &it.roads[k]
		if !geo.InBBox(p, s.BBox, s.WidthM) {
			continue
		}
		for i := 1; i < len(s.Pts); i++ {
			d := geo.DistToSegment(p, s.Pts[i-1], s.Pts[i])
			if best == nil || d < bestD {
				best, bestD, bestI = s, d, i
			}
		}
	}
	// float64(): /2 compiles to *0.5, which arm64 would fuse with the add
	if best == nil || bestD > float64(best.WidthM/roadSides)+roadSlackM {
		return nil
	}
	if signs, ok := it.signs[best.ID]; ok && headingDeg != nil {
		pts := best.Pts
		a, b := pts[bestI-1], pts[bestI]
		offsetM := 0.0
		for k := 1; k < bestI; k++ {
			offsetM += geo.Dist(pts[k-1], pts[k])
		}
		l := geo.Dist(a, b)
		t := 0.0
		if l != 0 {
			dot := float64((p.X-a.X)*(b.X-a.X)) + float64((p.Y-a.Y)*(b.Y-a.Y))
			t = math.Max(0, math.Min(1, dot/float64(l*l)))
		}
		offsetM += float64(t * l)
		diff := math.Mod(math.Abs(*headingDeg-geo.HeadingDeg(a, b)), fullTurnDeg)
		if diff > halfTurnDeg {
			diff = fullTurnDeg - diff
		}
		dir := geo.SignReverse
		if diff <= sameDirectionDeg {
			dir = geo.SignForward
		}
		if sign := geo.SignLimit(signs, best.ID, offsetM, dir); sign != nil {
			return &RoadLimit{Kmh: sign.Kmh, Ref: sign.ID, SegmentID: best.ID}
		}
	}
	return &RoadLimit{Kmh: best.SpeedLimitKmh, Ref: best.ID, SegmentID: best.ID}
}
