// Package sitectx is the worker's static site context: units with their model, fleets, materials, road and
// geofence geometry, locator and the effective rules, loaded from the database at start and reloaded in place
// when the web app says something changed. Port of apps/worker/src/context.ts without the telemetry
// interpreter, which the processor owns. The Ordered maps and the Ctx fields keep their identity across
// reloads (like the old Map objects), so everything holding the *Ctx sees the new content.
// A Ctx is not safe for concurrent use: the worker touches it from one goroutine.
package sitectx

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

// Roster is the default operator per crew of a unit.
type Roster struct{ A, B *string }

// FuelSpec is `specs.fuel` of an equipment model.
type FuelSpec struct {
	WorkingLph  float64 `json:"working_lph"`
	IdleLph     float64 `json:"idle_lph"`
	ReturnRatio float64 `json:"return_ratio"`
}

// UnitSpecs is the part of `equipment_model.specs` the worker reads (W:context.ts:44).
type UnitSpecs struct {
	Payload       map[string]float64 `json:"payload"`
	PayloadSource string             `json:"payload_source"` // plm, weighbridge or nominal
	Fuel          *FuelSpec          `json:"fuel"`
	// Passes is `specs.passes` of a loader (bucket passes per truck model), kept raw: dispatch reads its keys.
	Passes json.RawMessage `json:"passes"`
	// TankL is the tank capacity (L), the base of the fuel level percent; 0 when the model has none.
	TankL float64 `json:"tank_l"`
}

// UnitInfo is an active unit with its model (W:context.ts:41).
type UnitInfo struct {
	ID      string
	Cls     string
	ModelID string
	Specs   UnitSpecs
	FleetID *string
	// DumpGeofenceID is this truck's own dump area (Assign, `fleet_assignment.dump_geofence_id`); nil = the fleet's.
	DumpGeofenceID *string
	Roster         Roster
	// InitialStatus and InitialReason come from units.json, `operating` and nil when the unit is not in it.
	InitialStatus string
	InitialReason *string
}

// FleetCalibration is `fleet.calibration`.
type FleetCalibration struct {
	LoadMin             float64 `json:"load_min"`
	CycleTimeMinNoQueue float64 `json:"cycle_time_min_no_queue"`
	TruckModel          string  `json:"truck_model"`
}

// FleetInfo is one fleet row (W:context.ts:54).
type FleetInfo struct {
	ID             string
	Name           string
	LoaderUnitID   string
	MaterialCode   string
	IsActive       bool
	LoadGeofenceID *string
	DumpGeofenceID *string
	Calibration    FleetCalibration
}

// MaterialInfo is one material row (old MaterialRow).
type MaterialInfo struct {
	Code           string
	Name           string
	Kind           string
	Unit           string
	DensityTPerBcm *float64
	Color          string
	Sort           int
	IsActive       bool
}

// RoadRow is a road segment as the worker reads it (old RoadSegmentRow): active and inactive ones.
type RoadRow struct {
	ID            string
	RoadCode      string
	RoadName      string
	FromNode      string
	ToNode        string
	Kind          string
	LengthM       float64
	SpeedLimitKmh float64
	WidthM        *float64
	IsActive      bool
	Coordinates   []geo.LonLat
}

// GeofenceRow is a geofence row as the worker reads it (old GeofenceRow): the input of the geofence index.
type GeofenceRow = geo.GeofenceInput

// UnitStatusView is the id and live status of a unit, what the KPI code and the processor pass around.
type UnitStatusView struct {
	ID     string
	Status mining.UnitStatus
}

// Ordered is a map that iterates in insertion order, like a JS Map: setting an existing key keeps its place,
// deleting and setting it again appends. The zero value is not usable, use NewOrdered.
type Ordered[V any] struct {
	keys []string
	m    map[string]V
}

// NewOrdered returns an empty Ordered.
func NewOrdered[V any]() *Ordered[V] { return &Ordered[V]{m: map[string]V{}} }

