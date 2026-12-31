package haulplan

import (
	"archive/zip"
	"bytes"
	"flag"
	"mime/multipart"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/xlsx"
)

var head = []any{"Month", "Plan Prod", "Actual Prod", "%Achievement", "Plan Distance", "Plan UA", "Plan EWH", "Plan FR", "Plan Fuel Consumption"}

func planRow(month, prod any, fr float64) []any {
	return []any{month, prod, 1, 2, 28000, 82, 40000, fr, 1000}
}

// book is a workbook with one sheet; edit may change it before it is saved.
func book(t *testing.T, edit func(f *excelize.File, sheet string), rows ...[]any) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := f.GetSheetName(0)
	for i, r := range rows {
		name, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow(sheet, name, &r); err != nil {
			t.Fatal(err)
		}
	}
	if edit != nil {
		edit(f, sheet)
	}
	b, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func read(t *testing.T, file []byte) ([]rawRow, []string) {
	t.Helper()
	rows, skipped, problem := readSheet(t.Context(), file)
	if problem != "" {
		t.Fatal(problem)
	}
	return rows, skipped
}

func statuses(rows []PreviewRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Status)
	}
	return out
}

func TestParseMonth(t *testing.T) {
	for in, want := range map[string]string{
		"Jan-26": "2026-01", "Mei 2026": "2026-05", "Des'26": "2026-12", "October 2026": "2026-10", "2026-08": "2026-08",
		"Jan\u00a026": "2026-01", " Agu26 ": "2026-08",
		"Q1 - 26": "", "YTD - 26": "", "xyz-26": "", "2026-13": "", "": "", "Jan-026": "",
	} {
		if got := parseMonth(cell{kind: cellText, label: in}); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"2026-03-01": "2026-03", "2026-03-26": "2026-03", "2026-01-27": ""} {
		d, _ := time.Parse(time.DateOnly, in)
		if got := parseMonth(cell{kind: cellDate, date: d}); got != want {
			t.Errorf("date %s = %q, want %q", in, got, want)
		}
	}
}

func TestReadsPlanColumnsOnly(t *testing.T) {
	rows, skipped := read(t, book(t, nil, head, planRow("Jan-26", 241450, 0.07), planRow("Q1 - 26", 9, 0.07), planRow("YTD - 26", 9, 0.07)))
	if !slices.Equal(skipped, []string{"Q1 - 26", "YTD - 26"}) {
		t.Errorf("skipped %v", skipped)
	}
	out := checkRows(t.Context(), "internal", rows, nil)
	if len(out) != 1 || out[0].Status != statusNew || len(out[0].Errors) != 0 || out[0].N != 2 {
		t.Fatalf("rows %+v", out)
	}
	p := out[0].Plan
	if p.Group != "internal" || p.Month != "2026-01" || *p.Figures[productionTon] != 241450 || *p.Figures[uaUnits] != 82 ||
		p.Figures[paUnits] != nil || *p.Figures[fuelRatio] != 0.07 {
		t.Errorf("plan %+v", p)
	}
}

func TestStoredMonths(t *testing.T) {
	rows, _ := read(t, book(t, nil, head, planRow("Jan-26", 100, 0.07), planRow("Feb-26", 200, 0.07)))
	first := checkRows(t.Context(), "internal", rows, nil)
	jan, feb := *first[0].Plan, *first[1].Plan
	one := 1.0
	changed := feb
	changed.Figures[productionTon] = &one
	if got := statuses(checkRows(t.Context(), "internal", rows, []Plan{jan, changed})); !slices.Equal(got, []string{statusSame, statusReplace}) {
		t.Errorf("again %v", got)
	}
	if got := statuses(checkRows(t.Context(), "external", rows, []Plan{jan, feb})); !slices.Equal(got, []string{statusNew, statusNew}) {
		t.Errorf("other group %v", got)
	}
	// an empty actual in the new file keeps the stored actual, so it is no change
	for i := range rows {
		rows[i].cells[reportedTon] = cell{}
	}
	if got := statuses(checkRows(t.Context(), "internal", rows, []Plan{jan, feb})); *jan.Figures[reportedTon] != 1 || !slices.Equal(got, []string{statusSame, statusSame}) {
		t.Errorf("blank actual %v", got)
	}
}

