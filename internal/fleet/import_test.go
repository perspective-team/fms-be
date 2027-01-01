package fleet

// Excel import without a database: reading the sheet and turning the cells into drafts (port of
// M:fleets/fleet-import.test.ts, the workbooks are built in the test like the old one built them), the template, and
// the parity fixture files.

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
)

var update = flag.Bool("update", false, "write the import fixture workbooks (testdata and parity/cases/data)")

var testLookups = ImportLookups{
	Fronts:    []ImportFront{{ID: "GF-LZ-01", Name: "Area Front EX-01"}, {ID: "GF-LZ-05", Name: "Area Front EX-05"}},
	Materials: []ImportMaterial{{Code: "COAL", Name: "Batubara"}, {Code: "OB", Name: "Overburden"}},
	Dumps:     []ImportDump{{ID: "GF-DZ-ROM", Name: "ROM Stockpile", MaterialCode: ptr("COAL")}},
	Trucks:    []ImportTruck{{UnitID: "DT-305", ModelID: "FMX440-8x4"}, {UnitID: "DT-306", ModelID: "FMX440-8x4"}},
}

var head = []any{"Nama fleet", "Front loading", "Material", "Dumping point", "Truk", "Aktif"}

// book is the old xlsx(): one sheet (Fleet unless named), one row per slice from row 1; an empty slice is an empty row.
func book(t *testing.T, rows [][]any, sheet ...string) []byte {
	t.Helper()
	name := "Fleet"
	if len(sheet) > 0 {
		name = sheet[0]
	}
	return books(t, map[string][][]any{name: rows}, name)
}

// books writes several sheets in the given order.
func books(t *testing.T, sheets map[string][][]any, order ...string) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	for i, name := range order {
		if i == 0 {
			mustOK(t, f.SetSheetName("Sheet1", name))
		} else if _, err := f.NewSheet(name); err != nil {
			t.Fatal(err)
		}
		for r, row := range sheets[name] {
			if len(row) == 0 {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(1, r+1)
			mustOK(t, f.SetSheetRow(name, cell, &row))
		}
	}
	buf, err := f.WriteToBuffer()
	mustOK(t, err)
	return buf.Bytes()
}

func readOK(t *testing.T, file []byte) []rawRow {
	t.Helper()
	rows, msg := readFleetSheet(t.Context(), file)
	if msg != "" {
		t.Fatalf("read: %s", msg)
	}
	return rows
}

func readErr(t *testing.T, file []byte, part string) {
	t.Helper()
	rows, msg := readFleetSheet(t.Context(), file)
	if !strings.Contains(msg, part) || rows != nil {
		t.Errorf("error %q (rows %v), want it to contain %q", msg, rows, part)
	}
}

