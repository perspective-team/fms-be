package geo

import (
	"errors"
	"math"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Human location labels and HR-01 KM linear referencing (old location.ts). Labels are Indonesian:
// the worker, the only caller, always ran in id.

// MainRoad is the main road with KM markers, KM 0 at ROM.
const MainRoad = "HR-01"

const (
	metersPerKm      = 1000
	onRoadExtraM     = 25  // tolerance beyond half the road width to still count as on the road
	nearNodeM        = 450 // radius of the "(dekat X)" suffix
	atNodeM          = 60  // closer than this to a road end node: just the node name
	defaultRoadWidth = 20
	kmStep           = 10
	unknownLabel     = "Lokasi tidak dikenal"
	minLinePositions = 2
)

// RoadSegment is one road segment (road-network feature). WidthM nil means 20 m.
type RoadSegment struct {
	ID, Road, RoadName, FromNode, ToNode, Kind string
	LengthM, SpeedLimitKmh                     float64
	WidthM                                     *float64
	Coordinates                                []LonLat
}

// RoadNode is one road node (road-nodes feature).
type RoadNode struct {
	ID, Kind, Name string
	Coordinates    LonLat
}

// AreaFeature is one geofence feature. Active nil means active.
type AreaFeature struct {
	ID, Type, Name string
	SpeedLimitKmh  *float64
	Active         *bool
	Geometry       Polygons
}

// SiteGeo is the site geometry the locator works on.
type SiteGeo struct {
	Segments  []RoadSegment
	Nodes     []RoadNode
	Geofences []AreaFeature
}

// LocationInfo is the result of Describe. Km is set only on HR-01, DistanceToRoadM is the
// distance to the nearest road centre line.
type LocationInfo struct {
	Label           string   `json:"label"`
	Km              *float64 `json:"km"`
	RoadCode        *string  `json:"roadCode"`
	SegmentID       *string  `json:"segmentId"`
	GeofenceID      *string  `json:"geofenceId"`
	DistanceToRoadM *float64 `json:"distanceToRoadM"`
}

// Locator describes positions on one site. Build it with NewLocator; it is read-only afterwards.
// It shares the caller's SiteGeo slices (no copy): do not modify them while the Locator is in use.
type Locator struct {
	geo       SiteGeo
	main      []LonLat
	mainLenKm float64
	nodeByID  map[string]RoadNode
}

// NewLocator builds the HR-01 polyline (chained from KM 0, not by id) and the node lookup.
func NewLocator(g SiteGeo) (*Locator, error) {
	var parts []StaSegment
	byID := map[string]RoadSegment{}
	for _, s := range g.Segments {
		if s.Road == MainRoad {
			parts = append(parts, StaSegment{ID: s.ID, Road: s.Road, FromNode: s.FromNode, ToNode: s.ToNode, Coordinates: s.Coordinates})
			byID[s.ID] = s
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("Jalan " + MainRoad + " tidak ada di data jalan") //nolint:staticcheck // ST1005: the old domain's message, word for word
	}
	var main []LonLat
	if chains := ChainRoad(parts, NewProjection(SiteOrigin)); len(chains) > 0 {
		for _, it := range chains[0].Items {
			c := byID[it.ID].Coordinates
			if it.Reversed {
				c = reversed(c)
			}
			if len(main) > 0 && len(c) > 0 {
				c = c[1:]
			}
			main = append(main, c...)
		}
	}
	if len(main) < minLinePositions {
		return nil, errors.New("coordinates must be an array of two or more positions") // turf lineString
	}
	l := &Locator{geo: g, main: main, mainLenKm: turfLength(main, turfKilometers()), nodeByID: map[string]RoadNode{}}
	for _, n := range g.Nodes {
		l.nodeByID[n.ID] = n
	}
	return l, nil
}

func reversed(c []LonLat) []LonLat {
	out := make([]LonLat, len(c))
	for i, p := range c {
		out[len(c)-1-i] = p
	}
	return out
}

// MainRoadLengthM is the length of HR-01 in metres.
func (l *Locator) MainRoadLengthM() float64 { return float64(l.mainLenKm * metersPerKm) }

// NearestSegment is the closest road segment (first wins on a tie) and its distance in metres.
// NewLocator guarantees at least one segment. A NaN coordinate (the old turf point() threw) gives
// the first segment and +Inf.
func (l *Locator) NearestSegment(lon, lat float64) (RoadSegment, float64) {
	p := LonLat{lon, lat}
	best, bestD := 0, 0.0
	for i, s := range l.geo.Segments {
		_, _, d := nearestPointOnLine(s.Coordinates, p, turfMeters())
		if i == 0 || d < bestD {
			best, bestD = i, d
		}
	}
	return l.geo.Segments[best], bestD
}

// nearestNode is the closest node (first wins on a tie); ok is false without nodes.
func nearestNode(nodes []RoadNode, p LonLat) (n RoadNode, d float64, ok bool) {
	for _, c := range nodes {
		if cd := turfDistance(p, c.Coordinates, turfMeters()); !ok || cd < d {
			n, d, ok = c, cd, true
		}
	}
	return n, d, ok
}

func roadWidth(s RoadSegment) float64 {
	w := float64(defaultRoadWidth)
	if s.WidthM != nil {
		w = *s.WidthM
	}
	return float64(w/halve) + onRoadExtraM // w/2 becomes w*0.5; float64() keeps it out of an FMA
}

func isNamedArea(t string) bool { return t == "loading" || t == "dumping" || t == "facility" }

// Describe gives the label of a position: a named area, `HR-01 KM 5,0 (dekat X)`, `HR-02, 600 m
// dari X`, or `600 m dari X`. A NaN coordinate (the old turf point() threw) gives the unknown label.
func (l *Locator) Describe(lon, lat float64) LocationInfo {
	if math.IsNaN(lon) || math.IsNaN(lat) {
		return LocationInfo{Label: unknownLabel}
	}
	p := LonLat{lon, lat}

	// 1. inside a named area (loading, dumping, facility)
	for _, g := range l.geo.Geofences {
		if (g.Active != nil && !*g.Active) || !isNamedArea(g.Type) || !BooleanPointInPolygon(p, g.Geometry) {
			continue
		}
		seg, d := l.NearestSegment(lon, lat)
		return LocationInfo{Label: g.Name, RoadCode: &seg.Road, SegmentID: &seg.ID, GeofenceID: &g.ID, DistanceToRoadM: &d}
	}

	seg, d := l.NearestSegment(lon, lat)
	onRoad := d <= roadWidth(seg)
	near, nearD, hasNear := nearestNode(l.geo.Nodes, p)
	nearLabel := ""
	if hasNear && nearD <= nearNodeM {
		nearLabel = " (dekat " + near.Name + ")"
	}

	switch {
	case onRoad && seg.Road == MainRoad: // 2. on HR-01: KM by linear referencing
		_, loc, _ := nearestPointOnLine(l.main, p, turfKilometers())
		km := min(l.mainLenKm, max(0, loc))
		rounded := jsmath.Round(float64(km*kmStep)) / kmStep
		road := MainRoad
		return LocationInfo{Label: MainRoad + " " + format.Km(i18n.LocaleID, km) + nearLabel, Km: &rounded, RoadCode: &road, SegmentID: &seg.ID, DistanceToRoadM: &d}
	case onRoad: // 3. on another road: "HR-02, 600 m dari Simpang Tengah"
		return LocationInfo{Label: l.sideRoadLabel(seg, p), RoadCode: &seg.Road, SegmentID: &seg.ID, DistanceToRoadM: &d}
	}

	// 4. fallback: nearest node and distance
	label := unknownLabel
	if hasNear {
		label = format.Distance(i18n.LocaleID, nearD) + " dari " + near.Name
	}
	return LocationInfo{Label: label, DistanceToRoadM: &d}
}

// sideRoadLabel names the closer existing end node of seg: `HR-02, Simpang Tengah` under 60 m,
// else `HR-02, 600 m dari Simpang Tengah`; just the road code when neither end node exists.
func (l *Locator) sideRoadLabel(seg RoadSegment, p LonLat) string {
	var ends []RoadNode
	for _, id := range []string{seg.FromNode, seg.ToNode} {
		if n, ok := l.nodeByID[id]; ok {
			ends = append(ends, n)
		}
	}
	ref, d, ok := nearestNode(ends, p)
	switch {
	case !ok:
		return seg.Road
	case d < atNodeM:
		return seg.Road + ", " + ref.Name
	default:
		return seg.Road + ", " + format.Distance(i18n.LocaleID, d) + " dari " + ref.Name
	}
}

// PointAtKm is the point on HR-01 at km (clamped to the road; NaN gives the last vertex).
func (l *Locator) PointAtKm(km float64) LonLat {
	target := min(l.mainLenKm, max(0, km))
	acc := 0.0
	for i := 1; i < len(l.main); i++ {
		a, b := l.main[i-1], l.main[i]
		d := turfDistance(a, b, turfKilometers())
		if acc+d >= target {
			t := 0.0
			if d > 0 {
				t = (target - acc) / d
			}
			return LonLat{a[0] + float64((b[0]-a[0])*t), a[1] + float64((b[1]-a[1])*t)}
		}
		acc += d
	}
	return l.main[len(l.main)-1]
}
