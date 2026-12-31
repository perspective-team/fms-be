package dispatch

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
)

func unitIDsJSON(n int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf(`"DT-%d"`, 400+i)
	}
	return `{"unitIds":[` + strings.Join(ids, ",") + `]}`
}

// The board keeps the newest open order of every truck, however many trucks wait, and 60 finished orders.
func TestRecentOrdersPerTruck(t *testing.T) {
	e := newCtlEnv(t)
	exec(t, e.pool, `INSERT INTO unit (id, model_id, class) SELECT 'DT-' || (400 + g), 'HD465-7R', 'dump_truck' FROM generate_series(1, 70) g`)
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, created_at)
		SELECT 'DT-' || (400 + g), 'standby', CASE WHEN g <= 65 THEN 'sent' ELSE 'in_progress' END, $1 FROM generate_series(1, 70) g`, at("00:01").AddDate(0, 0, -1))
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, created_at) VALUES ('DT-401', 'resume', 'acknowledged', $1)`, at("00:02").AddDate(0, 0, -1))
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, created_at)
		SELECT 'DT-401', 'resume', CASE WHEN g <= 5 THEN 'cancelled' ELSE 'completed' END, $1::timestamptz + g * interval '1 second' FROM generate_series(1, 80) g`, at("01:00"))
	got, err := recentOrders(t.Context(), e.pool, at("00:30"))
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, o := range got {
		n[o.Status]++
	}
	if n["sent"] != 64 || n["in_progress"] != 5 || n["acknowledged"] != 1 || n["completed"] != 60 || n["cancelled"] != 0 {
		t.Errorf("orders by status %v", n)
	}
}

// A body that is sent must be right: a wrong one no longer reads as "no trucks", and the fleet stays off.
func TestActivateBody(t *testing.T) {
	e := newCtlEnv(t)
	for _, c := range []struct{ body, want string }{
		{`nope`, errBody("BAD_REQUEST", "Body permintaan bukan JSON yang valid.")},
		{`[]`, validation(": Input tidak valid: diharapkan object, diterima array")},
		{`{"unitIds":null}`, validation(" (unitIds): Input tidak valid: diharapkan array, diterima null")},
		{`{"unitIds":["DT-305","x"]}`, validation(" (unitIds.1): Kode unit tidak valid")},
		{unitIDsJSON(201), validation(" (unitIds): Satu fleet maksimal 200 hauler")},
	} {
		code, got := e.as(t, http.MethodPost, "/api/fleets/F5/activate", c.body)
		eq2(t, code, got, http.StatusBadRequest, c.want)
	}
	if n := ctlCount(t, e.pool, `SELECT count(*)::int FROM fleet WHERE id = 'F5' AND is_active`); n != 0 {
		t.Error("a refused body switched the fleet on")
	}
	for _, body := range []string{``, `  `, `{}`} {
		code, got := e.as(t, http.MethodPost, "/api/fleets/F5/activate", body)
		eq2(t, code, got, http.StatusOK, `{"data":{"id":"F5","active":true,"orders":[],"skipped":[]}}`)
	}
	code, got := e.as(t, http.MethodPost, "/api/fleets/F5/deactivate", `nope`)
	eq2(t, code, got, http.StatusOK, `{"data":{"id":"F5","active":false,"orders":[],"skipped":[]}}`)
	for _, n := range []int{12, 13, 60, 200} {
		ids, err := activateUnitIDs(i18n.WithLocale(t.Context(), i18n.LocaleID), []byte(unitIDsJSON(n)))
		if err != nil || len(ids) != n {
			t.Errorf("%d trucks: %d, %v", n, len(ids), err)
		}
	}
}

// Trucks in the fleet, on their way to it and asked for count once each, and a truck on its way out does not.
func TestActivateFleetLimit(t *testing.T) {
	e := newCtlEnv(t)
	exec(t, e.pool, `UPDATE fleet SET is_active = true WHERE id = 'F5'`)
	exec(t, e.pool, `INSERT INTO unit (id, model_id, class) VALUES ('DT-401', 'HD465-7R', 'dump_truck'), ('DT-402', 'HD465-7R', 'dump_truck')`)
	limit := func(n int) {
		exec(t, e.pool, `INSERT INTO site_setting (key, value) VALUES ('fleet_limit', jsonb_build_object('maxTrucks', $1::int))
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, n)
	}
	assign(t, e.pool, "DT-401", ptr("F5"), at("00:30"))
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, fleet_id, status, created_at) VALUES ('DT-402', 'next_load', 'F5', 'in_progress', $1)`, at("01:00"))

	limit(2)
	code, body := e.as(t, http.MethodPost, "/api/fleets/F5/activate", `{"unitIds":["DT-305"]}`)
	eq2(t, code, body, http.StatusBadRequest, errBody("FLEET_LIMIT", "Satu fleet maksimal 2 hauler, termasuk 1 truk yang sedang menuju fleet ini."))
	limit(1)
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'cancelled'`)
	code, body = e.as(t, http.MethodPost, "/api/fleets/F5/activate", `{"unitIds":["DT-305"]}`)
	eq2(t, code, body, http.StatusBadRequest, errBody("FLEET_LIMIT", "Satu fleet maksimal 1 hauler."))
	e.lines(t)
	board := func() string { _, b := e.as(t, http.MethodGet, "/api/dispatch/board", ""); return b }
	if b := board(); !strings.Contains(b, `"moves":[],`) || !strings.HasSuffix(b, `"maxTrucks":1}}`) {
		t.Errorf("board %s", b)
	}

	// DT-401 is on its way out: its place is free
	exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, fleet_id, status, created_at) VALUES ('DT-401', 'assign_fleet', NULL, 'sent', $1)`, at("01:10"))
	code, body = e.as(t, http.MethodPost, "/api/fleets/F5/activate", `{"unitIds":["DT-305"]}`)
	if code != http.StatusOK || !strings.Contains(body, `"skipped":[]`) {
		t.Errorf("full fleet with a truck leaving: %d %s", code, body)
	}
	if b := board(); !strings.Contains(b, `"moves":[{"unitId":"DT-401","fleetId":null},{"unitId":"DT-305","fleetId":"F5"}],`) {
		t.Errorf("board moves %s", b)
	}
	// the check inside the transaction of the order, for a truck another dispatcher sent after the first check
	exec(t, e.pool, `UPDATE dispatch_order SET status = 'completed' WHERE unit_id = 'DT-401'`)
	in := CreateOrderInput{UnitID: "DT-103", Kind: kindAssignFleet, FleetID: ptr("F5")}
	if _, err := e.svc.CreateOrder(t.Context(), in, "dispatcher", CreateOrderOpts{Limited: true}); err == nil || !strings.Contains(err.Error(), "termasuk 1 truk") {
		t.Errorf("limited order: %v", err)
	}
	if _, err := e.svc.CreateOrder(t.Context(), in, "dispatcher"); err != nil {
		t.Errorf("one move from the board is not limited: %v", err)
	}
}

// Two dispatchers send a truck to the last free place at the same moment: one gets it.
func TestFleetLimitParallel(t *testing.T) {
	e := newCtlEnv(t)
	exec(t, e.pool, `UPDATE fleet SET is_active = true WHERE id = 'F5'`)
	exec(t, e.pool, `INSERT INTO site_setting (key, value) VALUES ('fleet_limit', '{"maxTrucks":1}')`)
	exec(t, e.pool, `INSERT INTO unit (id, model_id, class) SELECT 'DT-' || (400 + g), 'HD465-7R', 'dump_truck' FROM generate_series(1, 6) g`)
	e.rdb.Set(t.Context(), "live:snapshot", `[{"id":"DT-401"},{"id":"DT-402"},{"id":"DT-403"},{"id":"DT-404"},{"id":"DT-405"},{"id":"DT-406"}]`, 0)
	errs := make(chan error, 6)
	for i := 1; i <= cap(errs); i++ {
		go func() {
			_, err := e.svc.CreateOrder(t.Context(), CreateOrderInput{UnitID: fmt.Sprintf("DT-%d", 400+i), Kind: kindAssignFleet, FleetID: ptr("F5")},
				"dispatcher", CreateOrderOpts{Limited: true})
			errs <- err
		}()
	}
	sent := 0
	for range cap(errs) {
		if err := <-errs; err == nil {
			sent++
		} else if !strings.Contains(err.Error(), "maksimal 1 hauler") {
			t.Error(err)
		}
	}
	if sent != 1 {
		t.Errorf("%d trucks sent to one free place", sent)
	}
}

// A renewed order (new route) must not replace what the truck still waits for, end its own dumping area, or pull it back.
func TestRefreshOrderNotNeeded(t *testing.T) {
	e := newCtlEnv(t)
	in := CreateOrderInput{UnitID: "DT-103", Kind: kindAssignFleet, FleetID: ptr("F1")}
	refresh := func() error {
		_, err := e.svc.CreateOrder(t.Context(), in, "dispatcher", CreateOrderOpts{Refresh: true})
		return err
	}
	order := func(kind, status string) {
		exec(t, e.pool, `DELETE FROM dispatch_order`)
		exec(t, e.pool, `INSERT INTO dispatch_order (unit_id, kind, status, created_at) VALUES ('DT-103', $1, $2, $3)`, kind, status, at("01:00"))
	}
	assign(t, e.pool, "DT-103", ptr("F1"), at("00:30"))
	for _, o := range [][2]string{{"standby", "sent"}, {"next_load", "in_progress"}, {"next_dump", "in_progress"}} {
		order(o[0], o[1])
		if err := refresh(); !errors.Is(err, ErrOrderNotNeeded) {
			t.Errorf("waiting %v: %v", o, err)
		}
	}
	order("standby", "completed")
	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = 'GF-LZ-01' WHERE unit_id = 'DT-103' AND ended_at IS NULL`)
	if err := refresh(); !errors.Is(err, ErrOrderNotNeeded) {
		t.Errorf("own dumping area: %v", err)
	}
	e.lines(t)
	// a dump_now order can be stale: only the assignment counts
	order("dump_now", "in_progress")
	exec(t, e.pool, `UPDATE fleet_assignment SET dump_geofence_id = NULL`)
	if err := refresh(); err != nil {
		t.Errorf("stale dump_now: %v", err)
	}
	order("standby", "completed")
	assign(t, e.pool, "DT-103", nil, at("01:30"))
	if err := refresh(); !errors.Is(err, ErrOrderNotNeeded) {
		t.Errorf("truck that left: %v", err)
	}
}
