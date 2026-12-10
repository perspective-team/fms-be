package dispatch

import (
	"context"

	"github.com/perspective-team/fms-be/internal/route"
)

// kindFollowRoute is the order kind of a route sent to a unit (S:domain-enums.ts ORDER_KINDS).
const kindFollowRoute = "follow_route"

// FollowRoute is the order function of the route editor's send (route.NewService): a follow_route order for one unit
// (old `createOrder({ unitId, kind: 'follow_route', routeId: id, note }, actor)` of M:routes/routes.service.ts). It lives
// here because route cannot import dispatch.
func (s *APIService) FollowRoute() route.OrderFunc {
	return func(ctx context.Context, unitID, routeID string, note *string, actor string) error {
		_, err := s.CreateOrder(ctx, CreateOrderInput{UnitID: unitID, Kind: kindFollowRoute, RouteID: &routeID, Note: note}, actor)
		return err
	}
}
