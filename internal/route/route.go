// Package route holds the reads of the `route` table the rest of the API needs (old M:routes/routes.repository.ts).
// Task 5 adds FindOne for dispatch; the route editor (Task 16) adds the rest.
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
