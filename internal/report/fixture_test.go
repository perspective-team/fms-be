package report

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/weather"
)

// testDay is the production day of the old service tests (reports.service.test.ts DAY).
const testDay = "2020-03-02"

// fixture is a migrated database with the master data of the old tests: two truck and excavator models, ten units, the
// materials OB (waste, BCM) and COAL (product, TON), fleets F1 (OB), F3 (COAL) and F4 (OB), and the delay codes the
// pareto needs. ctx carries the site state of a request (the initial shift schedule in Asia/Makassar, profile bka).
type fixture struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	repo *Repository
	svc  *Service
	cal  shift.Calendar
	ctx  context.Context
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	loc, err := time.LoadLocation("Asia/Makassar")
	if err != nil {
		t.Fatal(err)
	}
	cal, err := shift.NewCalendar(shift.InitialSchedule, loc)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{pool: pool, rdb: rdb, repo: NewRepository(pool), cal: cal}
	f.svc = NewService(f.repo, settings.NewService(pool, rdb, sitestate.NewProvider(pool, rdb)), weather.NewService(pool, rdb), rdb)
	f.ctx = sitestate.WithState(t.Context(), sitestate.State{Calendar: cal, Profile: sitestate.DefaultProfile})
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon, specs) VALUES
		   ('M-DT', 'dump_truck', 'Komatsu', 'HD785', 'truck', '{"fuel":{"working_lph":50}}'),
		   ('M-EX', 'excavator', 'Komatsu', 'PC1250', 'excavator', '{"fuel":{"working_lph":80}}')`,
		`INSERT INTO unit (id, model_id, class) VALUES
		   ('DT-101', 'M-DT', 'dump_truck'), ('DT-102', 'M-DT', 'dump_truck'), ('DT-201', 'M-DT', 'dump_truck'),
		   ('DT-202', 'M-DT', 'dump_truck'), ('DT-203', 'M-DT', 'dump_truck'), ('DT-301', 'M-DT', 'dump_truck'),
		   ('DT-302', 'M-DT', 'dump_truck'), ('DT-303', 'M-DT', 'dump_truck'),
		   ('EX-01', 'M-EX', 'excavator'), ('EX-03', 'M-EX', 'excavator'), ('EX-04', 'M-EX', 'excavator')`,
		`INSERT INTO material (code, name, unit, kind, sort, color) VALUES
		   ('OB', 'Overburden', 'BCM', 'waste', 1, 'chart-1'), ('COAL', 'Coal', 'TON', 'product', 2, 'chart-2')`,
		// fleets are keyed on a loading front (fleet_front_key); the loader stays as history
		`INSERT INTO geofence (id, name, type, geom) SELECT g, g, 'loading',
		   ST_Multi(ST_GeomFromText('POLYGON((116.85 -0.62, 116.851 -0.62, 116.851 -0.621, 116.85 -0.621, 116.85 -0.62))', 4326))
		 FROM unnest(ARRAY['GF-LZ-01', 'GF-LZ-03', 'GF-LZ-04']) AS g`,
		`INSERT INTO fleet (id, name, loader_unit_id, material_code, load_geofence_id, calibration) VALUES
		   ('F1', 'Fleet 1', 'EX-01', 'OB', 'GF-LZ-01', '{"productivity_per_hour": 400}'),
		   ('F3', 'Fleet 3', 'EX-03', 'COAL', 'GF-LZ-03', '{}'),
		   ('F4', 'Fleet 4', 'EX-04', 'OB', 'GF-LZ-04', '{"productivity_per_hour": 300}')`,
		`INSERT INTO delay_code (code, category, name) VALUES
		   ('S01', 'standby', 'Tunggu muat'), ('D01', 'delay', 'Antri'), ('S03', 'standby', 'ISHOMA')
		 ON CONFLICT (code) DO NOTHING`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus', 'A', 'operator')`,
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

// dayStart and dayEnd are the production day of date: 06:00 WITA to the next 06:00 WITA.
func (f *fixture) dayBounds(t *testing.T, date string) (time.Time, time.Time) {
	t.Helper()
	start, end, err := f.cal.ProductionDay(date)
	if err != nil {
		t.Fatal(err)
	}
	return start, end
}

// periodOf is the custom period of one production day, like periodOf of the old tests.
func (f *fixture) periodOf(t *testing.T, date string) Period {
	t.Helper()
	start, end := f.dayBounds(t, date)
	return Period{Preset: PresetCustom, From: start, To: end, Label: date}
}

// dsStart is the start of the day shift of testDay.
func (f *fixture) dsInfo(t *testing.T, date string) shift.Info {
	t.Helper()
	info, err := f.cal.ByDate(date, shift.DS)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// cycle inserts one valid cycle ending at `at`. An empty fleet is a cycle without a fleet.
func (f *fixture) cycle(t *testing.T, unit, fleet, loader, material string, payload float64, at time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO cycle (unit_id, fleet_id, loader_unit_id, material_code, shift_date, shift_code, load_end_at, dump_end_at, payload, status)
	  VALUES ($1, NULLIF($2, ''), NULLIF($3, ''), $4, $5::date, 'DS', $6, $6, $7, 'valid')`, unit, fleet, loader, material, testDay, at, payload)
}

// stateLog inserts one closed unit_state_log interval.
func (f *fixture) stateLog(t *testing.T, unit, status, reason string, from, to time.Time) {
	t.Helper()
	f.exec(t, `INSERT INTO unit_state_log (unit_id, status, reason_code, started_at, ended_at, shift_date, shift_code)
	  VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6::date, 'DS')`, unit, status, reason, from, to, testDay)
}
