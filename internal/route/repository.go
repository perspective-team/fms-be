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

// queryTimeout bounds one query.
const queryTimeout = 10 * time.Second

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
