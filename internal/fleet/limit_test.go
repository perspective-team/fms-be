package fleet

import (
	"slices"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/apperr"
)

func (e *env) limit(t *testing.T, n int) {
	t.Helper()
	e.exec(t, `INSERT INTO site_setting (key, value) VALUES ('fleet_limit', jsonb_build_object('maxTrucks', $1::int))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, n)
}

// F2 has 9 trucks and the limit is 9: a swap is allowed because the truck that leaves gets its order first; one more is
// not, and neither is a new fleet or an import row over the limit.
func TestFleetLimitOnSave(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE dispatch_order SET status = 'cancelled' WHERE status IN ('sent', 'acknowledged', 'in_progress')`)
	e.exec(t, `UPDATE unit SET model_id = (SELECT model_id FROM unit WHERE id = 'DT-201') WHERE id IN ('DT-305', 'DT-306')`)
	e.limit(t, 9)
	trucks := *e.openTrucks(t, "F2")
	swap := append(slices.Clone(trucks[:8]), "DT-305")
	res, err := e.svc.Update(t.Context(), "F2", UpdateInput{TruckIDs: &swap}, dispatcher)
	mustOK(t, err)
	ensure(t, len(res.Skipped) == 0 && len(res.Orders) == 2 && res.Orders[0].UnitID == trucks[8] && res.Orders[1].UnitID == "DT-305", "swap %+v", res)

	more := append(slices.Clone(swap), "DT-306")
	_, err = e.svc.Update(t.Context(), "F2", UpdateInput{TruckIDs: &more}, dispatcher)
	ensure(t, appErr(t, err, apperr.CodeFleetInvalid).Message == "Satu fleet maksimal 9 hauler.", "one more: %v", err)
	noIncoming := append(slices.Clone(trucks[:8]), "DT-306")
	_, err = e.svc.Update(t.Context(), "F2", UpdateInput{TruckIDs: &noIncoming}, dispatcher)
	ensure(t, appErr(t, err, apperr.CodeFleetInvalid).Message ==
		"Satu fleet maksimal 9 hauler, termasuk 1 truk yang sedang menuju fleet ini.", "one more with one coming: %v", err)

	e.limit(t, 1)
	s, err := e.svc.Setting(t.Context())
	mustOK(t, err)
	ensure(t, s.MaxTrucks == 1 && len(s.Moves) == 2, "setting %d %+v", s.MaxTrucks, s.Moves)
	e.exec(t, `UPDATE unit SET model_id = 'FMX440-8x4' WHERE id IN ('DT-305', 'DT-306')`)
	_, err = e.svc.Create(t.Context(), newDraft(), dispatcher)
	ensure(t, appErr(t, err, apperr.CodeFleetInvalid).Message == "Satu fleet maksimal 1 hauler.", "create: %v", err)
	// a limit under the content of a fleet does not stop a rename
	_, err = e.svc.Update(t.Context(), "F2", UpdateInput{Name: ptr("Fleet Dua")}, dispatcher)
	mustOK(t, err)
}

// A new route: a truck that waits on another order keeps it and its tablet only loads the assignment again; that is not
// reported as a failure.
func TestRefreshSkipsWaitingTruck(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `UPDATE dispatch_order SET status = 'cancelled' WHERE status IN ('sent', 'acknowledged', 'in_progress')`)
	e.exec(t, `INSERT INTO dispatch_order (unit_id, kind, status, created_at) VALUES ('DT-201', 'standby', 'sent', $1::text::timestamptz)`, simNow)
	e.exec(t, `UPDATE geofence SET node_id = 'DP_T1' WHERE id = 'GF-DZ-B1'`)
	e.rec.Reset()
	res := e.svc.RefreshFleetRoutes(t.Context(), []string{"F2"}, dispatcher)
	ensure(t, len(res.Updated) == 1 && len(res.Failed) == 0, "result %+v", res)
	o := e.sentOrders(t, "DT-201", "DT-202")
	ensure(t, len(o) == 2 && o[0].Kind == "standby" && o[1].Kind == "assign_fleet", "orders %+v", o)
	const told = `PUBLISH ui:unit:DT-201 {"type":"order_updated","data":{"kind":"assignment","unitId":"DT-201"}}`
	ensure(t, slices.Contains(e.rec.Lines(), told), "tablet not told: %s", strings.Join(e.rec.Lines(), "\n"))
}
