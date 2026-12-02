package geo

import (
	"math"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// STA (chainage) per road code, computed from geometry (old sta.ts). Zero is the end of the chain
// that is only a from_node (HR-01: ROM, the same as the KM markers).

const (
	staSlack      = 1e-6 // end and shared-node tolerance (m)
	staStartSlack = 1e-9 // first-step tolerance
	staM100       = 100
	uprightDeg    = 90
)

// StaSegment is a road segment as sta.ts sees it. Active nil means active.
type StaSegment struct {
	ID, Road, FromNode, ToNode string
	Coordinates                []LonLat
	Active                     *bool
}

// ChainItem is one segment in a chain: Reversed when walked from to_node to from_node.
type ChainItem struct {
	ID       string
	Reversed bool
	StartM   float64
	LengthM  float64
}

// RoadChain is one connected walk of a road code from StartNode.
type RoadChain struct {
	Road, StartNode string
	Items           []ChainItem
}

// StaPoint is an automatic STA label point. Rot is the label angle along the road (degrees
// clockwise from east), kept in -90..89 so the text stays upright.
type StaPoint struct {
	Road      string  `json:"road"`
	M         float64 `json:"m"`
	Label     string  `json:"label"`
	M100      bool    `json:"m100"`
	SegmentID string  `json:"segmentId"`
	Lon       float64 `json:"lon"`
	Lat       float64 `json:"lat"`
	Rot       float64 `json:"rot"`
}

func lineLength(coords []LonLat, proj Projection) float64 {
	m := 0.0
	for i := 1; i < len(coords); i++ {
		a, b := coords[i-1], coords[i]
		m += float64(Dist(proj.ToXY(a[0], a[1]), proj.ToXY(b[0], b[1]))) // float64(): no FMA with Hypot's last product
	}
	return m
}

// ChainRoad chains the segments of every road code (roads in first-seen order, segments by id).
// A branch or gap in one code starts a new chain from 0.
func ChainRoad(segs []StaSegment, proj Projection) []RoadChain {
	var roads []string
	groups := map[string][]StaSegment{}
	for _, s := range segs {
		if _, ok := groups[s.Road]; !ok {
			roads = append(roads, s.Road)
		}
		groups[s.Road] = append(groups[s.Road], s)
	}
	var out []RoadChain
	for _, road := range roads {
		out = append(out, chainOne(road, groups[road], proj)...)
	}
	return out
}

func chainOne(road string, list []StaSegment, proj Projection) []RoadChain {
	sorted := slices.Clone(list)
	slices.SortStableFunc(sorted, func(a, b StaSegment) int { return strings.Compare(a.ID, b.ID) })
	adj := map[string][]StaSegment{}
	for _, s := range sorted {
		adj[s.FromNode] = append(adj[s.FromNode], s)
		adj[s.ToNode] = append(adj[s.ToNode], s)
	}
	visited := map[string]bool{}
	var out []RoadChain
	for len(visited) < len(sorted) {
		var left []StaSegment
		toNodes := map[string]bool{}
		for _, s := range sorted {
			if !visited[s.ID] {
				left = append(left, s)
				toNodes[s.ToNode] = true
			}
		}
		if len(left) == 0 {
			// Only reachable with duplicate ids, where the old code threw (left[0] undefined).
			break
		}
		start := left[0].FromNode
		if i := slices.IndexFunc(left, func(s StaSegment) bool { return !toNodes[s.FromNode] }); i >= 0 {
			start = left[i].FromNode
		}
		chain := RoadChain{Road: road, StartNode: start}
		cur, m := start, 0.0
		for {
			i := slices.IndexFunc(adj[cur], func(s StaSegment) bool { return !visited[s.ID] })
			if i < 0 {
				break
			}
			next := adj[cur][i]
			visited[next.ID] = true
			reversed := next.FromNode != cur
			lengthM := lineLength(next.Coordinates, proj)
			chain.Items = append(chain.Items, ChainItem{ID: next.ID, Reversed: reversed, StartM: m, LengthM: lengthM})
			m += lengthM
			if reversed {
				cur = next.FromNode
			} else {
				cur = next.ToNode
			}
		}
		out = append(out, chain)
	}
	return out
}

// uprightRot is the MapLibre text-rotate angle of a to b, flipped so text is never upside down.
func uprightRot(a, b XY) float64 {
	r := (-math.Atan2(b.Y-a.Y, b.X-a.X) * halfTurnDeg) / math.Pi
	if r >= uprightDeg {
		r -= halfTurnDeg
	}
	if r < -uprightDeg {
		r += halfTurnDeg
	}
	return r
}

// along is the point at distance d from the start of pts, with the label angle there.
// Empty pts give NaN (the old code read undefined), one point gives that point with rot 0.
func along(pts []XY, d float64) (XY, float64) {
	acc := 0.0
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		l := float64(Dist(a, b))
		if acc+l >= d {
			t := 0.0
			if l > 0 {
				t = (d - acc) / l
			}
			return XY{a.X + float64((b.X-a.X)*t), a.Y + float64((b.Y-a.Y)*t)}, uprightRot(a, b)
		}
		acc += l
	}
	switch n := len(pts); n {
	case 0:
		return XY{math.NaN(), math.NaN()}, 0
	case 1:
		return pts[0], 0
	default:
		return pts[n-1], uprightRot(pts[n-2], pts[n-1])
	}
}

