package demo

// The SQL of the Demo Panel (db/queries/demo.sql): M:demo/demo.service.ts and restoreSeedFleets of DB:fleets.ts.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// DBTX is a pool or a transaction.
type DBTX = dbgen.DBTX

// rebuildGeomFunc rebuilds route.geom of the given routes inside db and returns how many stay broken.
type rebuildGeomFunc func(ctx context.Context, db DBTX, ids []string) (int, error)

func setGeofenceActive(ctx context.Context, db DBTX, id string, active bool) error {
	return dbgen.New(db).DemoSetGeofenceActive(ctx, dbgen.DemoSetGeofenceActiveParams{Active: active, ID: id})
}

func blastUnits(ctx context.Context, db DBTX) ([]string, error) {
	return dbgen.New(db).DemoBlastUnits(ctx)
}

type openBreakdown struct {
	ID     int64
	UnitID string
}

func openBreakdowns(ctx context.Context, db DBTX) ([]openBreakdown, error) {
	rows, err := dbgen.New(db).DemoOpenBreakdowns(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]openBreakdown, len(rows))
	for i, r := range rows {
		out[i] = openBreakdown{ID: r.ID, UnitID: r.UnitID}
	}
	return out, nil
}

// resetAssignments puts every truck whose open assignment differs from units.json back on its initial fleet, then
// drops the dump point overrides of Assign.
func resetAssignments(ctx context.Context, db DBTX, initial map[string]*string, at time.Time, actor string) error {
	q := dbgen.New(db)
	current, err := q.DemoCurrentAssignments(ctx)
	if err != nil {
		return err
	}
	for _, c := range current {
		want := initial[c.UnitID] // `initial.get(c.unitId) ?? null`
		if eqPtr(c.FleetID, want) {
			continue
		}
		if err := q.DemoEndAssignment(ctx, dbgen.DemoEndAssignmentParams{At: &at, UnitID: c.UnitID}); err != nil {
			return err
		}
		err := q.DemoInsertAssignment(ctx, dbgen.DemoInsertAssignmentParams{UnitID: c.UnitID, FleetID: want, At: at, Actor: &actor})
		if err != nil {
			return err
		}
	}
	return q.DemoClearDumpOverrides(ctx)
}

func eqPtr(a, b *string) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func reopenSiteRoads(ctx context.Context, db DBTX) ([]string, error) {
	return dbgen.New(db).DemoReopenSiteRoads(ctx)
}

// restoreSeedFleets is restoreSeedFleets (DB:fleets.ts:284): F1 to F5 back exactly as seeded (fleet, routes, loading
// area material, conversation); fleets made by a dispatcher are switched off and the ones that use a seed name get
// their id as suffix. actor nil is the system. The ids it returns are not used by the demo reset.
//
// rebuildGeom is road.RebuildRouteGeom, passed in by the service so this file does not call another domain's code.
func restoreSeedFleets(
	ctx context.Context, db DBTX, d seedData, routes []seedRoute, actor *string, at time.Time, rebuildGeom rebuildGeomFunc,
) error {
	q := dbgen.New(db)
	seedIDs := make([]string, len(d.fleets))
	seedNames := make([]string, len(d.fleets))
	for i, f := range d.fleets {
		seedIDs[i], seedNames[i] = f.ID, strings.ToLower(jsstr.Trim(f.Name))
	}
	if err := q.DemoReturnReplacements(ctx, dbgen.DemoReturnReplacementsParams{At: &at, Actor: actor}); err != nil {
		return err
	}
	if _, err := q.DemoDeactivateFleets(ctx, dbgen.DemoDeactivateFleetsParams{At: at, Actor: actor}); err != nil {
		return err
	}
	_, err := q.DemoRenameNonSeed(ctx, dbgen.DemoRenameNonSeedParams{At: at, Actor: actor, SeedIds: seedIDs, SeedNames: seedNames})
	if err != nil {
		return err
	}
	// a temporary name, so seed fleets that swapped names do not hit the unique index while they get theirs back
	if err := q.DemoTempSeedNames(ctx, seedIDs); err != nil {
		return err
	}
	if err := upsertSeedRoutes(ctx, db, routes, rebuildGeom); err != nil {
		return err
	}
	return upsertSeedFleets(ctx, q, d, actor, at)
}

