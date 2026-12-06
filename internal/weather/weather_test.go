package weather

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
)

var day = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func hm(h, m int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

func exec(t *testing.T, pool *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), q, args...); err != nil {
		t.Fatalf("%s: %v", strings.Join(strings.Fields(q), " "), err)
	}
}

// seed: the window under test is 10:00 to 12:00. The weather rows touch its edges every way:
//   - A hujan_lebat 08:00 to 10:30 starts before the window (clipped to 10:00 to 10:30)
//   - B hujan_ringan 11:30 to now is still open (runs to the window end)
//   - C hujan_ringan 12:00 to 13:00 starts exactly at the window end (not in the window)
//   - D hujan_ringan 09:00 to 10:00 ends exactly at the window start (not in the window)
//   - E cerah 10:45 to 11:00 is inside the window but is not rain
//
// Standby: DT-1 09:00 to 11:00; DT-2 10:10 to 10:20 and from 11:45 on (open).
func seed(t *testing.T) *Service {
	t.Helper()
	pool := migratetest.Migrated(t)
	exec(t, pool, `INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('HD', 'dump_truck', 'B', 'M', 'truck')`)
	exec(t, pool, `INSERT INTO unit (id, model_id, class) VALUES ('DT-1', 'HD', 'dump_truck'), ('DT-2', 'HD', 'dump_truck')`)
	exec(t, pool, `INSERT INTO weather_log (started_at, ended_at, condition) VALUES
	  ($1, $2, 'hujan_lebat'), ($3, NULL, 'hujan_ringan'), ($4, $5, 'hujan_ringan'), ($6, $7, 'hujan_ringan'), ($8, $9, 'cerah')`,
		hm(8, 0), hm(10, 30), hm(11, 30), hm(12, 0), hm(13, 0), hm(9, 0), hm(10, 0), hm(10, 45), hm(11, 0))
	exec(t, pool, `INSERT INTO unit_state_log (unit_id, status, started_at, ended_at, shift_date, shift_code) VALUES
	  ('DT-1', 'standby', $1, $2, '2026-12-01', 'DS'),
	  ('DT-2', 'standby', $3, $4, '2026-12-01', 'DS'),
	  ('DT-2', 'standby', $5, NULL, '2026-12-01', 'DS')`, hm(9, 0), hm(11, 0), hm(10, 10), hm(10, 20), hm(11, 45))
	return NewService(pool, testenv.Redis(t))
}

func TestSpansOverlap(t *testing.T) {
	s := seed(t)
	got, err := s.Spans(t.Context(), hm(10, 0), hm(12, 0))
	if err != nil {
		t.Fatal(err)
	}
	// every row that touches [10:00, 12:00): A, E, B in start order; C starts at the end and D ends at the start
	var conds []string
	for _, sp := range got {
		conds = append(conds, sp.Condition)
	}
	if want := []string{"hujan_lebat", "cerah", "hujan_ringan"}; !slices.Equal(conds, want) {
		t.Fatalf("conditions %v, want %v", conds, want)
	}
	if !got[0].StartedAt.Equal(hm(8, 0)) || got[0].EndedAt == nil || !got[0].EndedAt.Equal(hm(10, 30)) {
		t.Errorf("first span %+v", got[0])
	}
	if got[2].EndedAt != nil {
		t.Errorf("the open span has an end: %v", got[2].EndedAt)
	}
}

func TestRainOverlap(t *testing.T) {
	s := seed(t)
	got, err := s.Rain(t.Context(), hm(10, 0), hm(12, 0), nil)
	if err != nil {
		t.Fatal(err)
	}
	// 10:00 to 10:30 and 11:30 to 12:00
	if got.RainS != 3600 {
		t.Errorf("RainS = %v, want 3600", got.RainS)
	}
	slices.SortFunc(got.Standby, func(a, b StandbyRow) int { return strings.Compare(a.UnitID, b.UnitID) })
	// DT-1 stood by all of the first window; DT-2 10 min in it and 15 min in the second (open row)
	want := []StandbyRow{{UnitID: "DT-1", Cls: "dump_truck", Seconds: 1800}, {UnitID: "DT-2", Cls: "dump_truck", Seconds: 1500}}
	if !slices.Equal(got.Standby, want) {
		t.Errorf("Standby = %+v, want %+v", got.Standby, want)
	}
	// one unit: only its row
	dt2 := "DT-2"
	one, err := s.Rain(t.Context(), hm(10, 0), hm(12, 0), &dt2)
	if err != nil {
		t.Fatal(err)
	}
	if one.RainS != 3600 || !slices.Equal(one.Standby, want[1:]) {
		t.Errorf("Rain for DT-2 = %+v, want RainS 3600 and %+v", one, want[1:])
	}
}

// No rain in the window: zero seconds and an empty (not nil) list, which the old code encoded as [].
func TestRainNone(t *testing.T) {
	s := seed(t)
	got, err := s.Rain(t.Context(), hm(10, 30), hm(11, 30), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.RainS != 0 || got.Standby == nil || len(got.Standby) != 0 {
		t.Errorf("Rain = %+v, want 0 and an empty list", got)
	}
}
