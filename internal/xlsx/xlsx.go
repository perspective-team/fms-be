// Package xlsx writes the Excel exports: one tidy workbook with a title, the period, a bold header row, formatted
// numbers and sized columns. It ports A:server/modules/reports/excel.ts (ExcelJS) onto excelize; every export of
// the api goes through Build.
package xlsx

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/brand"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// ContentType is the Content-Type of every export.
const ContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// Attachment is the Content-Disposition value of a download.
func Attachment(name string) string { return `attachment; filename="` + name + `"` }

// Number formats (old FMT).
const (
	FmtInt  = "#,##0"
	FmtDec1 = "#,##0.0"
	FmtDec2 = "#,##0.00"
	FmtDec3 = "#,##0.000"
	FmtPct  = "0.0%"
	FmtDT   = "dd mmm yyyy hh:mm"
)

// Column is one column. Width 0 is the old default, min(40, max(10, header length + 2)). PlanKey names another column
// of the same row: a number at or above that value is green, below it red (only when both are numbers and the plan is
// above 0).
type Column struct {
	Header, Key string
	Width       float64
	NumFmt      string
	PlanKey     string
}

// Sheet is one worksheet. Row values are string, float64, int64, bool, time.Time or nil; any other type is an error.
// A time is written as the wall clock of the site zone (WallClock).
type Sheet struct {
	Name, Note string
	Columns    []Column
	Rows       []map[string]any
}

// Layout and colours of the old excel.ts.
const (
	maxSheetName    = 31 // Excel limit, in UTF-16 units
	rowTitle        = 1
	rowPeriod       = 2
	rowNote         = 3
	headerRow       = 4 // data starts below the header
	titleSize       = 14
	baseFontSize    = 11
	baseFont        = "Calibri"
	headerHeight    = 22
	minTitleCols    = 2
	minWidth        = 10
	maxWidth        = 40
	widthPad        = 2
	unixEpochSerial = 25569 // the Excel date serial of 1970-01-01
	msPerDay        = 86_400_000
	colorMuted      = "4D544D"
	colorHeaderBg   = "E4E7E1"
	colorHeaderBdr  = "CDD3CB"
	colorMeets      = "0CA30C" // --st-operating
	colorBelow      = "D03B3B" // --st-breakdown
	borderThin      = 1
	fillSolid       = 1
	alignMiddle     = "center"
	panesBelow      = "bottomLeft"
)

// plan is how a value compares to its plan column.
type plan int

const (
	planNone plan = iota
	planMeets
	planBelow
)

// WallClock is the old wallClock: ExcelJS stores a Date as a UTC clock, so the instant is shifted to the wall clock of
// tz (the site zone), which makes the cell show the same time as the screen. Seconds are kept, milliseconds dropped.
func WallClock(t time.Time, tz *time.Location) time.Time {
	l := t.In(tz)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), 0, time.UTC)
}

// number is JS `typeof v === 'number'`.
func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int64:
		return float64(x), true
	}
	return 0, false
}

// meetsPlan is the old meetsPlan: meets, below, or none when the pair is not compared.
func meetsPlan(r map[string]any, c Column) plan {
	v, ok := number(r[c.Key])
	if !ok || c.PlanKey == "" {
		return planNone
	}
	p, ok := number(r[c.PlanKey])
	if !ok || math.IsNaN(p) || p <= 0 {
		return planNone
	}
	if v >= p {
		return planMeets
	}
	return planBelow
}

type styleKey struct {
	numFmt string
	plan   plan
}

// styles creates each data style once per workbook.
type styles struct {
	f     *excelize.File
	cache map[styleKey]int
}

// data is the style of a data cell: its column number format and the plan colour. 0 means the default style.
func (s *styles) data(numFmt string, p plan) (int, error) {
	if numFmt == "" && p == planNone {
		return 0, nil
	}
	k := styleKey{numFmt, p}
	if id, ok := s.cache[k]; ok {
		return id, nil
	}
	st := &excelize.Style{}
	if numFmt != "" {
		st.CustomNumFmt = &numFmt
	}
	if p != planNone {
		color := colorMeets
		if p == planBelow {
			color = colorBelow
		}
		st.Font = font(true, false, baseFontSize, color)
	}
	id, err := s.f.NewStyle(st)
	if err != nil {
		return 0, err
	}
	s.cache[k] = id
	return id, nil
}