func TestWrongRows(t *testing.T) {
	rows, _ := read(t, book(t, nil, head, planRow("Jan-26", 100, 0.07), planRow("Jan-26", 100, 0.07), planRow("Feb-26", "1.234,5", 0.07),
		planRow("Mar-26", nil, 0.07), planRow("Apr-26", -1, 0.07), planRow("Foo", 1, 0.07)))
	want := [][]string{
		{},
		{"Bulan ini sudah ada di baris 2. Sisakan satu."},
		{"Kolom Plan Prod bukan angka."},
		{"Kolom Plan Prod kosong."},
		{"Kolom Plan Prod tidak boleh minus."},
		{"Bulan Foo tidak dikenal. Tulis sebagai teks seperti Jan-26."},
	}
	for i, r := range checkRows(t.Context(), "internal", rows, nil) {
		if !slices.Equal(r.Errors, want[i]) || (r.Plan == nil) != (i > 0) || (r.Status == statusError) != (i > 0) {
			t.Errorf("row %d: %+v, want errors %v", r.N, r, want[i])
		}
	}
}

func TestWrongActualIsAWarning(t *testing.T) {
	for _, actual := range []any{"-", -5} {
		row := planRow("Jan-26", 100, 0.07)
		row[2] = actual
		rows, _ := read(t, book(t, nil, head, row))
		out := checkRows(t.Context(), "internal", rows, nil)
		if out[0].Status != statusNew || out[0].Plan.Figures[reportedTon] != nil ||
			!slices.Equal(out[0].Warnings, []string{"Kolom Actual Prod bukan angka yang benar, dianggap kosong."}) {
			t.Errorf("%v: %+v", actual, out[0])
		}
	}
}

func TestFuelRatioWarning(t *testing.T) {
	rows, _ := read(t, book(t, nil, head, planRow("Oct-26", 1, 0.0424), planRow("Nov-26", 1, 0.0408), planRow("Dec-26", 1, 0.0601)))
	out := checkRows(t.Context(), "external", rows, nil)
	if len(out[0].Warnings) != 0 || len(out[1].Warnings) != 0 || out[2].Plan == nil ||
		!slices.Equal(out[2].Warnings, []string{"Plan FR 0,060, bulan lain sekitar 0,042. Cek lagi file klien."}) {
		t.Errorf("warnings %v %v %v", out[0].Warnings, out[1].Warnings, out[2].Warnings)
	}
}