// StaPoints places an STA point every step m along each road chain. Inactive segments get no
// points but still count in the chain. A step that is not positive (or NaN) gives no points.
func StaPoints(segs []StaSegment, step float64, proj Projection) []StaPoint {
	if !(step > 0) {
		// The old loop produced nothing for 0 or NaN and never ended for a negative step.
		return nil
	}
	byID := map[string]StaSegment{}
	for _, s := range segs {
		byID[s.ID] = s
	}
	var out []StaPoint
	for _, chain := range ChainRoad(segs, proj) {
		for idx, it := range chain.Items {
			s := byID[it.ID]
			if s.Active != nil && !*s.Active {
				continue
			}
			out = appendItemPoints(out, chain.Road, s, it, idx, step, proj)
		}
	}
	return out
}

func appendItemPoints(out []StaPoint, road string, s StaSegment, it ChainItem, idx int, step float64, proj Projection) []StaPoint {
	coords := s.Coordinates
	if it.Reversed {
		coords = slices.Clone(coords)
		slices.Reverse(coords)
	}
	pts := make([]XY, len(coords))
	for i, c := range coords {
		pts[i] = proj.ToXY(c[0], c[1])
	}
	end := it.StartM + it.LengthM
	for k := math.Ceil(it.StartM/step - staStartSlack); k*step <= end+staSlack; k++ {
		m := float64(k * step)
		// a point on a shared node belongs to the first segment only
		if idx > 0 && math.Abs(m-it.StartM) < staSlack {
			continue
		}
		p, rawRot := along(pts, m-it.StartM)
		ll := proj.ToLonLat(p.X, p.Y)
		rot := jsmath.Round(rawRot)
		if rot == uprightDeg {
			rot = -uprightDeg
		}
		out = append(out, StaPoint{
			Road: road, M: m, Label: format.Sta(m), M100: math.Mod(m, staM100) == 0,
			SegmentID: s.ID, Lon: ll[0], Lat: ll[1], Rot: rot,
		})
	}
	return out
}

// ChainOffsetAt is the road chainage offsetM from the from_node of segment segmentID; false when
// there is no such segment.
func ChainOffsetAt(segs []StaSegment, segmentID string, offsetM float64, proj Projection) (float64, bool) {
	i := slices.IndexFunc(segs, func(x StaSegment) bool { return x.ID == segmentID })
	if i < 0 {
		return 0, false
	}
	var same []StaSegment
	for _, x := range segs {
		if x.Road == segs[i].Road {
			same = append(same, x)
		}
	}
	for _, chain := range ChainRoad(same, proj) {
		for _, it := range chain.Items {
			if it.ID == segmentID {
				if it.Reversed {
					return it.StartM + it.LengthM - offsetM, true
				}
				return it.StartM + offsetM, true
			}
		}
	}
	return 0, false
}
