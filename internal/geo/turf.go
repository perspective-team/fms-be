package geo

import "math"

// Hand ports of turf 7.4 (@turf/helpers, @turf/distance, @turf/length, @turf/nearest-point-on-line)
// as location.ts calls them. Products that are added are wrapped in float64() so arm64 does not
// fuse them into FMA, which V8 does not do. Go sin/cos/atan2/asin may differ from V8 in the last bit.

const (
	earthRadius = 6371008.8
	// fullTurnRad is 2*Pi; doubling is exact, so the constant equals JS 2 * Math.PI.
	fullTurnRad = 2 * math.Pi
	halve       = 2
)

// turfMeters and turfKilometers are turf's length factors (radians to length). The division runs
// on a float64 variable like JS does; a constant expression would be rounded only once.
func turfMeters() float64 { return earthRadius }

func turfKilometers() float64 {
	r := float64(earthRadius)
	return r / metersPerKm
}

// degreesToRadians keeps turf's % 360 (math.Mod has JS % semantics for finite and infinite input).
func degreesToRadians(deg float64) float64 {
	return (math.Mod(deg, fullTurnDeg) * math.Pi) / halfTurnDeg
}

// radiansToDegrees keeps turf's % (2*Pi).
func radiansToDegrees(rad float64) float64 {
	return (math.Mod(rad, fullTurnRad) * halfTurnDeg) / math.Pi
}

// turfDistance is turf distance (haversine), in the unit of factor.
func turfDistance(a, b LonLat, factor float64) float64 {
	dLat := degreesToRadians(b[1] - a[1])
	dLon := degreesToRadians(b[0] - a[0])
	lat1 := degreesToRadians(a[1])
	lat2 := degreesToRadians(b[1])
	sLat := math.Sin(dLat / halve)
	sLon := math.Sin(dLon / halve)
	h := float64(sLat*sLat) + float64(float64(float64(sLon*sLon)*math.Cos(lat1))*math.Cos(lat2))
	// outer float64(): callers add the result, which must not fuse with this product
	return float64(float64(halve*math.Atan2(math.Sqrt(h), math.Sqrt(1-h))) * factor)
}

// turfLength is turf length of a LineString: segment distances summed in order from 0.
func turfLength(line []LonLat, factor float64) float64 {
	sum := 0.0
	for i := 1; i < len(line); i++ {
		sum += turfDistance(line[i-1], line[i], factor)
	}
	return sum
}

// nearestPointOnLine is turf nearestPointOnLine on one LineString: the closest point, its distance
// along the line (location) and from p (dist), in the unit of factor. A line with fewer than two
// positions gives (+Inf, +Inf), -1, +Inf like turf.
func nearestPointOnLine(line []LonLat, p LonLat, factor float64) (pt LonLat, location, dist float64) {
	pt, location, dist = LonLat{math.Inf(1), math.Inf(1)}, -1, math.Inf(1)
	total := 0.0
	for i := 0; i+1 < len(line); i++ {
		start, stop := line[i], line[i+1]
		segLen := turfDistance(start, stop, factor)
		var at LonLat
		switch {
		case stop == p:
			at = stop
		case start == p:
			at = start
		default:
			at = nearestPointOnSegment(start, stop, p)
		}
		if d := turfDistance(p, at, factor); d < dist {
			pt, location, dist = at, total+turfDistance(start, at, factor), d
		}
		total += segLen
	}
	return pt, location, dist
}

type vec3 [3]float64

func dot(a, b vec3) float64 {
	return float64(a[0]*b[0]) + float64(a[1]*b[1]) + float64(a[2]*b[2])
}

func cross(a, b vec3) vec3 {
	return vec3{
		float64(a[1]*b[2]) - float64(a[2]*b[1]),
		float64(a[2]*b[0]) - float64(a[0]*b[2]),
		float64(a[0]*b[1]) - float64(a[1]*b[0]),
	}
}

func normalize(v vec3) vec3 {
	mag := math.Sqrt(float64(v[0]*v[0]) + float64(v[1]*v[1]) + float64(v[2]*v[2]))
	return vec3{v[0] / mag, v[1] / mag, v[2] / mag}
}

func lngLatToVector(a LonLat) vec3 {
	lat := degreesToRadians(a[1])
	lng := degreesToRadians(a[0])
	return vec3{math.Cos(lat) * math.Cos(lng), math.Cos(lat) * math.Sin(lng), math.Sin(lat)}
}

func vectorToLngLat(v vec3) LonLat {
	z := math.Min(math.Max(v[2], -1), 1)
	return LonLat{radiansToDegrees(math.Atan2(v[1], v[0])), radiansToDegrees(math.Asin(z))}
}

// nearestPointOnSegment is turf 7.4's great-circle projection of c on the arc a-b.
func nearestPointOnSegment(posA, posB, posC LonLat) LonLat {
	a, b, c := lngLatToVector(posA), lngLatToVector(posB), lngLatToVector(posC)
	axis := cross(a, b)
	if axis == (vec3{}) {
		if dot(a, b) > 0 {
			return posB
		}
		return posC
	}
	target := cross(axis, c)
	if target == (vec3{}) {
		return posB
	}
	i1 := normalize(cross(target, axis))
	i2 := vec3{-i1[0], -i1[1], -i1[2]}
	i := i2
	if dot(c, i1) > dot(c, i2) {
		i = i1
	}
	axisNorm := normalize(axis)
	if dot(cross(a, i), axisNorm) >= 0 && dot(cross(i, b), axisNorm) >= 0 {
		return vectorToLngLat(i)
	}
	if dot(a, c) > dot(b, c) {
		return posA
	}
	return posB
}
