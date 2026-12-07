package fleet

// What the Site Editor needs when a loading or dumping stop point moves: which active fleets use the area and whether
// the new point still connects, and the routes of those fleets calculated again after the point is saved.

import (
	"context"
	"errors"
	"log/slog"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/road"
)

// AreaFleet is an active fleet that uses an area, and whether the candidate stop point still connects to the other end
// of its route by road, both ways.
type AreaFleet struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Trucks    int    `json:"trucks"`
	Connected bool   `json:"connected"`
}

// ActiveFleetsAtArea is activeFleetsAtArea: the active fleets whose loading or dumping area is geofenceID, and for each
// whether the stop point nodeID (the candidate; nil: none) connects by road to the node at the other end of the fleet
// (both directions). The Site Editor calls it inside its own transaction before it saves the new stop point (db is that
// transaction), with the road graph it read before the transaction.
func (s *Service) ActiveFleetsAtArea(ctx context.Context, db DBTX, g *geo.RoadGraph, geofenceID string, nodeID *string) ([]AreaFleet, error) {
	rows, err := fleetRows(ctx, db)
	if err != nil {
		return nil, err
	}
	out := []AreaFleet{}
	for _, f := range rows {
		isLoad, isDump := eqStr(f.LoadGeofenceID, &geofenceID), eqStr(f.DumpGeofenceID, &geofenceID)
		if !f.IsActive || (!isLoad && !isDump) {
			continue
		}
		other := f.LoadNode
		if isLoad {
			other = f.DumpNode
		}
		connected := nodeID != nil && *nodeID != "" && other != nil && *other != ""
		if connected {
			_, there := road.RouteBetween(g, *nodeID, *other)
			_, back := road.RouteBetween(g, *other, *nodeID)
			connected = there && back
		}
		out = append(out, AreaFleet{ID: f.ID, Name: f.Name, Trucks: len(f.TruckIDs), Connected: connected})
	}
	return out, nil
}

// RefreshFailure is a fleet whose route could not be calculated again (or a truck of it that got no order).
type RefreshFailure struct {
	FleetID string `json:"fleetId"`
	Reason  string `json:"reason"`
}

// RefreshResult is the answer of RefreshFleetRoutes.
type RefreshResult struct {
	Updated []string         `json:"updated"`
	Failed  []RefreshFailure `json:"failed"`
}

// RefreshFleetRoutes is refreshFleetRoutes: the stop point is saved, so each fleet goes through the Setting fleet save
// (routes, calibration, announcements, orders to the trucks) with the route change confirmed. A fleet that fails is
// reported, the admin saves it again from Setting fleet; the others still run. It runs after the Site Editor commit, not
// in a transaction.
func (s *Service) RefreshFleetRoutes(ctx context.Context, fleetIDs []string, actor string) RefreshResult {
	out := RefreshResult{Updated: []string{}, Failed: []RefreshFailure{}}
	for _, id := range fleetIDs {
		r, err := s.Update(ctx, id, UpdateInput{ConfirmRouteChange: true}, actor)
		if err != nil {
			var ae *apperr.Error
			reason := ""
			if errors.As(err, &ae) {
				reason = ae.Message
			} else {
				slog.ErrorContext(ctx, "rute fleet gagal dihitung ulang", "fleetId", id, "err", err)
				reason = i18n.Tr(ctx, "Rute {0} gagal dihitung ulang. Simpan ulang fleet ini dari Setting fleet.", id)
			}
			out.Failed = append(out.Failed, RefreshFailure{FleetID: id, Reason: reason})
			continue
		}
		out.Updated = append(out.Updated, id)
		for _, sk := range r.Skipped {
			out.Failed = append(out.Failed, RefreshFailure{FleetID: id, Reason: sk.Reason})
		}
	}
	return out
}