// The header row is found by its content, empty rows are skipped, the Excel row number is kept.
func TestReadFleetSheetFindsHeader(t *testing.T) {
	rows := readOK(t, book(t, [][]any{
		{"Daftar fleet"},
		head,
		{"Fleet A", "gf-lz-05", "coal", "GF-DZ-ROM", "DT-305, DT-306", "Ya"},
		{},
		{"Fleet B", "Area Front EX-01", "OB", "ROM Stockpile", nil, nil},
	}))
	got := [][]any{}
	for _, r := range rows {
		got = append(got, []any{r.N, r.Name, r.Front})
	}
	if want := [][]any{{3, "Fleet A", "gf-lz-05"}, {5, "Fleet B", "Area Front EX-01"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("rows %v, want %v", got, want)
	}
}

// A template from before 27 Dec 2026 still says Titik buang.
func TestReadFleetSheetOldHeader(t *testing.T) {
	rows := readOK(t, book(t, [][]any{
		{"Nama fleet", "Front loading", "Material", "Titik buang", "Truk", "Aktif"}, {"A", "GF-LZ-05", "COAL", "GF-DZ-ROM", "", ""},
	}))
	if len(rows) != 1 || rows[0].Dump != "GF-DZ-ROM" {
		t.Errorf("rows %+v", rows)
	}
}

// Headers that do not match, a missing column, no rows, and a file that is not Excel: a clear message each.
func TestReadFleetSheetErrors(t *testing.T) {
	readErr(t, book(t, [][]any{{"a", "b"}, {"1", "2"}}), "Judul kolom")
	readErr(t, book(t, [][]any{{"Nama fleet", "Front loading", "Material", "Truk"}, {"x"}}), "Dumping point")
	readErr(t, book(t, [][]any{head}), "Belum ada baris")
	readErr(t, []byte("bukan excel"), "bukan Excel")
}

func TestReadFleetSheetMaxRows(t *testing.T) {
	rows := [][]any{head}
	for i := range 51 {
		rows = append(rows, []any{fmt.Sprintf("F%d", i), "GF-LZ-01", "COAL", "GF-DZ-ROM", "", "Ya"})
	}
	readErr(t, book(t, rows), "50")
	readOK(t, book(t, rows[:51])) // 50 rows are fine
}

// The template reads back (the Fleet sheet has only the header) and has a Petunjuk sheet.
func TestTemplateReadsBack(t *testing.T) {
	file, err := buildTemplate(t.Context(), testLookups)
	mustOK(t, err)
	f, err := excelize.OpenReader(bytes.NewReader(file))
	mustOK(t, err)
	defer func() { _ = f.Close() }()
	if got := f.GetSheetList(); !slices.Equal(got, []string{"Fleet", "Petunjuk"}) {
		t.Errorf("sheets %v", got)
	}
	rows, err := f.GetRows("Fleet")
	mustOK(t, err)
	if len(rows) != 1 || !reflect.DeepEqual(anySlice(rows[0]), head) {
		t.Errorf("Fleet sheet %q", rows)
	}
	readErr(t, file, "Belum ada baris") // the header is found, there is no row yet
}

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// The help sheet: how to fill in (with the 50 of IMPORT_MAX_ROWS), then one table per code list.
func TestTemplateXLSX(t *testing.T) {
	l := testLookups
	l.Dumps = append(l.Dumps, ImportDump{ID: "GF-DZ-WD", Name: "Waste Dump"})
	file, err := buildTemplate(t.Context(), l)
	mustOK(t, err)
	f, err := excelize.OpenReader(bytes.NewReader(file))
	mustOK(t, err)
	defer func() { _ = f.Close() }()
	rows, err := f.GetRows("Petunjuk")
	mustOK(t, err)
	want := [][]string{
		{"Isi sheet Fleet mulai baris 2, satu baris satu fleet (maksimal 50)."},
		{"Front loading: ID atau nama front loading, mis. GF-LZ-05."},
		{"Material: kode atau nama material. Dumping point: ID atau nama dumping point."},
		{"Truk: kode dump truck dipisah koma, boleh kosong. Aktif: Ya atau Tidak (kosong = Ya)."},
		{"Nama fleet yang sudah ada dilewati, jadi file yang sama aman diimport ulang."},
		{"Contoh: Fleet EX-05 | GF-LZ-05 | COAL | GF-DZ-ROM | DT-305, DT-306 | Ya"},
		nil,
		{"Front loading"},
		{"ID", "Nama"},
		{"GF-LZ-01", "Area Front EX-01"},
		{"GF-LZ-05", "Area Front EX-05"},
		nil,
		{"Material"},
		{"Kode", "Nama"},
		{"COAL", "Batubara"},
		{"OB", "Overburden"},
		nil,
		{"Dumping point"},
		{"ID", "Nama", "Material"},
		{"GF-DZ-ROM", "ROM Stockpile", "COAL"},
		{"GF-DZ-WD", "Waste Dump", "Semua"},
		nil,
		{"Truk"},
		{"Kode", "Model"},
		{"DT-305", "FMX440-8x4"},
		{"DT-306", "FMX440-8x4"},
	}
	if len(rows) != len(want) {
		t.Fatalf("Petunjuk has %d rows, want %d: %q", len(rows), len(want), rows)
	}
	for i := range want {
		if len(rows[i]) != len(want[i]) || (len(want[i]) > 0 && !slices.Equal(rows[i], want[i])) {
			t.Errorf("row %d: %q, want %q", i+1, rows[i], want[i])
		}
	}
	// every cell is text, like ExcelJS strings
	typ, err := f.GetCellType("Petunjuk", "A10")
	mustOK(t, err)
	if typ == excelize.CellTypeNumber || typ == excelize.CellTypeUnset {
		t.Errorf("A10 type %v", typ)
	}
	// English: the texts go through the catalogue, the column headers of the Fleet sheet do not
	en, err := buildTemplate(i18n.WithLocale(t.Context(), i18n.LocaleEN), l)
	mustOK(t, err)
	fe, err := excelize.OpenReader(bytes.NewReader(en))
	mustOK(t, err)
	defer func() { _ = fe.Close() }()
	a1, _ := fe.GetCellValue("Petunjuk", "A1")
	b9, _ := fe.GetCellValue("Petunjuk", "B9")
	h1, _ := fe.GetCellValue("Fleet", "A1")
	if a1 != "Fill the Fleet sheet from row 2, one row per fleet (at most 50)." || b9 != "Name" || h1 != "Nama fleet" {
		t.Errorf("english %q %q %q", a1, b9, h1)
	}
}

func raw(o rawRow) rawRow {
	r := rawRow{N: 2, Name: "Fleet A", Front: "GF-LZ-05", Material: "COAL", Dump: "GF-DZ-ROM"}
	for _, p := range []struct {
		dst *string
		v   string
	}{
		{&r.Name, o.Name}, {&r.Front, o.Front}, {&r.Material, o.Material}, {&r.Dump, o.Dump},
	} {
		if p.v != "" {
			*p.dst = p.v
		}
	}
	r.Trucks, r.Active = o.Trucks, o.Active
	return r
}

// Lower-case codes, front, material and dump by name, trucks split by comma, semicolon or space, Aktif empty = Ya.
func TestRowToDraft(t *testing.T) {
	r := rowToDraft(t.Context(), raw(rawRow{Front: "area front ex-05", Material: "batubara", Dump: "rom stockpile", Trucks: "dt-305; DT-306 dt-305"}), testLookups)
	if len(r.Errors) != 0 {
		t.Errorf("errors %v", r.Errors)
	}
	want := mining.FleetDraft{
		Name: "Fleet A", LoadGeofenceID: ptr("GF-LZ-05"), MaterialCode: ptr("COAL"), DumpGeofenceID: ptr("GF-DZ-ROM"),
		TruckIDs: []string{"DT-305", "DT-306"}, IsActive: true,
	}
	if !reflect.DeepEqual(r.Draft, want) {
		t.Errorf("draft %+v, want %+v", r.Draft, want)
	}
	if r.DumpName == nil || *r.DumpName != "ROM Stockpile" {
		t.Errorf("dumpName %v", r.DumpName)
	}
	if rowToDraft(t.Context(), raw(rawRow{Active: "Tidak"}), testLookups).Draft.IsActive {
		t.Error("Tidak is not inactive")
	}
}

// Wrong cells: one message per column.
func TestRowToDraftErrors(t *testing.T) {
	r := rowToDraft(t.Context(), rawRow{N: 2, Name: "Fleet A", Material: "EMAS", Dump: "GF-DZ-X", Trucks: "DT-999", Active: "mungkin"}, testLookups)
	if len(r.Errors) != 5 {
		t.Fatalf("errors %q", r.Errors)
	}
	order := []string{"Front loading kosong", "EMAS", "GF-DZ-X", "DT-999", "Ya atau Tidak"}
	for i, part := range order {
		if !strings.Contains(r.Errors[i], part) {
			t.Errorf("error %d %q, want %q", i, r.Errors[i], part)
		}
	}
	if len(r.Draft.TruckIDs) != 0 || r.Draft.TruckIDs == nil || r.Draft.LoadGeofenceID != nil || r.Draft.MaterialCode != nil || r.Draft.DumpGeofenceID != nil {
		t.Errorf("draft %+v", r.Draft)
	}
	// the front message keeps the cell as typed (an unknown front stays null), the truck message the upper-case codes
	r = rowToDraft(t.Context(), raw(rawRow{Front: "gf-lz-99", Trucks: "dt-1, dt-2,DT-305"}), testLookups)
	if !slices.Equal(r.Errors, []string{
		"Front loading gf-lz-99 tidak dikenal. Pakai ID atau nama dari sheet Petunjuk.",
		"Truk DT-1, DT-2 tidak dikenal. Pakai kode dari sheet Petunjuk.",
	}) || r.Draft.LoadGeofenceID != nil || !slices.Equal(r.Draft.TruckIDs, []string{"DT-305"}) {
		t.Errorf("%q %+v", r.Errors, r.Draft)
	}
}

// What ExcelJS `cell.text` gives for cells that are not text: a number as JS prints it, a boolean as true or false.
// The Fleet sheet is used even when it is not the first; without it the first sheet is read.
func TestReadFleetSheetCellText(t *testing.T) {
	file := books(t, map[string][][]any{
		"Lain":  {{"x"}},
		"Fleet": {head, {12.5, "GF-LZ-05", "COAL", "GF-DZ-ROM", 305, true}, {" Fleet C ", " gf-lz-01 ", " OB", "x", nil, false}},
	}, "Lain", "Fleet")
	rows := readOK(t, file)
	if len(rows) != 2 || rows[0].Name != "12.5" || rows[0].Trucks != "305" || rows[0].Active != "true" ||
		rows[1].Name != "Fleet C" || rows[1].Front != "gf-lz-01" || rows[1].Active != "false" {
		t.Errorf("rows %+v", rows)
	}
}

// Without a Fleet sheet the first sheet is read; headers in any order and case; Aktif is optional.
func TestReadFleetSheetLayout(t *testing.T) {
	rows := readOK(t, book(t, [][]any{head, {"Fleet D", "GF-LZ-05", "COAL", "GF-DZ-ROM"}}, "Data"))
	if len(rows) != 1 || rows[0].Name != "Fleet D" || rows[0].Active != "" {
		t.Errorf("first sheet rows %+v", rows)
	}
	// headers in another order and case, Aktif left out (optional)
	rows = readOK(t, book(t, [][]any{{"TRUK", " front loading ", "Titik Buang", "material", "nama fleet"}, {"DT-305", "GF-LZ-05", "ROM", "COAL", "Fleet E"}}))
	if len(rows) != 1 || rows[0].Name != "Fleet E" || rows[0].Front != "GF-LZ-05" || rows[0].Trucks != "DT-305" || rows[0].Dump != "ROM" {
		t.Errorf("reordered rows %+v", rows)
	}
	readErr(t, book(t, [][]any{{"Nama fleet", "Front loading", "Material"}, {"x"}}), "Kolom Dumping point, Truk tidak ada.")
}

// English messages come from the catalogue.
func TestReadFleetSheetEnglish(t *testing.T) {
	_, msg := readFleetSheet(i18n.WithLocale(t.Context(), i18n.LocaleEN), []byte("x"))
	if msg != "The file is not a valid Excel (.xlsx) file. Download the template and fill it again." {
		t.Errorf("%q", msg)
	}
}

// fixtures are the workbooks of the parity cases (parity/cases/fleet-import). They hold codes of the parity seed.
func fixtures(t *testing.T) map[string][]byte {
	t.Helper()
	rows51 := [][]any{head}
	for i := range 51 {
		rows51 = append(rows51, []any{fmt.Sprintf("Fleet Impor %d", i), "GF-LZ-04", "OB", "GF-DZ-T2", "", "Tidak"})
	}
	return map[string][]byte{
		// the rows the import case sends: a new fleet (off, no trucks, so it can be deleted again) and one that exists
		"fleet-import-ok.xlsx": book(t, [][]any{
			{"Import fleet"},
			head,
			{"Fleet Impor Parity", "gf-lz-04", "ob", "GF-DZ-T2", "", "Tidak"},
			{},
			{"fleet ex-01", "GF-LZ-01", "OB", "GF-DZ-T1", "", "Ya"},
		}),
		// every kind of row: new with trucks, by names, wrong cells, rules of the editor, a truck used twice
		"fleet-import-rows.xlsx": book(t, [][]any{
			head,
			{"Fleet Impor A", "GF-LZ-05", "COAL", "GF-DZ-ROM", "DT-305; dt-306", "ya"},
			{"Fleet Impor B", "Area Front EX-05", "COAL", "GF-DZ-ROM", "DT-305", "Ya"},
			{"Fleet Impor C", "", "EMAS", "GF-DZ-X", "DT-999", "mungkin"},
			{"Fleet Impor D", "GF-LZ-02", "OB", "GF-DZ-B1", nil, nil},
			{"ab", "GF-LZ-04", "OB", "GF-DZ-T2", nil, "Tidak"},
			{"Fleet EX-01", "GF-LZ-01", "OB", "GF-DZ-T1", nil, nil},
			{12.5, "GF-LZ-04", "overburden", "gf-dz-t2", 305, true},
		}),
		"fleet-import-51.xlsx":      book(t, rows51),
		"fleet-import-headers.xlsx": book(t, [][]any{{"a", "b"}, {"1", "2"}}),
		"fleet-import-missing.xlsx": book(t, [][]any{{"Nama fleet", "Front loading", "Material", "Truk"}, {"x"}}),
		"fleet-import-empty.xlsx":   book(t, [][]any{head}),
		"fleet-import-not-zip.xlsx": []byte("bukan excel\n"),
		// one byte over the 2 MiB limit; the size is checked before the file is read
		"fleet-import-big.xlsx": bytes.Repeat([]byte("x"), importMaxBytes+1),
	}
}

// The fixture workbooks read as the cases expect; with -update they are written to parity/cases/data.
func TestWriteImportFixtures(t *testing.T) {
	for name, file := range fixtures(t) {
		_, msg := readFleetSheet(t.Context(), file)
		wantOK := name == "fleet-import-ok.xlsx" || name == "fleet-import-rows.xlsx"
		if (msg == "") != wantOK {
			t.Errorf("%s: %q", name, msg)
		}
		if *update {
			mustOK(t, os.WriteFile(filepath.Join("../../parity/cases/data", name), file, 0o600))
		}
	}
}
