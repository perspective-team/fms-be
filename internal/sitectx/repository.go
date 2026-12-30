package sitectx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

const (
	defaultInitialStatus = "operating" // W:context.ts:203
	queryTimeout         = 10 * time.Second
)

// Load reads the whole context of a site profile.
func Load(ctx context.Context, db dbgen.DBTX, profile string) (*Ctx, error) {
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return nil, err
	}
	initial, err := siteconfig.InitialStatus(profile)
	if err != nil {
		return nil, err
	}
	c := &Ctx{
		Profile:     profile,
		Cfg:         cfg,
		BaseRules:   cfg.Rules,
		BaseTargets: slices.Clone(cfg.Targets.PerShift),
		Proj:        geo.NewProjection(geo.SiteOrigin),
		Units:       NewOrdered[UnitInfo](),
		Fleets:      NewOrdered[FleetInfo](),
		Materials:   NewOrdered[MaterialInfo](),
		Nodes:       NewOrdered[geo.XY](),
		DumpPoints:  NewOrdered[geo.XY](),
		initial:     initial,
	}
	if err := c.ReloadRules(ctx, db); err != nil {
		return nil, err
	}
	if err := c.ReloadUnits(ctx, db); err != nil {
		return nil, err
	}
	fleets, err := LoadFleets(ctx, db)
	if err != nil {
		return nil, err
	}
	for _, f := range fleets {
		c.Fleets.Set(f.ID, f)
	}
	if err := c.ReloadMaterials(ctx, db); err != nil {
		return nil, err
	}
	if c.GeofenceRows, err = loadGeofences(ctx, db); err != nil {
		return nil, err
	}
	c.Geofences = geo.NewGeofenceIndex(c.Proj, c.GeofenceRows)
	if err := c.ReloadRoads(ctx, db); err != nil {
		return nil, err
	}
	return c, nil
}

// ReloadRules re-reads the Pengaturan overrides of rules and shift targets (Cfg.Rules and Cfg.Targets change).
func (c *Ctx) ReloadRules(ctx context.Context, db dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxSettings(ctx)
	if err != nil {
		return fmt.Errorf("sitectx: settings: %w", err)
	}
	var rules, targets []byte
	for _, r := range rows {
		switch r.Key {
		case "rules":
			rules = r.Value
		case "targets":
			targets = r.Value
		}
	}
	// A refused value is ignored as a whole (the old loadSettings did the same): the merge returns base.
	c.Cfg.Rules, _ = siteconfig.MergeRules(c.BaseRules, rules)
	c.Cfg.Targets.PerShift, _ = siteconfig.MergeTargets(c.BaseTargets, targets)
	return nil
}

// ReloadUnits refills Units: a unit removed or deactivated in Master Data is gone, so its telemetry is ignored.
func (c *Ctx) ReloadUnits(ctx context.Context, db dbgen.DBTX) error {
	units, err := loadUnits(ctx, db, c.initial)
	if err != nil {
		return err
	}
	c.Units.Clear()
	for _, u := range units {
		c.Units.Set(u.ID, u)
	}
	return nil
}

// ReloadMaterials refills Materials and Payloads and forgets which payload pairs were warned about.
func (c *Ctx) ReloadMaterials(ctx context.Context, db dbgen.DBTX) error {
	mats, err := loadMaterials(ctx, db)
	if err != nil {
		return err
	}
	payloads, err := loadPayloads(ctx, db)
	if err != nil {
		return err
	}
	c.Materials.Clear()
	for _, m := range mats {
		c.Materials.Set(m.Code, m)
	}
	c.Payloads = payloads
	c.warned = nil
	return nil
}

// ReloadGeofences re-reads the geofences (editor, blast scenario, fleet settings) and rebuilds the dump points.
func (c *Ctx) ReloadGeofences(ctx context.Context, db dbgen.DBTX) error {
	rows, err := loadGeofences(ctx, db)
	if err != nil {
		return err
	}
	c.GeofenceRows = rows
	c.Geofences.Load(rows)
	c.rebuildDumpPoints()
	return nil
}

// ReloadRoads re-reads roads, nodes and speed signs, then rebuilds the locator and the dump points.
// Like the old reloadRoads, Roads and Signs are replaced before the locator is built: when the build fails (no active
// HR-01 segment) the error is returned and the new Roads and Signs stay, with the old Locator, Nodes and DumpPoints.
// A failed read changes nothing.
func (c *Ctx) ReloadRoads(ctx context.Context, db dbgen.DBTX) error {
	roads, err := loadRoads(ctx, db)
	if err != nil {
		return err
	}
	nodes, err := loadNodes(ctx, db)
	if err != nil {
		return err
	}
	signs, err := loadSigns(ctx, db)
	if err != nil {
		return err
	}
	c.Roads, c.Signs = roads, signs
	loc, err := buildLocator(roads, nodes, c.GeofenceRows)
	if err != nil {
		return err
	}
	c.Locator = loc
	c.Nodes.Clear()
	for _, n := range nodes {
		c.Nodes.Set(n.ID, c.Proj.ToXY(n.Coordinates[0], n.Coordinates[1]))
	}
	c.rebuildDumpPoints()
	return nil
}

