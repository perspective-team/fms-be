package parity

import (
	"slices"
	"testing"

	"github.com/xuri/excelize/v2"
)

// workbook builds an xlsx in memory: sheets in order, then fill sets cells.
func workbook(t *testing.T, sheets []string, fill func(f *excelize.File)) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	for _, s := range sheets {
		if _, err := f.NewSheet(s); err != nil { // "Sheet1" already exists and is kept
			t.Fatal(err)
		}
	}
	if !slices.Contains(sheets, "Sheet1") {
		if err := f.DeleteSheet("Sheet1"); err != nil {
			t.Fatal(err)
		}
	}
	fill(f)
	buf, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func set(t *testing.T, f *excelize.File, sheet, cell string, v any) {
	t.Helper()
	if err := f.SetCellValue(sheet, cell, v); err != nil {
		t.Fatal(err)
	}
}

func TestCompareXLSXEqualIgnoresStyle(t *testing.T) {
	plain := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "Unit")
		set(t, f, "Sheet1", "B1", 12.5)
		set(t, f, "Sheet1", "C1", true)
		set(t, f, "Sheet1", "A2", 45000)
	})
	styled := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "Unit")
		set(t, f, "Sheet1", "B1", 12.5)
		set(t, f, "Sheet1", "C1", true)
		set(t, f, "Sheet1", "A2", 45000)
		// a date format on a number: the formatted text differs, the raw serial does not
		date, err := f.NewStyle(&excelize.Style{NumFmt: 14})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", "A2", "A2", date); err != nil {
			t.Fatal(err)
		}
		bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, NumFmt: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellStyle("Sheet1", "A1", "C1", bold); err != nil {
			t.Fatal(err)
		}
		if err := f.SetColWidth("Sheet1", "A", "C", 40); err != nil {
			t.Fatal(err)
		}
		if err := f.MergeCell("Sheet1", "D1", "E1"); err != nil {
			t.Fatal(err)
		}
	})
	if d := CompareXLSX(plain, styled); len(d) != 0 {
		t.Fatalf("same values, other style: %+v", d)
	}
}

func TestCompareXLSXMergeIsNotCompared(t *testing.T) {
	fill := func(f *excelize.File) {
		set(t, f, "Sheet1", "D1", "x")
		set(t, f, "Sheet1", "F1", "y") // a value after the merge, so GetRows does not trim the covered cell E1
	}
	merged := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		fill(f)
		if err := f.MergeCell("Sheet1", "D1", "E1"); err != nil {
			t.Fatal(err)
		}
	})
	plain := workbook(t, []string{"Sheet1"}, fill)
	// without the unmerge in readSheet, E1 would read "x" on the merged side only
	if d := CompareXLSX(merged, plain); len(d) != 0 {
		t.Fatalf("merge on one side only: %+v", d)
	}
	if d := CompareXLSX(plain, merged); len(d) != 0 {
		t.Fatalf("merge on the other side only: %+v", d)
	}
}

func TestCompareXLSXNumberTolerance(t *testing.T) {
	book := func(v float64) []byte {
		return workbook(t, []string{"Sheet1"}, func(f *excelize.File) { set(t, f, "Sheet1", "A1", v) })
	}
	// date serials from two writers can differ in the last digits
	if d := CompareXLSX(book(45000.5), book(45000.500000001)); len(d) != 0 {
		t.Fatalf("relative difference 2e-14: %+v", d)
	}
	if d := CompareXLSX(book(45000.5), book(45000.51)); len(d) != 1 || d[0].Path != "xlsx.Sheet1!A1" {
		t.Fatalf("relative difference 2e-7 is a real diff: %+v", d)
	}
	if d := CompareXLSX(book(0), book(1e-12)); len(d) != 1 {
		t.Fatalf("zero against a tiny number is not within a relative tolerance: %+v", d)
	}
}

func TestCompareXLSXCellDiff(t *testing.T) {
	old := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "same")
		set(t, f, "Sheet1", "B5", 12)
	})
	neu := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "same")
		set(t, f, "Sheet1", "B5", "12")
	})
	d := CompareXLSX(old, neu)
	if len(d) != 1 || d[0].Path != "xlsx.Sheet1!B5" || d[0].Old != "12 (number)" || d[0].New != "12 (string)" {
		t.Fatalf("want one diff naming both types, got %+v", d)
	}
}

func TestCompareXLSXValueAndMissingCell(t *testing.T) {
	old := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1.0)
		set(t, f, "Sheet1", "A2", "x")
		set(t, f, "Sheet1", "C3", "only old")
	})
	neu := workbook(t, []string{"Sheet1"}, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		set(t, f, "Sheet1", "A2", "y")
	})
	d := CompareXLSX(old, neu)
	if len(d) != 2 || d[0].Path != "xlsx.Sheet1!A2" || d[1].Path != "xlsx.Sheet1!C3" || d[1].New != missing {
		t.Fatalf("1 and 1.0 are equal, a text and a missing cell are not: %+v", d)
	}
}

func TestCompareXLSXSheetOrder(t *testing.T) {
	fill := func(f *excelize.File) {
		set(t, f, "A", "A1", "a")
		set(t, f, "B", "A1", "b")
	}
	ab := workbook(t, []string{"A", "B"}, fill)
	ba := workbook(t, []string{"B", "A"}, fill)
	d := CompareXLSX(ab, ba)
	if len(d) != 1 || d[0].Path != "xlsx.sheets" || d[0].Old != `["A","B"]` || d[0].New != `["B","A"]` {
		t.Fatalf("want one sheet order diff, got %+v", d)
	}
}

func TestCompareXLSXNotAWorkbook(t *testing.T) {
	good := workbook(t, []string{"Sheet1"}, func(f *excelize.File) { set(t, f, "Sheet1", "A1", 1) })
	d := CompareXLSX(good, []byte("not a zip"))
	if len(d) != 1 || d[0].Path != "xlsx" || d[0].Old != "workbook" {
		t.Fatalf("got %+v", d)
	}
}
