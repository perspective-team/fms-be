package dbgen_test

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

func seed(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'truck')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M1', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Budi', 'A', 'operator')`,
		`INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login, p2h)
		 VALUES ('DT-101', 'OPR-1001', '2026-11-05', 'DS', '2026-11-05T00:00:00Z', 12345.6, '{"a":1}')`,
		`INSERT INTO telemetry (unit_id, ts, geom, speed_kmh)
		 VALUES ('DT-101', '2026-11-05T00:00:05Z', ST_SetSRID(ST_MakePoint(116.5, -1.25), 4326), 12.3)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
}

func TestGeneratedTypes(t *testing.T) {
	pool := migratetest.Migrated(t)
	seed(t, pool)
	ctx := t.Context()
	q := dbgen.New(pool)

	s, err := q.OperatorSessionByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s.ShiftDate != "2026-11-05" {
		t.Errorf("ShiftDate = %q, want 2026-11-05", s.ShiftDate)
	}
	if s.HmLogin == nil || *s.HmLogin != 12345.6 {
		t.Errorf("HmLogin = %v, want 12345.6", s.HmLogin)
	}
	if s.LogoutAt != nil {
		t.Errorf("LogoutAt = %v, want nil", s.LogoutAt)
	}
	var p2h map[string]float64
	if err := json.Unmarshal(s.P2h, &p2h); err != nil || len(p2h) != 1 || p2h["a"] != 1 {
		t.Errorf("P2h = %s (%v), want {\"a\":1}", s.P2h, err)
	}

	pos, err := q.UnitLastPositions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pos) != 1 {
		t.Fatalf("positions = %d, want 1", len(pos))
	}
	if float64(pos[0].SpeedKmh) != 12.3 {
		t.Errorf("SpeedKmh = %v, want exactly 12.3", float64(pos[0].SpeedKmh))
	}
	if pos[0].Lon != 116.5 || pos[0].Lat != -1.25 {
		t.Errorf("lon/lat = %v/%v, want 116.5/-1.25", pos[0].Lon, pos[0].Lat)
	}
}