// siteProfiles are the profile ids of S:site-profile.ts (SITE_PROFILES).
var siteProfiles = []string{"bka", "wbn", "mbma"}

// ActiveProfile is the site profile to run: `env` (SITE_PROFILE, trimmed) when it is set, else the id stored in
// site_setting `site_profile`, else bka. A set but unknown env is an error (the seed must not silently pick another
// profile); an unknown value in the database is ignored. Port of DB:site-profile.ts activateSiteProfile without
// the process-global side effects (the time zone comes from siteconfig.Config).
func ActiveProfile(ctx context.Context, db dbgen.DBTX, env string) (string, error) {
	if e := strings.TrimSpace(env); e != "" {
		if !slices.Contains(siteProfiles, e) {
			// the old message word for word: the trimmed value is not escaped, a full stop ends it
			return "", fmt.Errorf(`SITE_PROFILE "%s" tidak dikenal. Pilihan: %s.`, e, strings.Join(siteProfiles, ", ")) //nolint:staticcheck // ST1005
		}
		return e, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).SiteProfile(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("sitectx: site profile: %w", err)
	}
	if slices.Contains(siteProfiles, id) {
		return id, nil
	}
	return "bka", nil
}

// ShiftSchedule is the active shift schedule (DB:shift-schedule.ts loadShiftSchedule): the versions not cancelled,
// ordered, with `-infinity` as shift.Origin and instants truncated to ms (JS Dates); an empty table is the initial
// schedule. The worker and the api both load it through here.
func ShiftSchedule(ctx context.Context, db dbgen.DBTX) (shift.Schedule, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxShiftSchedule(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: jadwal shift: %w", err)
	}
	if len(rows) == 0 {
		return shift.InitialSchedule, nil
	}
	s := make(shift.Schedule, len(rows))
	for i, r := range rows {
		v := shift.Version{
			EffectiveFrom: shift.Origin, DSStart: r.DsStart, NSStart: r.NsStart, DSIshomaStart: r.DsIshomaStart,
			NSIshomaStart: r.NsIshomaStart,
		}
		// -infinity comes back NULL and stays shift.Origin, the old SCHEDULE_ORIGIN (Phase 4 TODO rule)
		if t, ok := r.EffectiveFrom.(time.Time); ok {
			v.EffectiveFrom = time.UnixMilli(t.UnixMilli()).UTC()
		}
		if r.TransitionStart != nil {
			t := time.UnixMilli(r.TransitionStart.UnixMilli()).UTC()
			v.TransitionStart = &t
		}
		s[i] = v
	}
	return s, nil
}

// decodeLoose reads JSON into v and ignores keys it does not know (specs and props hold many more).
// A NULL or empty value leaves v as it is.
func decodeLoose(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func f64(p *int16) *float64 {
	if p == nil {
		return nil
	}
	v := float64(*p)
	return &v
}

func loadUnits(ctx context.Context, db dbgen.DBTX, initial map[string]siteconfig.UnitInitial) ([]UnitInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: units: %w", err)
	}
	out := make([]UnitInfo, len(rows))
	for i, r := range rows {
		u := UnitInfo{
			ID: r.ID, Cls: r.Class, ModelID: r.ModelID, FleetID: r.FleetID, DumpGeofenceID: r.DumpGeofenceID,
			Roster:        Roster{A: r.CrewA, B: r.CrewB},
			InitialStatus: defaultInitialStatus, HmOffset: r.HmOffset,
		}
		if err := decodeLoose(r.Specs, &u.Specs); err != nil {
			return nil, fmt.Errorf("sitectx: specs of unit %s: %w", r.ID, err)
		}
		if in, ok := initial[r.ID]; ok {
			u.InitialStatus, u.InitialReason = in.Status, in.ReasonCode
		}
		out[i] = u
	}
	return out, nil
}

