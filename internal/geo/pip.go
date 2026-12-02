package geo

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
)

// Polygons is a list of polygons, each a list of rings (outer first, then holes), in lon/lat.
type Polygons [][][]LonLat

// ParsePolygonal reads a GeoJSON Polygon or MultiPolygon geometry; other types are an error.
func ParsePolygonal(raw json.RawMessage) (Polygons, error) {
	var head struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("geo: geometry: %w", err)
	}
	switch head.Type {
	case "Polygon":
		var rings [][]LonLat
		if err := json.Unmarshal(head.Coordinates, &rings); err != nil {
			return nil, fmt.Errorf("geo: Polygon coordinates: %w", err)
		}
		return Polygons{rings}, nil
	case "MultiPolygon":
		var polys Polygons
		if err := json.Unmarshal(head.Coordinates, &polys); err != nil {
			return nil, fmt.Errorf("geo: MultiPolygon coordinates: %w", err)
		}
		return polys, nil
	default:
		return nil, fmt.Errorf("geo: geometry type %q is not Polygon or MultiPolygon", head.Type)
	}
}

// BooleanPointInPolygon is turf 7.4 booleanPointInPolygon with ignoreBoundary=false: a point on
// any ring's boundary (holes too) counts as inside. Rings must be closed (PostGIS guarantees it),
// so point-in-polygon-hao's open-ring error is not ported, and an empty ring is skipped where
// hao would throw. A geometry-level GeoJSON bbox member is not honoured. A NaN or infinite point
// is outside (turf returns false; the exact orient2d cannot take it).
func BooleanPointInPolygon(pt LonLat, polys Polygons) bool {
	if !finite(pt[0]) || !finite(pt[1]) {
		return false
	}
	for _, rings := range polys {
		if r := pipHao(pt, rings); r != pipOutside {
			return true
		}
	}
	return false
}

type pipResult int

const (
	pipOutside pipResult = iota
	pipInside
	pipBoundary
)

// pipHao is point-in-polygon-hao 1.2.4: crossings are counted over all rings of the polygon
// together, and any boundary hit returns at once.
func pipHao(p LonLat, rings [][]LonLat) pipResult {
	x, y := p[0], p[1]
	k := 0
	for _, ring := range rings {
		if len(ring) == 0 {
			continue
		}
		u1 := ring[0][0] - x
		v1 := ring[0][1] - y
		for i := 0; i < len(ring)-1; i++ {
			u2 := ring[i+1][0] - x
			v2 := ring[i+1][1] - y
			crossed, boundary := pipEdge(u1, v1, u2, v2)
			if boundary {
				return pipBoundary
			}
			if crossed {
				k++
			}
			u1, v1 = u2, v2
		}
	}
	if k%2 == 0 {
		return pipOutside
	}
	return pipInside
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// spansZero is hao's (b <= 0 && a >= 0) || (a <= 0 && b >= 0) (same test either operand order).
func spansZero(a, b float64) bool {
	return (b <= 0 && a >= 0) || (a <= 0 && b >= 0)
}

// pipEdge is one edge step of hao, with the point moved to the origin.
func pipEdge(u1, v1, u2, v2 float64) (crossed, boundary bool) {
	if v1 == 0 && v2 == 0 {
		return false, spansZero(u1, u2)
	}
	if !spansZero(v1, v2) {
		return false, false
	}
	f := orient2dSign(u1, u2, v1, v2)
	if f == 0 {
		return false, true
	}
	return (f > 0 && v2 > 0 && v1 <= 0) || (f < 0 && v2 <= 0 && v1 > 0), false
}

const (
	// ccwErrBoundA is robust-predicates@3.0.3 orient2d.js (3 + 16 * epsilon) * epsilon with
	// epsilon = 2^-53; the literal is the double JS computes (checked in Node 24).
	ccwErrBoundA = 3.3306690738754716e-16
	// exactPrec holds any product of two float64 mantissas (2 x 53 bits) without rounding.
	exactPrec = 2 * 53
)

// orient2dSign is the sign of robust-predicates orient2d(u1, u2, v1, v2, 0, 0), as hao calls it:
// the sign of u2*v1 - u1*v2. The float filter is the library's; below its error bound the sign
// comes from exact big.Float products instead of the library's adaptive expansion (same sign,
// because with c = (0, 0) all its tails are zero and the expansion is exact).
func orient2dSign(ax, ay, bx, by float64) int {
	detLeft := float64(ay * bx)
	detRight := float64(ax * by)
	det := detLeft - detRight
	detSum := math.Abs(detLeft + detRight)
	if math.Abs(det) >= ccwErrBoundA*detSum {
		switch {
		case det > 0:
			return 1
		case det < 0:
			return -1
		default:
			return 0
		}
	}
	l := new(big.Float).SetPrec(exactPrec).Mul(big.NewFloat(ay), big.NewFloat(bx))
	r := new(big.Float).SetPrec(exactPrec).Mul(big.NewFloat(ax), big.NewFloat(by))
	return l.Cmp(r)
}
