package shiftclose

import (
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

func TestClosedShiftAndNearTrip(t *testing.T) {
	ctx, pool := t.Context(), migratetest.Migrated(t)
	at := time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC)
	for _, q := range []string{
		`INSERT INTO shift_close VALUES ('2026-12-30', 'DS', 'admin', now())`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M', 'dump_truck', 'b', 'm', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-1', 'M', 'dump_truck')`,
		`INSERT INTO material (code, name, kind, unit) VALUES ('M1', 'M', 'waste', 'BCM')`,
		`INSERT INTO cycle (unit_id, material_code, payload, load_end_at, dump_end_at, shift_date, shift_code, status, source)
			VALUES ('DT-1', 'M1', 10, '2026-12-30T02:30:00Z', '2026-12-30T03:01:59Z', '2026-12-30', 'DS', 'valid', 'geofence')`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for code, want := range map[string]bool{"DS": true, "NS": false} {
		if got, err := IsClosed(ctx, pool, Key{"2026-12-30", code}); err != nil || got != want {
			t.Errorf("%s closed = %v, %v", code, got, err)
		}
	}
	for _, tc := range []struct {
		shift time.Duration
		added bool
		want  bool
	}{{0, false, true}, {-2 * time.Second, false, false}, {0, true, false}} {
		if got, err := TripNear(ctx, pool, "DT-1", at.Add(tc.shift), tc.added); err != nil || got != tc.want {
			t.Errorf("near %v added %v = %v, %v", tc.shift, tc.added, got, err)
		}
	}

	// the second writer waits until the first transaction ends
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Lock(ctx, tx, Key{"2026-12-30", "DS"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		tx2, err := pool.Begin(ctx)
		if err == nil {
			err = Lock(ctx, tx2, Key{"2026-12-30", "DS"})
			_ = tx2.Rollback(ctx)
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("second lock did not wait: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	_ = tx.Rollback(ctx)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
