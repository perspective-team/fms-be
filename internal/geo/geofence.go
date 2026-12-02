package geo

// GeofenceType is the geofence.type column.
type GeofenceType string

// Geofence types.
const (
	GeofenceLoading     GeofenceType = "loading"
	GeofenceDumping     GeofenceType = "dumping"
	GeofenceCheckpoint  GeofenceType = "checkpoint"
	GeofenceSpeedZone   GeofenceType = "speed_zone"
	GeofenceRestricted  GeofenceType = "restricted"
	GeofenceFacility    GeofenceType = "facility"
	GeofenceDestination GeofenceType = "destination"
)

// GeofenceInput is one geofence row as the worker loads it (geometry in lon/lat).
type GeofenceInput struct {
	ID, Name      string
	Type          GeofenceType
	SpeedLimitKmh *float64
	MaterialCode  *string
	LoaderUnitID  *string
	NodeID        *string
	// ParentID is the work area that owns a destination box.
	ParentID *string
	IsActive bool
	Props    map[string]any
	Geometry Polygons
}

// Geofence is a GeofenceInput projected to metres, with its bounding box.
type Geofence struct {
	ID, Name      string
	Type          GeofenceType
	SpeedLimitKmh *float64
	MaterialCode  *string
	LoaderUnitID  *string
	NodeID        *string
	ParentID      *string
	IsActive      bool
	Props         map[string]any
	Polys         [][][]XY
	BBox          BBox
}

// GeofenceIndex answers "which zones hold this point" quickly (metres + bbox pre-check).
type GeofenceIndex struct {
	proj Projection
	list []*Geofence
	// dest maps parentId to the active destination box whose parent is active too.
	dest map[string]*Geofence
}

// NewGeofenceIndex builds an index over in.
func NewGeofenceIndex(p Projection, in []GeofenceInput) *GeofenceIndex {
	idx := &GeofenceIndex{proj: p}
	idx.Load(in)
	return idx
}

// Load replaces the indexed geofences in place. It is not safe concurrently with readers: to
// reload while serving, build a new index and swap it in (for example an atomic.Pointer).
func (x *GeofenceIndex) Load(in []GeofenceInput) {
	x.list = make([]*Geofence, 0, len(in))
	active := map[string]bool{}
	for _, g := range in {
		polys := make([][][]XY, len(g.Geometry))
		var flat []XY
		for i, rings := range g.Geometry {
			polys[i] = make([][]XY, len(rings))
			for j, ring := range rings {
				polys[i][j] = make([]XY, len(ring))
				for k, c := range ring {
					polys[i][j][k] = x.proj.ToXY(c[0], c[1])
				}
				flat = append(flat, polys[i][j]...)
			}
		}
		x.list = append(x.list, &Geofence{
			ID: g.ID, Name: g.Name, Type: g.Type, SpeedLimitKmh: g.SpeedLimitKmh, MaterialCode: g.MaterialCode,
			LoaderUnitID: g.LoaderUnitID, NodeID: g.NodeID, ParentID: g.ParentID, IsActive: g.IsActive,
			Props: g.Props, Polys: polys, BBox: BBoxOf(flat),
		})
		if g.IsActive {
			active[g.ID] = true
		}
	}
	x.dest = map[string]*Geofence{}
	for _, g := range x.list {
		// Later boxes overwrite earlier ones for the same parent, like new Map(entries).
		if g.Type == GeofenceDestination && g.IsActive && g.ParentID != nil && *g.ParentID != "" && active[*g.ParentID] {
			x.dest[*g.ParentID] = g
		}
	}
}

// DestinationOf is the destination box of a work area, or nil unless both are active.
func (x *GeofenceIndex) DestinationOf(parentID string) *Geofence {
	return x.dest[parentID]
}

// All returns the geofences in input order.
func (x *GeofenceIndex) All() []*Geofence {
	return x.list
}

// Get returns the first geofence with the id, or nil.
func (x *GeofenceIndex) Get(id string) *Geofence {
	for _, g := range x.list {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// Containing returns the active geofences holding p, in index order: inside an outer ring and
// outside all of that polygon's holes.
func (x *GeofenceIndex) Containing(p XY) []*Geofence {
	var out []*Geofence
	for _, g := range x.list {
		if !g.IsActive || !InBBox(p, g.BBox, 0) {
			continue
		}
		for _, rings := range g.Polys {
			if len(rings) > 0 && PointInRing(p, rings[0]) && !inAnyRing(p, rings[1:]) {
				out = append(out, g)
				break
			}
		}
	}
	return out
}

func inAnyRing(p XY, rings [][]XY) bool {
	for _, h := range rings {
		if PointInRing(p, h) {
			return true
		}
	}
	return false
}

// ZoneLimit is the strictest speed limit of speed_zone, loading, dumping and facility zones,
// with the id of its zone; on a tie the first zone wins.
func (x *GeofenceIndex) ZoneLimit(zones []*Geofence) (kmh float64, ref string, ok bool) {
	for _, g := range zones {
		switch g.Type {
		case GeofenceSpeedZone, GeofenceLoading, GeofenceDumping, GeofenceFacility:
		default:
			continue
		}
		if g.SpeedLimitKmh == nil {
			continue
		}
		if !ok || *g.SpeedLimitKmh < kmh {
			kmh, ref, ok = *g.SpeedLimitKmh, g.ID, true
		}
	}
	return kmh, ref, ok
}