func font(bold, italic bool, size float64, color string) *excelize.Font {
	return &excelize.Font{Bold: bold, Italic: italic, Size: size, Color: color, Family: baseFont}
}

// setCreator writes the product name of the active brand as the author of the workbook.
func setCreator(ctx context.Context, f *excelize.File) error {
	b, err := brand.Active(ctx)
	if err != nil {
		return err
	}
	return f.SetDocProps(&excelize.DocProperties{Creator: b.Name, LastModifiedBy: b.Name})
}

// Build writes the workbook of the sheets: row 1 the title "<title>: <sheet>", row 2 "<site>, periode <period>", row 3
// the note, row 4 the header, data from row 5. In English, text values go through the data dictionary (translateData).
func Build(ctx context.Context, title, periodLabel, siteName string, sheets []Sheet) ([]byte, error) {
	if len(sheets) == 0 {
		return nil, errors.New("xlsx: no sheets")
	}
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	if err := setCreator(ctx, f); err != nil {
		return nil, err
	}
	b := &builder{
		f: f, st: &styles{f: f, cache: map[styleKey]int{}}, loc: sitestate.DisplayLocation(ctx, nil),
		title: title, subtitle: i18n.Tr(ctx, "{0}, periode {1}", siteName, periodLabel),
	}
	seen := map[string]bool{}
	for i, s := range sheets {
		name := jsstr.Slice(s.Name, maxSheetName)
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fmt.Errorf("xlsx: worksheet name %q already exists", name) // ExcelJS threw too
		}
		seen[key] = true
		if i == 0 {
			if err := f.SetSheetName(f.GetSheetName(0), name); err != nil {
				return nil, err
			}
		} else if _, err := f.NewSheet(name); err != nil {
			return nil, err
		}
		if err := b.sheet(ctx, name, s); err != nil {
			return nil, fmt.Errorf("xlsx: sheet %q: %w", name, err)
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type builder struct {
	f               *excelize.File
	st              *styles
	loc             *time.Location
	title, subtitle string
}

// cellName is the A1 name of a 1-based column and row.
func cellName(col, row int) string {
	c, _ := excelize.CoordinatesToCellName(col, row) // both are positive here
	return c
}

func (b *builder) sheet(ctx context.Context, name string, s Sheet) error {
	if err := b.top(name, s); err != nil {
		return err
	}
	if err := b.header(name, s.Columns); err != nil {
		return err
	}
	for ri, r := range s.Rows {
		for ci, c := range s.Columns {
			numFmt := c.NumFmt
			if _, isTime := r[c.Key].(time.Time); isTime && numFmt == "" {
				numFmt = FmtDT // the date style that ExcelJS gave a Date, so the serial is not shown as a number
			}
			style, err := b.st.data(numFmt, meetsPlan(r, c))
			if err != nil {
				return err
			}
			if err := b.value(ctx, name, cellName(ci+1, headerRow+1+ri), r[c.Key], style); err != nil {
				return err
			}
		}
	}
	return b.finish(name, s)
}

// top is rows 1 to 3: the merged title, the site and period, the note.
func (b *builder) top(name string, s Sheet) error {
	last := max(minTitleCols, len(s.Columns))
	if err := b.f.MergeCell(name, cellName(1, rowTitle), cellName(last, rowTitle)); err != nil {
		return err
	}
	if err := b.text(name, cellName(1, rowTitle), b.title+": "+s.Name, font(true, false, titleSize, "")); err != nil {
		return err
	}
	if err := b.text(name, cellName(1, rowPeriod), b.subtitle, font(false, false, baseFontSize, colorMuted)); err != nil {
		return err
	}
	if s.Note == "" {
		return nil
	}
	return b.text(name, cellName(1, rowNote), s.Note, font(false, true, baseFontSize, colorMuted))
}

// header is row 4.
func (b *builder) header(name string, cols []Column) error {
	f := b.f
	header, err := f.NewStyle(&excelize.Style{
		Font:      font(true, false, baseFontSize, ""),
		Fill:      excelize.Fill{Type: "pattern", Pattern: fillSolid, Color: []string{colorHeaderBg}},
		Border:    []excelize.Border{{Type: "bottom", Style: borderThin, Color: colorHeaderBdr}},
		Alignment: &excelize.Alignment{Vertical: alignMiddle, WrapText: true},
	})
	if err != nil {
		return err
	}
	for i, c := range cols {
		cell := cellName(i+1, headerRow)
		if err := f.SetCellStr(name, cell, c.Header); err != nil {
			return err
		}
		if err := f.SetCellStyle(name, cell, cell, header); err != nil {
			return err
		}
	}
	return f.SetRowHeight(name, headerRow, headerHeight)
}

// finish sets the column widths, the autofilter over header and data, and the frozen header.
func (b *builder) finish(name string, s Sheet) error {
	f := b.f
	for i, c := range s.Columns {
		w := c.Width
		if w == 0 {
			w = float64(min(maxWidth, max(minWidth, len(utf16.Encode([]rune(c.Header)))+widthPad)))
		}
		col, _ := excelize.ColumnNumberToName(i + 1)
		if err := f.SetColWidth(name, col, col, w); err != nil {
			return err
		}
	}
	if len(s.Rows) > 0 && len(s.Columns) > 0 {
		if err := f.AutoFilter(name, cellName(1, headerRow)+":"+cellName(len(s.Columns), headerRow+len(s.Rows)), nil); err != nil {
			return err
		}
	}
	first := cellName(1, headerRow+1)
	return f.SetPanes(name, &excelize.Panes{
		Freeze: true, YSplit: headerRow, TopLeftCell: first, ActivePane: panesBelow,
		Selection: []excelize.Selection{{SQRef: first, ActiveCell: first, Pane: panesBelow}},
	})
}

// text writes a fixed line (title, period, note) with its own font; the old code never translated these.
func (b *builder) text(sheet, cell, s string, fnt *excelize.Font) error {
	id, err := b.f.NewStyle(&excelize.Style{Font: fnt})
	if err != nil {
		return err
	}
	if err := b.f.SetCellStr(sheet, cell, s); err != nil {
		return err
	}
	return b.f.SetCellStyle(sheet, cell, cell, id)
}

// setFloat writes x in its shortest round-trip form, like the JS number-to-string ExcelJS used. excelize with precision
// -1 would cut the value to 15 significant digits, so the exact number of decimals is passed instead.
func (b *builder) setFloat(sheet, cell string, x float64) error {
	prec := 0
	s := strconv.FormatFloat(x, 'f', -1, 64) //nolint:mnd // 64 bit float, -1 shortest form
	if i := strings.IndexByte(s, '.'); i >= 0 {
		prec = len(s) - i - 1
	}
	return b.f.SetCellFloat(sheet, cell, x, prec, 64) //nolint:mnd // 64 bit float
}

// value writes one data value, then its style. A time is the ExcelJS date serial of its wall clock in the site zone
// (days since 1900 as ExcelJS computes them: 25569 + ms / 86 400 000); its style, the column format or FmtDT, is set by
// sheet. In English a string goes through the data dictionary.
func (b *builder) value(ctx context.Context, sheet, cell string, v any, style int) error {
	var err error
	switch x := v.(type) {
	case nil:
	case string:
		err = b.f.SetCellStr(sheet, cell, i18n.TrData(ctx, x))
	case float64:
		err = b.setFloat(sheet, cell, x)
	case int64:
		err = b.f.SetCellInt(sheet, cell, x)
	case bool:
		err = b.f.SetCellBool(sheet, cell, x)
	case time.Time:
		err = b.setFloat(sheet, cell, unixEpochSerial+float64(WallClock(x, b.loc).UnixMilli())/msPerDay)
	default:
		err = fmt.Errorf("unsupported value type %T in %s", v, cell)
	}
	if err != nil || style == 0 {
		return err
	}
	return b.f.SetCellStyle(sheet, cell, cell, style)
}