// Get returns the value of id.
func (o *Ordered[V]) Get(id string) (V, bool) {
	v, ok := o.m[id]
	return v, ok
}

// Set stores v under id.
func (o *Ordered[V]) Set(id string, v V) {
	if _, ok := o.m[id]; !ok {
		o.keys = append(o.keys, id)
	}
	o.m[id] = v
}

// Delete removes id; a missing id is ignored.
func (o *Ordered[V]) Delete(id string) {
	if _, ok := o.m[id]; !ok {
		return
	}
	delete(o.m, id)
	i := slices.Index(o.keys, id) // shortcut: O(n), fine for tens of units
	o.keys = slices.Delete(o.keys, i, i+1)
}

// Each calls fn for every entry in order. fn may Delete entries (a deleted one not yet reached is skipped);
// entries added during the walk are not visited (a JS Map would visit them).
func (o *Ordered[V]) Each(fn func(id string, v V)) {
	for _, k := range slices.Clone(o.keys) {
		if v, ok := o.m[k]; ok {
			fn(k, v)
		}
	}
}

// Len is the number of entries.
func (o *Ordered[V]) Len() int { return len(o.keys) }

// Clear removes every entry.
func (o *Ordered[V]) Clear() {
	o.keys = o.keys[:0]
	clear(o.m)
}

// Ctx is the site context (W:context.ts:69).
type Ctx struct {
	Profile string
	// Cfg is site.json with the Pengaturan overrides applied; BaseRules and BaseTargets are the file's own.
	Cfg         siteconfig.Config
	BaseRules   siteconfig.Rules
	BaseTargets []siteconfig.Target
	Proj        geo.Projection
	Units       *Ordered[UnitInfo]
	Fleets      *Ordered[FleetInfo]
	Materials   *Ordered[MaterialInfo]
	// Payloads is the nominal payload per model and material, by model then material sort.
	Payloads     []mining.PayloadRow
	GeofenceRows []GeofenceRow
	Geofences    *geo.GeofenceIndex
	Roads        []RoadRow
	Signs        []geo.SpeedSign
	Locator      *geo.Locator
	// Nodes are the road node points in local metres: targets of go_to and follow_route commands.
	Nodes *Ordered[geo.XY]
	// DumpPoints is the dump point of each dumping geofence that has a road node.
	DumpPoints *Ordered[geo.XY]

	initial map[string]siteconfig.UnitInitial
	warned  map[string]struct{} // model|material pairs already warned about, emptied by ReloadMaterials
}

// The methods that read the database (Load, ReloadUnits, ReloadRoads, ReloadGeofences, ReloadMaterials,
// ReloadRules) and ActiveProfile are in repository.go.

func buildLocator(roads []RoadRow, nodes []geo.RoadNode, gfs []GeofenceRow) (*geo.Locator, error) {
	g := geo.SiteGeo{Nodes: nodes}
	for _, r := range roads {
		if r.IsActive {
			g.Segments = append(g.Segments, geo.RoadSegment{
				ID: r.ID, Road: r.RoadCode, RoadName: r.RoadName, FromNode: r.FromNode, ToNode: r.ToNode, Kind: r.Kind,
				LengthM: r.LengthM, SpeedLimitKmh: r.SpeedLimitKmh, WidthM: r.WidthM, Coordinates: r.Coordinates,
			})
		}
	}
	for _, f := range gfs {
		active := f.IsActive
		g.Geofences = append(g.Geofences, geo.AreaFeature{
			ID: f.ID, Name: f.Name, Type: f.Type, SpeedLimitKmh: f.SpeedLimitKmh, Active: &active, Geometry: f.Geometry,
		})
	}
	return geo.NewLocator(g)
}