// upsertSeedRoutes writes the seed routes that belong to a fleet back and rebuilds their geometry.
func upsertSeedRoutes(ctx context.Context, db DBTX, routes []seedRoute, rebuildGeom rebuildGeomFunc) error {
	q := dbgen.New(db)
	var fleetRoutes []string
	for _, r := range routes {
		if r.Fleet == nil {
			continue
		}
		edges, err := json.Marshal(r.Edges)
		if err != nil {
			return err
		}
		from, to, length := r.FromNode, r.ToNode, r.LengthM
		err = q.DemoUpsertRoute(ctx, dbgen.DemoUpsertRouteParams{
			ID: r.ID, Name: r.Name, Kind: r.Kind, FleetID: r.Fleet, FromNode: &from, ToNode: &to,
			NodeIds: nonNil(r.Nodes), Edges: edges, LengthM: &length,
		})
		if err != nil {
			return err
		}
		fleetRoutes = append(fleetRoutes, r.ID)
	}
	broken, err := rebuildGeom(ctx, db, nonNil(fleetRoutes))
	if err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("%d rute fleet bawaan gagal dibangun jadi LineString utuh", broken)
	}
	return nil
}

// upsertSeedFleets writes F1 to F5, the loading area materials and the fleet conversations back.
func upsertSeedFleets(ctx context.Context, q *dbgen.Queries, d seedData, actor *string, at time.Time) error {
	for _, f := range d.fleets {
		load, dump, haul, ret := f.LoadGeofence, f.DumpGeofence, f.HaulRoute, f.ReturnRoute
		err := q.DemoUpsertFleet(ctx, dbgen.DemoUpsertFleetParams{
			ID: f.ID, Name: f.Name, MaterialCode: f.Material, LoadGeofenceID: load,
			DumpGeofenceID: &dump, HaulRouteID: &haul, ReturnRouteID: &ret, IsActive: f.Active, HaulGroup: f.HaulGroup,
			Calibration: f.Calibration, At: at, Actor: actor,
		})
		if err != nil {
			return err
		}
	}
	for _, a := range d.loadAreas {
		err := q.DemoRestoreLoadArea(ctx, dbgen.DemoRestoreLoadAreaParams{
			MaterialCode: a.MaterialCode, At: at, ID: a.ID,
		})
		if err != nil {
			return err
		}
	}
	for _, f := range d.fleets {
		id := f.ID
		err := q.DemoUpsertConversation(ctx, dbgen.DemoUpsertConversationParams{ID: "broadcast:" + f.ID, FleetID: &id, Title: f.Name})
		if err != nil {
			return err
		}
	}
	return nil
}

// nonNil keeps an empty list an empty array (`= ANY('{}')`), not NULL.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clip(s)
}

type openOrder struct {
	ID     int64
	UnitID string
}

// cancelOpenOrders cancels every open order and returns the cancelled ones.
func cancelOpenOrders(ctx context.Context, db DBTX) ([]openOrder, error) {
	rows, err := dbgen.New(db).DemoCancelOrders(ctx)
	if err != nil {
		return nil, fmt.Errorf("demo: cancel orders: %w", err)
	}
	out := make([]openOrder, len(rows))
	for i, r := range rows {
		out[i] = openOrder(r)
	}
	return out, nil
}

// closeOpenWork is the end of the reset transaction: blasting zone off, open suggestions expired, open alerts
// resolved.
func closeOpenWork(ctx context.Context, db DBTX, at time.Time, actor string) error {
	q := dbgen.New(db)
	if err := q.DemoCloseBlastZone(ctx); err != nil {
		return err
	}
	if err := q.DemoExpireSuggestions(ctx, &at); err != nil {
		return err
	}
	return q.DemoResolveAlerts(ctx, dbgen.DemoResolveAlertsParams{At: &at, Actor: &actor})
}
