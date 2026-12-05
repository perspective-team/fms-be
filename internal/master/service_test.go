package master

import (
	"reflect"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
)

// Old quickMessagesByKind (master.service.ts:274): active rows ordered by kind, sort, code, grouped by kind. Keys come
// out in the order the reduce first meets them (kinds sort alphabetically here), inactive rows are left out.
func TestQuickMessagesGrouped(t *testing.T) {
	pool := migratetest.Migrated(t)
	ctx := t.Context()
	for _, q := range []string{
		`DELETE FROM quick_message`,
		`INSERT INTO quick_message (code, kind, text, sort, is_active) VALUES
		   ('Q02', 'operator_to_dispatcher', 'Antri lama', 2, true),
		   ('Q01', 'operator_to_dispatcher', 'Siap', 1, true),
		   ('Q03', 'operator_to_dispatcher', 'Nonaktif', 0, false),
		   ('QB', 'operator_to_dispatcher', 'Sort sama, kode B', 5, true),
		   ('QA', 'operator_to_dispatcher', 'Sort sama, kode A', 5, true),
		   ('BC01', 'broadcast', 'Hujan {lokasi}', 1, true),
		   ('C01', 'dispatcher_to_operator', 'Merapat', 1, true)`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	svc := NewService(pool)
	got, err := svc.QuickMessagesByKind(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := jsjson.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"broadcast":[{"code":"BC01","text":"Hujan {lokasi}"}],"dispatcher_to_operator":[{"code":"C01","text":"Merapat"}],` +
		`"operator_to_dispatcher":[{"code":"Q01","text":"Siap"},{"code":"Q02","text":"Antri lama"},{"code":"QA","text":"Sort sama, kode A"},{"code":"QB","text":"Sort sama, kode B"}]}`
	if string(b) != want {
		t.Errorf("json\n got %s\nwant %s", b, want)
	}
	if list, ok := got.Get("operator_to_dispatcher"); !ok || len(list) != 4 {
		t.Errorf("operator_to_dispatcher = %v, %v", list, ok)
	}
}

func TestQuickMessagesEmpty(t *testing.T) {
	pool := migratetest.Migrated(t)
	if _, err := pool.Exec(t.Context(), `DELETE FROM quick_message`); err != nil {
		t.Fatal(err)
	}
	got, err := NewService(pool).QuickMessagesByKind(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if b, err := jsjson.Marshal(got); err != nil || string(b) != `{}` {
		t.Errorf("json = %s, %v; want {}", b, err)
	}
}

func TestQuickMessageTypesCheckType(t *testing.T) {
	jsjson.CheckType(t, reflect.TypeFor[*jsjson.Object[[]QuickMessage]]())
	jsjson.CheckType(t, reflect.TypeFor[Category]())
}

// The embedded copy of data/master/breakdown-categories.json (tools/sitedata/sync.sh): the nine categories of the
// tablet's breakdown sheet, code B01 to B09, in file order.
func TestBreakdownCategories(t *testing.T) {
	cats := BreakdownCategories()
	if len(cats) != 9 {
		t.Fatalf("%d categories, want 9", len(cats))
	}
	if first := (Category{Code: "B01", Name: "Ban pecah / bocor", Icon: "tire"}); cats[0] != first {
		t.Errorf("first = %+v, want %+v", cats[0], first)
	}
	if last := (Category{Code: "B09", Name: "Lainnya", Icon: "wrench"}); cats[8] != last {
		t.Errorf("last = %+v, want %+v", cats[8], last)
	}
	cats[0].Code = "changed" // callers get their own slice
	if BreakdownCategories()[0].Code != "B01" {
		t.Error("BreakdownCategories shares its slice between calls")
	}
}
