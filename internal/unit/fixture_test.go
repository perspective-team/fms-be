package unit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/weather"
)

// fixture is a migrated database with small master data: a truck (DT-101, tablet and dashcam, fleet F1, crews A and B),
// a second truck, an excavator (loader of F1) and a light vehicle, the materials OB (BCM) and COAL (TON), the delay codes
// S06 and D01, the breakdown category B01 and the operators OPR-1001 and OPR-1002. ctx carries the site state of a
// request (the initial shift schedule in Asia/Makassar, profile bka). All test data lies in 2020, far from live data.
type fixture struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	svc  *Service
	cal  shift.Calendar
	ctx  context.Context
}

func at(iso string) time.Time {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		panic(err)
	}
	return t
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	cal, err := shift.NewCalendar(shift.InitialSchedule, zone(t, "Asia/Makassar"))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{pool: pool, rdb: rdb, cal: cal}
	f.svc = NewService(pool, rdb, master.NewService(pool), weather.NewService(pool, rdb))
	f.ctx = sitestate.WithState(t.Context(), sitestate.State{Calendar: cal, Profile: sitestate.DefaultProfile})
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon, specs) VALUES
		   ('M-DT', 'dump_truck', 'Komatsu', 'HD785', 'truck', '{"payload_source":"plm","rated_payload_t":91,"fuel":{"working_lph":50}}'),
		   ('M-EX', 'excavator', 'Komatsu', 'PC1250', 'excavator', '{}'),
		   ('M-LV', 'light_vehicle', 'Toyota', 'Hilux', 'car', '{}')`,
		`INSERT INTO unit (id, model_id, class, year, hm_start, devices) VALUES
		   ('DT-101', 'M-DT', 'dump_truck', 2020, 100, '{"tablet":"T1","dashcam":"D1"}'),
		   ('DT-102', 'M-DT', 'dump_truck', NULL, 77, '{}'),
		   ('EX-01', 'M-EX', 'excavator', NULL, 5000, '{}'),
		   ('LV-01', 'M-LV', 'light_vehicle', NULL, 0, '{}')`,
		`INSERT INTO material (code, name, unit, kind, sort, color) VALUES
		   ('OB', 'Overburden', 'BCM', 'waste', 1, 'chart-1'), ('COAL', 'Coal', 'TON', 'product', 2, 'chart-2')`,
		// a fleet is keyed on a loading front (fleet_front_key), without an excavator
		`INSERT INTO geofence (id, name, type, geom) VALUES ('GF-LZ-01', 'Area Front EX-01', 'loading',
		   ST_Multi(ST_Buffer(ST_SetSRID(ST_MakePoint(116.81, -0.649), 4326)::geography, 40)::geometry))`,
		`INSERT INTO fleet (id, name, material_code, load_geofence_id, calibration) VALUES ('F1', 'Fleet 1', 'OB', 'GF-LZ-01', '{}')`,
		`INSERT INTO fleet_assignment (unit_id, fleet_id, started_at) VALUES ('DT-101', 'F1', '2019-01-01T00:00:00Z')`,
		`INSERT INTO delay_code (code, category, name) VALUES
		   ('S06', 'standby', 'Menunggu perintah'), ('D01', 'delay', 'Antri')
		 ON CONFLICT (code) DO NOTHING`,
		`INSERT INTO breakdown_category (code, name) VALUES ('B01', 'Engine')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus', 'A', 'operator'), ('OPR-1002', 'Budi', 'B', 'operator')`,
		`INSERT INTO unit_roster (unit_id, crew, operator_id) VALUES ('DT-101', 'A', 'OPR-1001'), ('DT-101', 'B', 'OPR-1002')`,
	} {
		f.exec(t, q)
	}
	return f
}

func (f *fixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", strings.Join(strings.Fields(q), " "), err)
	}
}

// cycle inserts one cycle of DT-101 loaded by EX-01 (material OB) in shift 2020-03-01 DS.
func (f *fixture) cycle(t *testing.T, dumpEnd string, payload float64, status string) {
	t.Helper()
	f.exec(t, `INSERT INTO cycle (unit_id, loader_unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, status)
	  VALUES ('DT-101', 'EX-01', 'OB', '2020-03-01', 'DS', $1, $1, $2, $3)`, at(dumpEnd), payload, status)
}

// stateLog inserts one closed unit_state_log interval of a unit.
func (f *fixture) stateLog(t *testing.T, unit, status, reason, from, to string) {
	t.Helper()
	f.exec(t, `INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, ended_at, operator_id, shift_date, shift_code)
	  VALUES ($1, $2, NULLIF($3, ''), $4, $5, 'OPR-1001', '2020-03-01', 'DS')`, unit, status, reason, at(from), at(to))
}

// fuelHour inserts one fuel_hourly row of DT-101 (3600 engine seconds).
func (f *fixture) fuelHour(t *testing.T, hour string, used, idle float64) {
	t.Helper()
	f.exec(t, `INSERT INTO fuel_hourly (unit_id, hour_start, fuel_used_l, engine_s, idle_fuel_l) VALUES ('DT-101', $1, $2, 3600, $3)`, at(hour), used, idle)
}
