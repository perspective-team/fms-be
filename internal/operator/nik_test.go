package operator

import (
	"testing"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

func TestNikTakenExcept(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO operator (id, full_name, crew, role, employee_no) VALUES
	  ('OPR-1', 'Agus', 'A', 'operator', '3201'), ('OPR-2', 'Budi', 'B', 'operator', NULL)`); err != nil {
		t.Fatal(err)
	}
	opr1, opr2 := "OPR-1", "OPR-2"
	for _, c := range []struct {
		name   string
		nik    string
		except *string
		want   bool
	}{
		{"taken, nobody excluded", "3201", nil, true},
		{"taken by the operator being saved", "3201", &opr1, false},
		{"taken by another operator", "3201", &opr2, true},
		{"free", "9999", nil, false},
		{"free, operator excluded", "9999", &opr1, false},
	} {
		got, err := NikTaken(ctx, pool, c.nik, c.except)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: NikTaken = %v, want %v", c.name, got, c.want)
		}
	}
}

// The pre-check can lose a race with a second save; the index then refuses the write and the old nikTaken(e) turned
// that error into the same 409. IsNikViolation is that test of the error.
func TestIsNikViolation(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO operator (id, full_name, crew, role, employee_no) VALUES ('OPR-1', 'Agus', 'A', 'operator', '3201')`); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(ctx, `INSERT INTO operator (id, full_name, crew, role, employee_no) VALUES ('OPR-2', 'Budi', 'B', 'operator', '3201')`)
	if !IsNikViolation(err) {
		t.Errorf("IsNikViolation(%v) = false", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO operator (id, full_name, crew, role, employee_no) VALUES ('OPR-1', 'Dobel id', 'B', 'operator', '1')`)
	if err == nil || IsNikViolation(err) {
		t.Errorf("a duplicate id (%v) is not a NIK violation", err)
	}
	if IsNikViolation(nil) {
		t.Error("IsNikViolation(nil) = true")
	}
}
