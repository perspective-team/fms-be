// Package route is the custom route editor (old M:routes): list, preview, create, delete and send of routes over the
// road graph (`service.go`, `handler.go`, `routes.go`, `schema.go`, SQL in `repository.go` and `db/queries/route.sql`).
// FindOne and Route are also read by dispatch (follow_route orders). dispatch imports this package, so the send creates
// its orders through an OrderFunc that cmd/api wires to dispatch.
package route

import (
	"encoding/json"
	"time"

	"github.com/perspective-team/fms-be/internal/geo"
)

// Route is a route row (old RouteRow without the list-only `geometry` and `used`). FromNode and ToNode are nil when the
// route has no start or end node.
type Route struct {
	ID        string
	Name      string
	Kind      string // haul, return, facility, custom
	FleetID   *string
	FromNode  *string
	ToNode    *string
	NodeIDs   []string
	Edges     []geo.EdgeRef
	Waypoints json.RawMessage
	LengthM   *float64
	CreatedAt time.Time
}
