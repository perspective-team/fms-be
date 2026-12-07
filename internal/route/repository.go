package route

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// DBTX is a pool, connection or transaction.
type DBTX = dbgen.DBTX

// ListRow is a row of the route list (old RouteRow with its geometry and `used` flag).
type ListRow = dbgen.RouteListRow

// queryTimeout bounds one query.
const queryTimeout = 10 * time.Second

// idFormat is the id of a custom route: R-C-, then the number with at least two digits (old `padStart(2, '0')`).
const idFormat = "R-C-%02d"

// FindOne is the route with this id (old findOne of M:routes/routes.repository.ts); nil when it does not exist.
func FindOne(ctx context.Context, db DBTX, id string) (*Route, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RouteFindOne(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no such route (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("route: find %s: %w", id, err)
	}
	var edges []geo.EdgeRef
	if err := json.Unmarshal(r.Edges, &edges); err != nil {
		return nil, fmt.Errorf("route: edges of %s: %w", id, err)
	}
	if edges == nil {
		edges = []geo.EdgeRef{}
	}
	return &Route{
		ID: r.ID, Name: r.Name, Kind: r.Kind, FleetID: r.FleetID, FromNode: r.FromNode, ToNode: r.ToNode,
		NodeIDs: r.NodeIds, Edges: edges, Waypoints: r.Waypoints, LengthM: r.LengthM, CreatedAt: r.CreatedAt,
	}, nil
}

// list is list() of the old repository: custom routes first, newest first.
func list(ctx context.Context, db DBTX) ([]ListRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RouteList(ctx)
	if err != nil {
		return nil, fmt.Errorf("route: list: %w", err)
	}
	return rows, nil
}

// nextID is nextId(): takes the advisory lock (held until the transaction ends, so two saves at once get different
// numbers, #43) and returns the highest R-C number plus one.
func nextID(ctx context.Context, tx DBTX) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(tx)
	if err := q.RouteLockID(ctx); err != nil {
		return "", fmt.Errorf("route: lock id: %w", err)
	}
	n, err := q.RouteMaxCustomNumber(ctx)
	if err != nil {
		return "", fmt.Errorf("route: next id: %w", err)
	}
	return fmt.Sprintf(idFormat, n), nil
}

// waypoint is one entry of `route.waypoints` of a custom route (`{ nodeId }`).
type waypoint struct {
	NodeID string `json:"nodeId"`
}

// lineString is the GeoJSON the geometry column is made from.
type lineString struct {
	Type        string       `json:"type"`
	Coordinates [][2]float64 `json:"coordinates"`
}

const geoJSONLineString = "LineString"

// newRoute is what insert saves (old insert's argument).
type newRoute struct {
	ID          string
	Name        string
	From, To    string
	NodeIDs     []string
	Edges       []geo.EdgeRef
	Via         []string
	LengthM     float64
	Coordinates [][2]float64
	Actor       string
}

func insert(ctx context.Context, tx DBTX, r newRoute) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	waypoints := make([]waypoint, len(r.Via))
	for i, id := range r.Via {
		waypoints[i] = waypoint{NodeID: id}
	}
	edges, err := json.Marshal(r.Edges)
	if err != nil {
		return fmt.Errorf("route: edges json: %w", err)
	}
	wps, err := json.Marshal(waypoints)
	if err != nil {
		return fmt.Errorf("route: waypoints json: %w", err)
	}
	line, err := json.Marshal(lineString{Type: geoJSONLineString, Coordinates: r.Coordinates})
	if err != nil {
		return fmt.Errorf("route: line json: %w", err)
	}
	err = dbgen.New(tx).RouteInsert(ctx, dbgen.RouteInsertParams{
		ID: r.ID, Name: r.Name, FromNode: r.From, ToNode: r.To, NodeIds: r.NodeIDs, Edges: edges, Waypoints: wps,
		LengthM: r.LengthM, Line: string(line), Actor: r.Actor,
	})
	if err != nil {
		return fmt.Errorf("route: insert %s: %w", r.ID, err)
	}
	return nil
}

// isUsed is isUsed(): a fleet or an order points at the route.
func isUsed(ctx context.Context, tx DBTX, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	used, err := dbgen.New(tx).RouteIsUsed(ctx, id)
	if err != nil {
		return false, fmt.Errorf("route: used %s: %w", id, err)
	}
	return used, nil
}

// remove is remove().
func remove(ctx context.Context, tx DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(tx).RouteDelete(ctx, id); err != nil {
		return fmt.Errorf("route: delete %s: %w", id, err)
	}
	return nil
}

// audit is audit(): one audit_log row about the route; data is the JSON of the old object.
func audit(ctx context.Context, tx DBTX, actor, action, id string, data any) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("route: audit json: %w", err)
	}
	err = dbgen.New(tx).RouteAudit(ctx, dbgen.RouteAuditParams{Actor: actor, Action: action, EntityID: id, Data: raw})
	if err != nil {
		return fmt.Errorf("route: audit %s %s: %w", action, id, err)
	}
	return nil
}

// fleetTrucks are the trucks now in the fleet (old fleetTrucks), by unit id.
func fleetTrucks(ctx context.Context, db DBTX, fleetID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).RouteFleetTrucks(ctx, fleetID)
	if err != nil {
		return nil, fmt.Errorf("route: trucks of %s: %w", fleetID, err)
	}
	return ids, nil
}