// LoadFleets reads every fleet by id (also what the dispatch reload of W:dispatch.ts:153 selects).
func LoadFleets(ctx context.Context, db dbgen.DBTX) ([]FleetInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxFleets(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: fleets: %w", err)
	}
	out := make([]FleetInfo, len(rows))
	for i, r := range rows {
		f := FleetInfo{
			ID: r.ID, Name: r.Name, LoaderUnitID: r.LoaderUnitID, MaterialCode: r.MaterialCode, IsActive: r.IsActive,
			LoadGeofenceID: &r.LoadGeofenceID, DumpGeofenceID: r.DumpGeofenceID,
		}
		if err := decodeLoose(r.Calibration, &f.Calibration); err != nil {
			return nil, fmt.Errorf("sitectx: calibration of fleet %s: %w", r.ID, err)
		}
		out[i] = f
	}
	return out, nil
}

func loadMaterials(ctx context.Context, db dbgen.DBTX) ([]MaterialInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxMaterials(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: materials: %w", err)
	}
	out := make([]MaterialInfo, len(rows))
	for i, r := range rows {
		out[i] = MaterialInfo{
			Code: r.Code, Name: r.Name, Kind: r.Kind, Unit: r.Unit, DensityTPerBcm: r.DensityTPerBcm, Color: r.Color,
			Sort: int(r.Sort), IsActive: r.IsActive,
		}
	}
	return out, nil
}

func loadPayloads(ctx context.Context, db dbgen.DBTX) ([]mining.PayloadRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxModelPayloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: model payloads: %w", err)
	}
	out := make([]mining.PayloadRow, len(rows))
	for i, r := range rows {
		out[i] = mining.PayloadRow{ModelID: r.ModelID, MaterialCode: r.MaterialCode, Payload: r.Payload}
	}
	return out, nil
}

func loadRoads(ctx context.Context, db dbgen.DBTX) ([]RoadRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxRoadSegments(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: road segments: %w", err)
	}
	out := make([]RoadRow, len(rows))
	for i, r := range rows {
		var line struct {
			Coordinates []geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(r.Geometry, &line); err != nil {
			return nil, fmt.Errorf("sitectx: geometry of road segment %s: %w", r.ID, err)
		}
		out[i] = RoadRow{
			ID: r.ID, RoadCode: r.RoadCode, RoadName: r.RoadName, FromNode: r.FromNode, ToNode: r.ToNode, Kind: r.Kind,
			LengthM: r.LengthM, SpeedLimitKmh: float64(r.SpeedLimitKmh), WidthM: f64(r.WidthM), IsActive: r.IsActive,
			Coordinates: line.Coordinates,
		}
	}
	return out, nil
}

func loadNodes(ctx context.Context, db dbgen.DBTX) ([]geo.RoadNode, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxRoadNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: road nodes: %w", err)
	}
	out := make([]geo.RoadNode, len(rows))
	for i, r := range rows {
		var pt struct {
			Coordinates geo.LonLat `json:"coordinates"`
		}
		if err := json.Unmarshal(r.Geometry, &pt); err != nil {
			return nil, fmt.Errorf("sitectx: geometry of road node %s: %w", r.ID, err)
		}
		out[i] = geo.RoadNode{ID: r.ID, Kind: r.Kind, Name: r.Name, Coordinates: pt.Coordinates}
	}
	return out, nil
}

func loadSigns(ctx context.Context, db dbgen.DBTX) ([]geo.SpeedSign, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxSpeedSigns(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: speed signs: %w", err)
	}
	out := make([]geo.SpeedSign, 0, len(rows))
	for _, r := range rows {
		if r.SpeedLimitKmh == nil { // the table check makes a speed_limit sign carry a limit
			continue
		}
		out = append(out, geo.SpeedSign{
			ID: r.ID, SegmentID: r.SegmentID, OffsetM: r.OffsetM, Direction: geo.SignDirection(r.Direction), Kmh: float64(*r.SpeedLimitKmh),
		})
	}
	return out, nil
}

func loadGeofences(ctx context.Context, db dbgen.DBTX) ([]GeofenceRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).CtxGeofences(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitectx: geofences: %w", err)
	}
	out := make([]GeofenceRow, len(rows))
	for i, r := range rows {
		polys, err := geo.ParsePolygonal(r.Geometry)
		if err != nil {
			return nil, fmt.Errorf("sitectx: geometry of geofence %s: %w", r.ID, err)
		}
		props := map[string]any{}
		if err := decodeLoose(r.Props, &props); err != nil {
			return nil, fmt.Errorf("sitectx: props of geofence %s: %w", r.ID, err)
		}
		out[i] = GeofenceRow{
			ID: r.ID, Name: r.Name, Type: geo.GeofenceType(r.Type), SpeedLimitKmh: f64(r.SpeedLimitKmh), MaterialCode: r.MaterialCode,
			LoaderUnitID: r.LoaderUnitID, NodeID: r.NodeID, ParentID: r.ParentID, IsActive: r.IsActive, Props: props, Geometry: polys,
		}
	}
	return out, nil
}
