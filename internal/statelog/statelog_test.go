package statelog

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/shift"
)

const (
	unitID        = "DT-101"
	delayCode     = "D01"
	operatorID    = "OPR-1"
	pgUniqueError = "23505"
)

var t0 = time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

// newPool is a migrated throwaway database with one unit (unit_state_log references unit and equipment_model).
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := migratetest.Migrated(t)
	for _, q := range []string{
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M1', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('` + unitID + `', 'M1', 'dump_truck')`,
		`INSERT INTO delay_code (code, category, name) VALUES ('` + delayCode + `', 'delay', 'x') ON CONFLICT DO NOTHING`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('` + operatorID + `', 'N', 'A', 'operator')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func entry(at time.Time, status mining.UnitStatus, hadOpen bool) Entry {
	act := "hauling"
	return Entry{
		UnitID: unitID, StartedAt: at, Status: status, Activity: &act, Source: "auto",
		ShiftDate: "2026-12-01", ShiftCode: shift.DS, HadOpen: hadOpen,
	}
}

type row struct {
	startedAt time.Time
	endedAt   *time.Time
	status    string
	activity  *string
	source    string
	reason    *string
	operator  *string
}

func rows(t *testing.T, pool *pgxpool.Pool) []row {
	t.Helper()
	rs, err := pool.Query(t.Context(), `SELECT started_at, ended_at, status, activity, source, reason_code, operator_id FROM unit_state_log ORDER BY started_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.startedAt, &r.endedAt, &r.status, &r.activity, &r.source, &r.reason, &r.operator); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSwitchClosesAndOpens(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	t1 := t0.Add(10 * time.Minute)
	if err := Switch(t.Context(), pool, entry(t0, mining.StatusOperating, false)); err != nil {
		t.Fatal(err)
	}
	if err := Switch(t.Context(), pool, entry(t1, mining.StatusStandby, true)); err != nil {
		t.Fatal(err)
	}
	got := rows(t, pool)
	if len(got) != 2 {
		t.Fatalf("rows = %d, want 2", len(got))
	}
	if got[0].endedAt == nil || !got[0].endedAt.Equal(t1) || got[0].status != "operating" {
		t.Errorf("first row = %+v, want operating ended at %v", got[0], t1)
	}
	if got[1].endedAt != nil || !got[1].startedAt.Equal(t1) || got[1].status != "standby" {
		t.Errorf("second row = %+v, want standby open from %v", got[1], t1)
	}
}

func TestSwitchWithoutHadOpenLeavesOpenRow(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	if err := Switch(t.Context(), pool, entry(t0, mining.StatusOperating, false)); err != nil {
		t.Fatal(err)
	}
	// hadOpen false (the worker has no open interval in memory): nothing is closed, so a second open row breaks the
	// one-open-interval index, exactly like the old worker would.
	err := Switch(t.Context(), pool, entry(t0.Add(time.Minute), mining.StatusStandby, false))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgUniqueError {
		t.Fatalf("err = %v, want unique violation", err)
	}
	if got := rows(t, pool); len(got) != 1 || got[0].endedAt != nil {
		t.Fatalf("rows = %+v, want the first one untouched", got)
	}
}

func TestSwitchIdempotent(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	first := entry(t0, mining.StatusOperating, false)
	if err := Switch(t.Context(), pool, first); err != nil {
		t.Fatal(err)
	}
	second := entry(t0, mining.StatusDelay, true) // same started_at: replay or two changes in one second
	idle, reason, op := "idle", delayCode, operatorID
	second.Activity, second.Source = &idle, "tablet"
	second.ReasonCode, second.OperatorID = &reason, &op
	if err := Switch(t.Context(), pool, second); err != nil {
		t.Fatal(err)
	}
	got := rows(t, pool)
	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(got), got)
	}
	r := got[0]
	if r.endedAt != nil || r.status != "delay" || r.source != "tablet" || deref(r.activity) != idle ||
		deref(r.reason) != reason || deref(r.operator) != op {
		t.Errorf("row = %+v, want the values of the second switch, still open", r)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestSwitchNeverClosesLater(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	if err := Switch(t.Context(), pool, entry(t0, mining.StatusOperating, false)); err != nil {
		t.Fatal(err)
	}
	// a switch one minute before: the guard `started_at < at` keeps the later row open. The new row then hits the
	// one-open-interval index, the transaction rolls back and nothing changes.
	err := Switch(t.Context(), pool, entry(t0.Add(-time.Minute), mining.StatusStandby, true))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgUniqueError {
		t.Fatalf("err = %v, want unique violation", err)
	}
	got := rows(t, pool)
	if len(got) != 1 || got[0].endedAt != nil || !got[0].startedAt.Equal(t0) || got[0].status != "operating" {
		t.Fatalf("rows = %+v, want the later row open and alone", got)
	}
}

func TestOpenLogs(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	if got, err := OpenLogs(t.Context(), pool); err != nil || len(got) != 0 {
		t.Fatalf("empty table: %v, %v", got, err)
	}
	if err := Switch(t.Context(), pool, entry(t0, mining.StatusOperating, false)); err != nil {
		t.Fatal(err)
	}
	if err := Switch(t.Context(), pool, entry(t0.Add(time.Hour), mining.StatusStandby, true)); err != nil {
		t.Fatal(err)
	}
	got, err := OpenLogs(t.Context(), pool)
	if err != nil || len(got) != 1 {
		t.Fatalf("OpenLogs = %v, %v, want 1 row", got, err)
	}
	o := got[0]
	if o.UnitID != unitID || o.Status != mining.StatusStandby || !o.StartedAt.Equal(t0.Add(time.Hour)) ||
		o.ShiftDate != "2026-12-01" || o.ShiftCode != shift.DS || o.Source != "auto" || o.Activity == nil || o.ReasonCode != nil {
		t.Errorf("OpenLog = %+v", o)
	}
}

func TestSwitchInsideTransaction(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := Switch(t.Context(), tx, entry(t0, mining.StatusOperating, false)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, pool); len(got) != 0 {
		t.Fatalf("rows = %+v, want none after the outer rollback", got)
	}
}
