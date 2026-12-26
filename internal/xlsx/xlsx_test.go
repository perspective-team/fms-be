package xlsx

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	wita = "Asia/Makassar"
	wib  = "Asia/Jakarta"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func inZone(ctx context.Context, tz string) context.Context {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		panic(err)
	}
	return sitestate.WithState(ctx, sitestate.State{Calendar: shift.Calendar{Loc: loc}})
}

func build(ctx context.Context, t *testing.T, sheets ...Sheet) []byte {
	t.Helper()
	b, err := Build(ctx, "Laporan", "5 Nov 2026", "Site Bukit Arang", sheets)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func open(t *testing.T, b []byte) *excelize.File {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func raw(t *testing.T, f *excelize.File, sheet, cell string) string {
	t.Helper()
	v, err := f.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func style(t *testing.T, f *excelize.File, sheet, cell string) *excelize.Style {
	t.Helper()
	id, err := f.GetCellStyle(sheet, cell)
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.GetStyle(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// zipPart reads one file of the xlsx package, for what excelize cannot read back (the autofilter).
func zipPart(t *testing.T, b []byte, name string) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		if f.Name != name {
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		out, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	t.Fatalf("no %s in the package", name)
	return ""
}

// TestWallClock is excel.test.ts: the hour in the cell is the wall clock of the site zone.
func TestWallClock(t *testing.T) {
	at := time.Date(2026, 11, 13, 23, 30, 0, 0, time.UTC)
	if got, want := WallClock(at, zone(t, wita)).Format(time.RFC3339Nano), "2026-11-14T07:30:00Z"; got != want {
		t.Errorf("WITA: got %s, want %s", got, want)
	}
	if got, want := WallClock(at, zone(t, wib)).Format(time.RFC3339Nano), "2026-11-14T06:30:00Z"; got != want {
		t.Errorf("WIB: got %s, want %s", got, want)
	}
	// seconds stay, milliseconds go (the old code rebuilt the date from its parts up to the second)
	withMs := time.Date(2026, 11, 13, 23, 30, 12, 987_000_000, time.UTC)
	if got, want := WallClock(withMs, zone(t, wita)).Format(time.RFC3339Nano), "2026-11-14T07:30:12Z"; got != want {
		t.Errorf("ms: got %s, want %s", got, want)
	}
}

func TestExcelDatesWallClock(t *testing.T) {
	at := time.Date(2026, 12, 3, 0, 30, 0, 0, time.UTC)
	for _, c := range []struct{ tz, want string }{{wita, "2026-12-03 08:30"}, {wib, "2026-12-03 07:30"}} {
		sheet := Sheet{Name: "Tanggal", Columns: []Column{{Header: "Waktu", Key: "at", NumFmt: FmtDT}}, Rows: []map[string]any{{"at": at}}}
		f := open(t, build(inZone(t.Context(), c.tz), t, sheet))
		serial, err := excelize.ExcelDateToTime(mustFloat(t, raw(t, f, "Tanggal", "A5")), false)
		if err != nil {
			t.Fatal(err)
		}
		if got := serial.Format("2006-01-02 15:04"); got != c.want {
			t.Errorf("%s: cell is %s, want %s", c.tz, got, c.want)
		}
		if got := style(t, f, "Tanggal", "A5"); got.CustomNumFmt == nil || *got.CustomNumFmt != FmtDT {
			t.Errorf("%s: number format %v, want %q", c.tz, got.CustomNumFmt, FmtDT)
		}
	}
}

// Without site state the site zone is the old default, WITA.
func TestExcelDatesDefaultZone(t *testing.T) {
	at := time.Date(2026, 12, 3, 0, 30, 0, 0, time.UTC)
	sheet := Sheet{Name: "T", Columns: []Column{{Header: "Waktu", Key: "at"}}, Rows: []map[string]any{{"at": at}}}
	f := open(t, build(t.Context(), t, sheet))
	serial, err := excelize.ExcelDateToTime(mustFloat(t, raw(t, f, "T", "A5")), false)
	if err != nil {
		t.Fatal(err)
	}
	if got := serial.Format("2006-01-02 15:04"); got != "2026-12-03 08:30" {
		t.Errorf("cell is %s", got)
	}
}

// A time is the ExcelJS serial 25569 + ms / 86 400 000 of the wall clock, written in full (not cut to 15 digits), with a
// date style: the column format, or FmtDT when the column has none.
func TestExcelDateSerial(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 2, 2, 0, time.UTC)
	sheet := Sheet{
		Name:    "S",
		Columns: []Column{{Header: "Plain", Key: "at"}, {Header: "Own", Key: "at", NumFmt: "dd/mm/yyyy"}},
		Rows:    []map[string]any{{"at": at}},
	}
	f := open(t, build(inZone(t.Context(), "UTC"), t, sheet))
	if got, want := raw(t, f, "S", "A5"), "46023.00141203703"; got != want { // from JS: 25569 + Date.UTC(2026,0,1,0,2,2) / 86400000
		t.Errorf("serial %s, want %s", got, want)
	}
	for cell, want := range map[string]string{"A5": FmtDT, "B5": "dd/mm/yyyy"} {
		if got := style(t, f, "S", cell); got.CustomNumFmt == nil || *got.CustomNumFmt != want {
			t.Errorf("%s: number format %v, want %q", cell, got.CustomNumFmt, want)
		}
	}
	// the site zone moves the wall clock: 00:02:02 UTC is 08:02:02 in WITA
	f = open(t, build(inZone(t.Context(), wita), t, sheet))
	if got, want := raw(t, f, "S", "A5"), "46023.334745370375"; got != want { // from JS: 25569 + Date.UTC(2026,0,1,8,2,2) / 86400000
		t.Errorf("WITA serial %s, want %s", got, want)
	}
}

// Floats are written in their shortest round-trip form, as JS prints them, not cut to 15 digits.
func TestExcelFloatsRoundTrip(t *testing.T) {
	tenth, fifth, three := 0.1, 0.2, 3.0 // variables: Go adds and divides constants exactly, which is not what JS does
	vals := []float64{1 / three, tenth + fifth, 1234567.891234567, 5, -2.5, 1e-7, 100}
	want := []string{"0.3333333333333333", "0.30000000000000004", "1234567.891234567", "5", "-2.5", "0.0000001", "100"}
	var rows []map[string]any
	for _, v := range vals {
		rows = append(rows, map[string]any{"k": v})
	}
	f := open(t, build(t.Context(), t, Sheet{Name: "F", Columns: []Column{{Header: "K", Key: "k"}}, Rows: rows}))
	for i, w := range want {
		cell := "A" + strconv.Itoa(5+i)
		got := raw(t, f, "F", cell)
		if got != w {
			t.Errorf("%s = %s, want %s", cell, got, w)
		}
		if back, err := strconv.ParseFloat(got, 64); err != nil || back != vals[i] {
			t.Errorf("%s does not read back as %v: %v %v", cell, vals[i], back, err)
		}
	}
}

func mustFloat(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("%q is not a number: %v", s, err)
	}
	return v
}

func TestExcelSheetNameCut(t *testing.T) {
	long := strings.Repeat("a", 40)
	// 29 letters and one emoji (2 UTF-16 units) fill the 31 units; what follows is cut
	emoji := strings.Repeat("b", 29) + "\U0001F600" + "zzz"
	b := build(t.Context(), t,
		Sheet{Name: long, Columns: []Column{{Header: "H", Key: "h"}}},
		Sheet{Name: emoji, Columns: []Column{{Header: "H", Key: "h"}}},
	)
	f := open(t, b)
	names := f.GetSheetList()
	if len(names) != 2 || names[0] != long[:31] || names[1] != strings.Repeat("b", 29)+"\U0001F600" {
		t.Fatalf("sheet names %q", names)
	}
	// the title row keeps the full name
	if got, want := raw(t, f, names[0], "A1"), "Laporan: "+long; got != want {
		t.Errorf("title %q, want %q", got, want)
	}
}

func TestExcelSheetNameDuplicate(t *testing.T) {
	cols := []Column{{Header: "H", Key: "h"}}
	// the same 31 first units, and a case-only difference (Excel compares names without case)
	for _, names := range [][2]string{{strings.Repeat("a", 40), strings.Repeat("a", 31) + "x"}, {"Ringkasan", "ringkasan"}} {
		if _, err := Build(t.Context(), "T", "P", "S", []Sheet{{Name: names[0], Columns: cols}, {Name: names[1], Columns: cols}}); err == nil {
			t.Errorf("%q and %q built without error", names[0], names[1])
		}
	}
}

const sh = "Produksi" // the sheet of layoutFixture

var longHeader = strings.Repeat("x", 50)

// layoutFixture is one sheet with a note, three columns (default width, explicit width and number format, long
// header) and two rows with a float, an int64, a bool and a nil.
func layoutFixture(t *testing.T) ([]byte, *excelize.File) {
	t.Helper()
	cols := []Column{
		{Header: "Unit", Key: "unit"},
		{Header: "Produksi", Key: "bcm", NumFmt: FmtInt, Width: 17},
		{Header: longHeader, Key: "long"},
	}
	rows := []map[string]any{
		{"unit": "DT-101", "bcm": 1234.5, "long": true},
		{"unit": "DT-102", "bcm": int64(7), "long": nil},
	}
	b := build(t.Context(), t, Sheet{Name: sh, Note: "Catatan sheet", Columns: cols, Rows: rows})
	return b, open(t, b)
}

func TestExcelLayoutTop(t *testing.T) {
	_, f := layoutFixture(t)
	if got := raw(t, f, sh, "A1"); got != "Laporan: Produksi" {
		t.Errorf("A1 = %q", got)
	}
	if got := raw(t, f, sh, "A2"); got != "Site Bukit Arang, periode 5 Nov 2026" {
		t.Errorf("A2 = %q", got)
	}
	if got := raw(t, f, sh, "A3"); got != "Catatan sheet" {
		t.Errorf("A3 = %q", got)
	}
	merged, err := f.GetMergeCells(sh, true)
	if err != nil || len(merged) != 1 || merged[0].GetStartAxis() != "A1" || merged[0].GetEndAxis() != "C1" {
		t.Errorf("merge %v %v", merged, err)
	}
}

func TestExcelLayoutFonts(t *testing.T) {
	_, f := layoutFixture(t)
	if got := style(t, f, sh, "A1").Font; got == nil || !got.Bold || got.Size != 14 {
		t.Errorf("title font %+v", got)
	}
	if got := style(t, f, sh, "A3").Font; got == nil || !got.Italic || !strings.EqualFold(got.Color, "4D544D") {
		t.Errorf("note font %+v", got)
	}
	if got := style(t, f, sh, "A2").Font; got == nil || !strings.EqualFold(got.Color, "4D544D") {
		t.Errorf("period font %+v", got)
	}
}

// Header row: bold, fill, bottom border, centered and wrapped, height 22.
func TestExcelLayoutHeader(t *testing.T) {
	_, f := layoutFixture(t)
	h := style(t, f, sh, "B4")
	if h.Font == nil || !h.Font.Bold || len(h.Fill.Color) == 0 || !strings.EqualFold(h.Fill.Color[0], "E4E7E1") || h.Fill.Pattern != 1 {
		t.Errorf("header font/fill %+v %+v", h.Font, h.Fill)
	}
	if len(h.Border) != 1 || h.Border[0].Type != "bottom" || h.Border[0].Style != 1 || !strings.EqualFold(h.Border[0].Color, "CDD3CB") {
		t.Errorf("header border %+v", h.Border)
	}
	if h.Alignment == nil || h.Alignment.Vertical != "center" || !h.Alignment.WrapText {
		t.Errorf("header alignment %+v", h.Alignment)
	}
}

func TestExcelLayoutHeaderRow(t *testing.T) {
	_, f := layoutFixture(t)
	if got, err := f.GetRowHeight(sh, 4); err != nil || got != 22 {
		t.Errorf("header height %v %v", got, err)
	}
	if got := raw(t, f, sh, "C4"); got != longHeader {
		t.Errorf("C4 = %q", got)
	}
}

// Data from row 5, in column order, with the column number format.
func TestExcelLayoutData(t *testing.T) {
	_, f := layoutFixture(t)
	if got := raw(t, f, sh, "A5"); got != "DT-101" {
		t.Errorf("A5 = %q", got)
	}
	if got := raw(t, f, sh, "B5"); got != "1234.5" {
		t.Errorf("B5 = %q", got)
	}
	if got := raw(t, f, sh, "B6"); got != "7" {
		t.Errorf("B6 = %q", got)
	}
	if got := raw(t, f, sh, "C5"); got != "1" { // a bool is stored as 1
		t.Errorf("C5 = %q", got)
	}
	if got := raw(t, f, sh, "C6"); got != "" {
		t.Errorf("nil value, C6 = %q", got)
	}
	if got := style(t, f, sh, "B5"); got.CustomNumFmt == nil || *got.CustomNumFmt != FmtInt {
		t.Errorf("B5 number format %v", got.CustomNumFmt)
	}
}

// Widths (explicit, default minimum 10, default capped at 40), the frozen header and the autofilter.
func TestExcelLayoutColumns(t *testing.T) {
	b, f := layoutFixture(t)
	for col, want := range map[string]float64{"A": 10, "B": 17, "C": 40} {
		if got, err := f.GetColWidth(sh, col); err != nil || got != want {
			t.Errorf("width %s = %v (%v), want %v", col, got, err, want)
		}
	}
	// frozen below the header, autofilter on the header and the data rows
	p, err := f.GetPanes(sh)
	if err != nil || !p.Freeze || p.YSplit != 4 || p.TopLeftCell != "A5" || p.XSplit != 0 {
		t.Errorf("panes %+v %v", p, err)
	}
	if xml := zipPart(t, b, "xl/worksheets/sheet1.xml"); !strings.Contains(xml, `<autoFilter ref="$A$4:$C$6"`) {
		t.Errorf("no autofilter A4:C6 in %s", xml)
	}
}

func TestExcelNoRowsNoAutoFilter(t *testing.T) {
	b := build(t.Context(), t, Sheet{Name: "Kosong", Columns: []Column{{Header: "A", Key: "a"}}})
	if xml := zipPart(t, b, "xl/worksheets/sheet1.xml"); strings.Contains(xml, "autoFilter") {
		t.Errorf("autofilter without rows: %s", xml)
	}
	f := open(t, b)
	// one column still merges the title over two columns, and there is no note row text
	merged, err := f.GetMergeCells("Kosong", true)
	if err != nil || len(merged) != 1 || merged[0].GetEndAxis() != "B1" {
		t.Errorf("merge %v %v", merged, err)
	}
	if got := raw(t, f, "Kosong", "A3"); got != "" {
		t.Errorf("A3 = %q", got)
	}
}

func TestExcelDefaultWidth(t *testing.T) {
	cases := []struct {
		header string
		want   float64
	}{
		{"Id", 10},
		{"Produksi", 10},
		{"Produksi total", 16},
		{strings.Repeat("x", 38), 40},
		{strings.Repeat("x", 80), 40},
		{strings.Repeat("\U0001F600", 6), 14}, // 12 UTF-16 units + 2
	}
	for _, c := range cases {
		f := open(t, build(t.Context(), t, Sheet{Name: "W", Columns: []Column{{Header: c.header, Key: "k"}}}))
		if got, err := f.GetColWidth("W", "A"); err != nil || got != c.want {
			t.Errorf("header %q: width %v (%v), want %v", c.header, got, err, c.want)
		}
	}
}

func TestExcelPlanColours(t *testing.T) {
	cols := []Column{
		{Header: "Aktual", Key: "actual", PlanKey: "plan", NumFmt: FmtInt},
		{Header: "Plan", Key: "plan"},
		{Header: "Tanpa plan", Key: "other"},
	}
	rows := []map[string]any{
		{"actual": 10.0, "plan": 5.0, "other": 10.0},           // above: green
		{"actual": 5.0, "plan": 5.0, "other": 10.0},            // equal: green
		{"actual": int64(3), "plan": int64(5), "other": 1.0},   // below: red
		{"actual": 3.0, "plan": 0.0, "other": 1.0},             // plan 0: not compared
		{"actual": 3.0, "plan": -2.0, "other": 1.0},            // negative plan: not compared
		{"actual": "10", "plan": 5.0, "other": 1.0},            // a string is not a number
		{"actual": 3.0, "plan": nil, "other": 1.0},             // no plan
		{"actual": 3.0, "plan": math.NaN(), "other": 1.0},      // NaN plan: not compared
		{"actual": math.NaN(), "plan": 5.0, "other": 1.0},      // NaN is a number below any plan
		{"actual": nil, "plan": 5.0, "other": 1.0},             // no value
		{"actual": 3.0, "plan": "5", "other": 1.0},             // a string plan
		{"actual": float64(7), "plan": int64(5), "other": 2.0}, // mixed number types
	}
	f := open(t, build(t.Context(), t, Sheet{Name: "Plan", Columns: cols, Rows: rows}))
	const green, red, none = "0CA30C", "D03B3B", ""
	want := []string{green, green, red, none, none, none, none, none, red, none, none, green}
	for i, w := range want {
		cell := "A" + strconv.Itoa(5+i)
		s := style(t, f, "Plan", cell)
		got := ""
		if s.Font != nil && s.Font.Bold {
			got = strings.TrimPrefix(strings.ToUpper(s.Font.Color), "FF")
		}
		if got != w {
			t.Errorf("row %d (%s): colour %q, want %q", i+1, cell, got, w)
		}
		if w != none && (s.CustomNumFmt == nil || *s.CustomNumFmt != FmtInt) {
			t.Errorf("row %d: the number format is lost with the colour: %v", i+1, s.CustomNumFmt)
		}
	}
	// only the column with a PlanKey is coloured
	if s := style(t, f, "Plan", "C5"); s.Font != nil && s.Font.Bold {
		t.Errorf("column without PlanKey is bold: %+v", s.Font)
	}
}

func TestExcelEnglishTranslatesData(t *testing.T) {
	const data = "Ban pecah / bocor"
	const en = "Tire burst / leak"
	if got := i18n.TranslateData(data); got != en {
		t.Fatalf("dictionary: %q", got)
	}
	sheet := Sheet{
		Name: "Kategori", Note: data,
		Columns: []Column{{Header: data, Key: "k"}},
		Rows:    []map[string]any{{"k": data}},
	}
	// English: the data value is translated, the header, note, title and period line are not (the old code did not)
	f := open(t, build(i18n.WithLocale(t.Context(), i18n.LocaleEN), t, sheet))
	if got := raw(t, f, "Kategori", "A5"); got != en {
		t.Errorf("en value %q, want %q", got, en)
	}
	if got := raw(t, f, "Kategori", "A4"); got != data {
		t.Errorf("en header %q, want it untouched", got)
	}
	if got := raw(t, f, "Kategori", "A3"); got != data {
		t.Errorf("en note %q, want it untouched", got)
	}
	// the period line itself is tr()'d
	if got := raw(t, f, "Kategori", "A2"); got != "Site Bukit Arang, period 5 Nov 2026" {
		t.Errorf("en period line %q", got)
	}
	// Indonesian keeps the text
	f = open(t, build(t.Context(), t, sheet))
	if got := raw(t, f, "Kategori", "A5"); got != data {
		t.Errorf("id value %q", got)
	}
}

func TestExcelStringStaysText(t *testing.T) {
	// a string that looks like a formula or a number is still text (ExcelJS did the same)
	vals := []string{"=1+1", "007", "-5", "true"}
	var rows []map[string]any
	for _, v := range vals {
		rows = append(rows, map[string]any{"k": v})
	}
	f := open(t, build(t.Context(), t, Sheet{Name: "S", Columns: []Column{{Header: "K", Key: "k"}}, Rows: rows}))
	for i, v := range vals {
		cell := "A" + strconv.Itoa(5+i)
		if got := raw(t, f, "S", cell); got != v {
			t.Errorf("%s = %q, want %q", cell, got, v)
		}
		if formula, err := f.GetCellFormula("S", cell); err != nil || formula != "" {
			t.Errorf("%s has formula %q (%v)", cell, formula, err)
		}
	}
}

func TestExcelErrors(t *testing.T) {
	cols := []Column{{Header: "K", Key: "k"}}
	if _, err := Build(t.Context(), "T", "P", "S", nil); err == nil {
		t.Error("no sheets built")
	}
	if _, err := Build(t.Context(), "T", "P", "S", []Sheet{{Name: "S", Columns: cols, Rows: []map[string]any{{"k": 5}}}}); err == nil {
		t.Error("an int value built (only int64 and float64 are numbers)")
	}
	if _, err := Build(t.Context(), "T", "P", "S", []Sheet{{Name: "bad:name", Columns: cols}}); err == nil {
		t.Error("an invalid sheet name built")
	}
}

func TestAttachment(t *testing.T) {
	if got, want := Attachment("log-aktivitas-2026-12-06.xlsx"), `attachment; filename="log-aktivitas-2026-12-06.xlsx"`; got != want {
		t.Errorf("got %s", got)
	}
	if ContentType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("content type %s", ContentType)
	}
}

// The author is the name of the active brand, in the exports and in the plain template.
func TestDocProps(t *testing.T) {
	for id, want := range map[string]string{"": "Beyond The Pit", "enigma": "Enigma"} {
		ctx := sitestate.WithState(t.Context(), sitestate.State{Brand: id})
		plain, err := Plain(ctx, []PlainSheet{{Name: "S"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range [][]byte{build(ctx, t, Sheet{Name: "S", Columns: []Column{{Header: "K", Key: "k"}}}), plain} {
			p, err := open(t, file).GetDocProps()
			if err != nil || p.Creator != want || p.LastModifiedBy != want {
				t.Errorf("brand %q: props %+v %v", id, p, err)
			}
		}
	}
}