func setCell(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Formulas are never worked out: only the result stored in the file counts. Date cells are months.
func TestFormulaAndDateCells(t *testing.T) {
	file := book(t, func(f *excelize.File, s string) {
		setCell(t, f.SetCellFormula(s, "B2", "1+1"))
		setCell(t, f.SetCellFormula(s, "B3", "1+1"))
		setCell(t, f.SetCellValue(s, "A4", time.Date(2026, 3, 26, 0, 0, 0, 0, time.UTC)))
		setCell(t, f.SetCellValue(s, "A5", time.Date(2026, 1, 27, 0, 0, 0, 0, time.UTC)))
	}, head, planRow("Jan-26", 2, 0.07), planRow("Feb-26", nil, 0.07), planRow("x", 5, 0.07), planRow("x", 5, 0.07))
	rows, _ := read(t, file)
	out := checkRows(t.Context(), "internal", rows, nil)
	if out[0].Plan == nil || *out[0].Plan.Figures[productionTon] != 2 {
		t.Errorf("formula with a result: %+v", out[0])
	}
	if !slices.Equal(out[1].Errors, []string{"Kolom Plan Prod bukan angka."}) {
		t.Errorf("formula without a result: %+v", out[1])
	}
	if out[2].Plan == nil || out[2].Plan.Month != "2026-03" {
		t.Errorf("date cell: %+v", out[2])
	}
	want := "Bulan Tue Jan 27 2026 00:00:00 GMT+0000 (Coordinated Universal Time) tidak dikenal. Tulis sebagai teks seperti Jan-26."
	if !slices.Equal(out[3].Errors, []string{want}) {
		t.Errorf("27 January: %+v", out[3])
	}
}

// A figure merged over several months counts for each of them, as in ExcelJS; read as empty it would wipe the stored one.
func TestMergedCells(t *testing.T) {
	rows, _ := read(t, book(t, func(f *excelize.File, s string) {
		setCell(t, f.MergeCell(s, "E2", "E3")) // distance
		setCell(t, f.MergeCell(s, "B3", "C3")) // plan and actual of February
	}, head, planRow("Jan-26", 100, 0.07), planRow("Feb-26", 200, 0.07), planRow("Mar-26", 300, 0.07)))
	out := checkRows(t.Context(), "internal", rows, nil)
	feb := out[1].Plan
	if feb == nil || feb.Figures[distanceM] == nil || *feb.Figures[distanceM] != 28000 || *feb.Figures[reportedTon] != 200 {
		t.Errorf("February %+v", out[1])
	}
	if *out[2].Plan.Figures[reportedTon] != 1 {
		t.Errorf("March %+v", out[2])
	}
}

func zipBomb(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.Create("xl/worksheets/sheet1.xml")
	setCell(t, err)
	chunk := make([]byte, 1<<20)
	for range xlsx.UnzipLimit>>20 + 1 {
		_, err = f.Write(chunk)
		setCell(t, err)
	}
	setCell(t, w.Close())
	return b.Bytes()
}

func TestBadFiles(t *testing.T) {
	const notExcel = "File bukan Excel (.xlsx) yang valid. Simpan ulang sebagai .xlsx lalu coba lagi."
	const noHeader = "Kolom Month dan Plan Prod tidak ditemukan. Pakai file plan dengan judul kolom itu."
	many := [][]any{{"Month", "Plan Prod"}}
	for range maxRows + 50 {
		many = append(many, []any{"Jan-26", 1})
	}
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"empty":        {nil, notExcel},
		"text":         {[]byte("bukan excel"), notExcel},
		"zip bomb":     {zipBomb(t), notExcel},
		"other sheet":  {book(t, nil, []any{"Unit"}, []any{"a"}), noHeader},
		"no plan prod": {book(t, nil, []any{"Bulan", "Plan FR"}, []any{"Jan-26", 1}), noHeader},
		"no rows":      {book(t, nil, []any{"Bulan", " plan  PROD "}, []any{"YTD", 1}), "Belum ada baris bulan di file ini."},
		"many rows":    {book(t, nil, many...), "Maksimal 200 baris per file."},
	} {
		if _, _, got := readSheet(t.Context(), c.file); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

var update = flag.Bool("update", false, "write the parity upload of the plan preview")

// The upload of parity case haul-plans-preview-ok: a title row, a date month, a formula, a total row, figures merged over
// two months and a wrong row. The body is raw multipart because the case also sends the field `group`.
func TestWritePreviewFixture(t *testing.T) {
	file := book(t, func(f *excelize.File, s string) {
		setCell(t, f.SetCellValue(s, "A4", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
		setCell(t, f.SetCellFormula(s, "B3", "50+50"))
		setCell(t, f.MergeCell(s, "E3", "E4"))
	}, []any{"Plan 2026"}, head, planRow("Jan-26", 100, 0.07), planRow("x", 200.125, 0.0712345678), planRow("Q1 - 26", 9, 0.07),
		planRow("Mar-26", "1.234,5", 0.07), planRow("Des 2026", 300, 0.2))
	rows, skipped := read(t, file)
	out := checkRows(t.Context(), "internal", rows, nil)
	if got := statuses(out); !slices.Equal(got, []string{statusNew, statusNew, statusError, statusNew}) || len(skipped) != 1 {
		t.Fatalf("%v, skipped %v", got, skipped)
	}
	if !*update {
		return
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	setCell(t, w.SetBoundary("parityb"))
	setCell(t, w.WriteField("group", "internal"))
	part, err := w.CreateFormFile("file", "plan.xlsx")
	setCell(t, err)
	_, err = part.Write(file)
	setCell(t, err)
	setCell(t, w.Close())
	setCell(t, os.WriteFile("../../parity/cases/data/haul-plan-ok.multipart", b.Bytes(), 0o600))
}