// rebuildDumpPoints refills DumpPoints from the dumping geofences that have a road node, so the interpreter
// holding the map sees the new dump points at once.
func (c *Ctx) rebuildDumpPoints() {
	c.DumpPoints.Clear()
	for _, g := range c.GeofenceRows {
		if g.NodeID == nil || g.Type != geo.GeofenceDumping {
			continue
		}
		if pt, ok := c.Nodes.Get(*g.NodeID); ok {
			c.DumpPoints.Set(g.ID, pt)
		}
	}
}

// PayloadFor is the nominal payload of a model and material. A pair without a row falls back to the first
// payload of the model (never 0 when the model has one) and warns once per pair until ReloadMaterials.
func (c *Ctx) PayloadFor(modelID, materialCode string, log *slog.Logger) float64 {
	r := mining.NominalPayloadFor(c.Payloads, modelID, materialCode)
	if r.Source != mining.PayloadExact {
		key := modelID + "|" + materialCode
		if c.warned == nil {
			c.warned = map[string]struct{}{}
		}
		if _, seen := c.warned[key]; !seen {
			c.warned[key] = struct{}{}
			if log != nil {
				log.Warn("payload model + material belum diisi", "modelId", modelID, "materialCode", materialCode, "source", string(r.Source))
			}
		}
	}
	return r.Payload
}

// DefaultMaterialCode is the material of a cycle without a fleet material: the main active waste, else the
// first material by sort then code (inactive ones included, like the old code), else OB.
func (c *Ctx) DefaultMaterialCode() string {
	list := make([]MaterialInfo, 0, c.Materials.Len())
	c.Materials.Each(func(_ string, m MaterialInfo) { list = append(list, m) })
	views := make([]mining.MaterialView, len(list))
	for i, m := range list {
		views[i] = mining.MaterialView{Code: m.Code, Kind: m.Kind, Sort: float64(m.Sort), Active: m.IsActive}
	}
	if w, ok := mining.PrimaryWaste(views); ok {
		return w.Code
	}
	// The old fallback orders codes with localeCompare, not with the `<` that primaryWaste uses.
	slices.SortStableFunc(list, func(a, b MaterialInfo) int {
		return cmp.Or(cmp.Compare(a.Sort, b.Sort), localeCompare(a.Code, b.Code))
	})
	if len(list) == 0 {
		return "OB"
	}
	return list[0].Code
}

// punctOrder is the order of ASCII punctuation in the ICU root collation, which is below digits and letters.
const punctOrder = " _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$"

// Primary ranks: ASCII punctuation is 0..len(punctOrder), then digits, letters, everything else by code point.
const (
	digitRank  = 100
	letterRank = 200
	otherRank  = 1000
)

func primaryRank(r rune) int {
	switch {
	case r >= '0' && r <= '9':
		return digitRank + int(r-'0')
	case r >= 'a' && r <= 'z':
		return letterRank + int(r-'a')
	case r >= 'A' && r <= 'Z':
		return letterRank + int(r-'A')
	}
	if i := strings.IndexRune(punctOrder, r); i >= 0 {
		return i
	}
	return otherRank + int(r)
}

// localeCompare is JS `a.localeCompare(b)` (ICU root collation) for ASCII codes: punctuation, then digits, then
// letters ignoring case, and on a tie lowercase before uppercase.
// shortcut: exact only for ASCII (material codes are A-Z, 0-9 and _); accents and other scripts compare by code point after the letters, upgrade with golang.org/x/text/collate if codes ever need it.
func localeCompare(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	for i := range min(len(ra), len(rb)) {
		if d := cmp.Compare(primaryRank(ra[i]), primaryRank(rb[i])); d != 0 {
			return d
		}
	}
	if d := cmp.Compare(len(ra), len(rb)); d != 0 {
		return d
	}
	for i := range ra {
		if ra[i] != rb[i] {
			if unicode.IsLower(ra[i]) {
				return -1
			}
			return 1
		}
	}
	return 0
}
