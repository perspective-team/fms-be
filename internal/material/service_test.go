package material

import (
	"reflect"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

// Old loadMaterials (packages/db/src/repo/materials.ts:19): ORDER BY sort, code; density is null for products.
func TestMaterialsOrder(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	for _, q := range []string{
		`DELETE FROM material`,
		`INSERT INTO test_account (id, full_name, role, password_hash) VALUES ('adm', 'Admin', 'admin', 'x')`,
		`INSERT INTO material (code, name, unit, kind, density_t_per_bcm, color, sort, is_active, updated_at, updated_by) VALUES
		   ('ZZ', 'Terakhir', 'TON', 'product', NULL, 'chart-3', 9, false, NULL, NULL),
		   ('OB', 'Overburden', 'BCM', 'waste', 2.35, 'chart-1', 1, true, '2026-12-05T02:00:00.123Z', 'adm'),
		   ('COAL', 'Batubara', 'TON', 'product', 1.3, 'chart-2', 2, true, NULL, NULL),
		   ('AA', 'Sort sama, kode A', 'WMT', 'product', NULL, 'chart-2', 2, true, NULL, NULL)`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := NewService(pool).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	codes := make([]string, len(got))
	for i, m := range got {
		codes[i] = m.Code
	}
	if want := []string{"OB", "AA", "COAL", "ZZ"}; !reflect.DeepEqual(codes, want) {
		t.Fatalf("order = %v, want %v", codes, want)
	}
	b, err := jsjson.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	const wantOB = `{"code":"OB","name":"Overburden","kind":"waste","unit":"BCM","densityTPerBcm":2.35,"color":"chart-1","sort":1,"isActive":true,"updatedAt":"2026-12-05T02:00:00.123Z","updatedBy":"adm"}`
	if string(b) != wantOB {
		t.Errorf("OB json\n got %s\nwant %s", b, wantOB)
	}
	b, err = jsjson.Marshal(got[3])
	if err != nil {
		t.Fatal(err)
	}
	const wantZZ = `{"code":"ZZ","name":"Terakhir","kind":"product","unit":"TON","densityTPerBcm":null,"color":"chart-3","sort":9,"isActive":false,"updatedAt":null,"updatedBy":null}`
	if string(b) != wantZZ {
		t.Errorf("ZZ json\n got %s\nwant %s", b, wantZZ)
	}
}

func TestMaterialsEmptyIsNonNil(t *testing.T) {
	pool := migratetest.Migrated(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM material`); err != nil {
		t.Fatal(err)
	}
	got, err := NewService(pool).List(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("List = %#v, %v; want a non-nil empty slice", got, err)
	}
}

func TestMaterialDTOCheckType(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[MaterialDTO]())
}
