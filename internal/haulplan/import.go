package haulplan

// The Excel of the client (old haul-plan-import.ts): one row per month with the columns "Month", "Plan Prod", ... Of the
// actuals only "Actual Prod" is read; quarter and total rows are skipped. No database here.

import (
	"context"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// The figures of a plan, in the order of the old KEYS.
const (
	productionTon = iota
	reportedTon
	distanceM
	fuelL
	fuelRatio
	ewhH
	paUnits
	uaUnits
	rainH
	fogH
	slipperyH
	numFigures
)

// figures are the numbers of one plan, nil for an empty one.
type figures [numFigures]*float64

// Plan is the plan of one month of one haul group (old HaulPlan).
type Plan struct {
	Group, Month string
	Figures      figures
}

// columns are the header, the JSON name and the decimals of each figure.
var columns = [numFigures]struct {
	header, key string
	decimals    int
}{
	productionTon: {"Plan Prod", "productionTon", 2},
	reportedTon:   {"Actual Prod", "reportedTon", 2},
	distanceM:     {"Plan Distance", "distanceM", 1},
	fuelL:         {"Plan Fuel Consumption", "fuelL", 2},
	fuelRatio:     {"Plan FR", "fuelRatio", 6},
	ewhH:          {"Plan EWH", "ewhH", 2},
	paUnits:       {"Plan PA", "paUnits", 2},
	uaUnits:       {"Plan UA", "uaUnits", 2},
	rainH:         {"Plan Rain", "rainH", 2},
	fogH:          {"Plan Fog", "fogH", 2},
	slipperyH:     {"Plan Slippery", "slipperyH", 2},
}

const (
	maxRows = 200
	// frTolerance is how far a fuel ratio may be from the other months before it gets a warning.
	frTolerance = 0.25

	excelEpochDays  = 25569 // the Excel serial of 1970-01-01
	date1904Days    = 1462
	msPerDay        = 86_400_000
	maxJSTimeMs     = 8.64e15
	fmtDateFrom     = 14 // built-in number formats 14 to 22 and 45 to 47 are dates and times
	fmtDateTo       = 22
	fmtTimeFrom     = 45
	fmtTimeTo       = 47
	centuryPrefix   = "20"
	shortYearDigits = 2
	lastYear        = 9999
)

var (
	months = map[string]string{
		"jan": "01", "feb": "02", "mar": "03", "apr": "04", "may": "05", "mei": "05", "jun": "06", "jul": "07", "aug": "08",
		"agu": "08", "ags": "08", "sep": "09", "oct": "10", "okt": "10", "nov": "11", "dec": "12", "des": "12",
	}
	isoMonthRe = regexp.MustCompile(monthPattern)
	// textMonthRe is /^([a-z]{3,9})[\s\-']*(\d{2}|\d{4})$/i with the white space of JS.
	textMonthRe = regexp.MustCompile(`^([a-zA-Z]{3,9})[\s\x0b\x{feff}\p{Z}\-']*(\d{2}|\d{4})$`)
	totalRe     = regexp.MustCompile(`(?i)^(q[1-4]|ytd|total|semester|s[12])\b`)
	numberRe    = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
	quotedRe    = regexp.MustCompile(`\[[^\]]*\]|"[^"]*"`)
)

type cellKind int

const (
	cellEmpty cellKind = iota
	cellText
	cellNumber
	cellDate
	cellOther // an error, a boolean, or a formula without a usable result
)

// cell is a sheet cell as ExcelJS reads it: a formula gives its stored result.
type cell struct {
	kind  cellKind
	label string // cell.text
	num   float64
	date  time.Time // zero for a date out of range
}

// rawRow is one month row: the cells of the figures whose column exists.
type rawRow struct {
	n     int
	label string
	month string // "" when the month is not recognised
	cells [numFigures]cell
}

func norm(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), jsstr.IsSpace), " ")
}

// parseMonth is `Jan-26`, `Des 2026`, `2026-01` or a date cell as YYYY-MM, "" when it is not a month.
func parseMonth(c cell) string {
	if c.kind == cellDate {
		// "Jan-27" typed in Excel becomes 27 January of the running year, silently the wrong year; "Jan-26" in 2026 is fine
		if day := c.date.Format("02"); !c.date.IsZero() && c.date.Year() >= 0 && c.date.Year() <= lastYear &&
			(day == "01" || day == c.date.Format("06")) {
			return c.date.Format("2006-01")
		}
		return ""
	}
	if c.kind != cellText {
		return ""
	}
	s := jsstr.Trim(c.label)
	if isoMonthRe.MatchString(s) {
		return s
	}
	m := textMonthRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	month, ok := months[strings.ToLower(m[1][:3])]
	if !ok {
		return ""
	}
	year := m[2]
	if len(year) == shortYearDigits {
		year = centuryPrefix + year
	}
	return year + "-" + month
}

// sheetReader reads cells of the first worksheet.
type sheetReader struct {
	f        *excelize.File
	sheet    string
	date1904 bool
	isDate   map[int]bool // per style id
	merged   []mergedRange
}

// mergedRange is a merged block; every cell in it has the value of its first cell, as in ExcelJS.
type mergedRange struct{ col, row, lastCol, lastRow int }

func mergedRanges(f *excelize.File, sheet string) []mergedRange {
	cells, err := f.GetMergeCells(sheet, true)
	if err != nil {
		return nil
	}
	out := make([]mergedRange, 0, len(cells))
	for _, m := range cells {
		var r mergedRange
		var e1, e2 error
		r.col, r.row, e1 = excelize.CellNameToCoordinates(m.GetStartAxis())
		r.lastCol, r.lastRow, e2 = excelize.CellNameToCoordinates(m.GetEndAxis())
		if e1 == nil && e2 == nil {
			out = append(out, r)
		}
	}
	return out
}

// dateStyle is isDateFmt of the number format of a style.
func (r *sheetReader) dateStyle(name string) bool {
	id, err := r.f.GetCellStyle(r.sheet, name)
	if err != nil || id == 0 {
		return false
	}
	if d, ok := r.isDate[id]; ok {
		return d
	}
	d := false
	if st, err := r.f.GetStyle(id); err == nil {
		d = (st.NumFmt >= fmtDateFrom && st.NumFmt <= fmtDateTo) || (st.NumFmt >= fmtTimeFrom && st.NumFmt <= fmtTimeTo) ||
			(st.CustomNumFmt != nil && strings.ContainsAny(quotedRe.ReplaceAllString(*st.CustomNumFmt, ""), "ymdhMsb"))
	}
	r.isDate[id] = d
	return d
}

func dateCell(serial float64, date1904 bool) cell {
	days := serial - excelEpochDays
	if date1904 {
		days += date1904Days
	}
	ms := jsmath.Round(float64(days * msPerDay))
	if math.IsNaN(ms) || math.Abs(ms) > maxJSTimeMs {
		return cell{kind: cellDate, label: "Invalid Date"}
	}
	t := time.UnixMilli(int64(ms)).UTC()
	return cell{kind: cellDate, date: t, label: t.Format("Mon Jan 02 2006 15:04:05 GMT+0000 (Coordinated Universal Time)")}
}

func jsNumber(x float64) string {
	b, _ := json.Marshal(x) // the ES number-to-string form; finite here
	return string(b)
}

// cell reads one cell whose raw value is v (row and col from 1).
// shortcut: rich text or a link reads as its plain text; ExcelJS refuses them in number and month columns. Port that if a
// client file needs the refusal.
func (r *sheetReader) cell(col, row int, v string) cell {
	name, _ := excelize.CoordinatesToCellName(col, row) // both are positive
	formula, _ := r.f.GetCellFormula(r.sheet, name)
	if v == "" {
		if formula != "" {
			return cell{kind: cellOther}
		}
		return cell{}
	}
	switch typ, _ := r.f.GetCellType(r.sheet, name); typ {
	case excelize.CellTypeError:
		return cell{kind: cellOther, label: v}
	case excelize.CellTypeBool:
		if formula != "" && v == "0" {
			return cell{kind: cellOther}
		}
		return cell{kind: cellOther, label: strconv.FormatBool(v == "1")}
	case excelize.CellTypeUnset, excelize.CellTypeNumber:
		x, err := strconv.ParseFloat(v, 64)
		switch {
		case err != nil || math.IsNaN(x) || math.IsInf(x, 0):
			return cell{kind: cellOther, label: v}
		case r.dateStyle(name):
			return dateCell(x, r.date1904)
		case x == 0 && formula != "":
			return cell{kind: cellOther} // ExcelJS drops a formula result of 0, so the old import refused it
		}
		return cell{kind: cellNumber, num: x, label: jsNumber(x)}
	}
	return cell{kind: cellText, label: v}
}

// at reads a cell of the grid; a cell inside a merged block reads as the first cell of the block.
func (r *sheetReader) at(grid [][]string, col, row int) cell {
	for _, m := range r.merged {
		if col >= m.col && col <= m.lastCol && row >= m.row && row <= m.lastRow {
			col, row = m.col, m.row
			break
		}
	}
	if col < 1 || row > len(grid) || col > len(grid[row-1]) {
		return cell{}
	}
	return r.cell(col, row, grid[row-1][col-1])
}

// width is the last column of a row, merged blocks included.
func (r *sheetReader) width(grid [][]string, row int) int {
	w := len(grid[row-1])
	for _, m := range r.merged {
		if row >= m.row && row <= m.lastRow {
			w = max(w, m.lastCol)
		}
	}
	return w
}

// header finds the month column and the figure columns of a row. Columns seen in a row above the header row stay.
func (r *sheetReader) header(grid [][]string, row int, cols *[numFigures]int) (monthCol int) {
	for col := 1; col <= r.width(grid, row); col++ {
		h := norm(r.at(grid, col, row).label)
		if h == "" {
			continue
		}
		if h == "month" || h == "bulan" {
			monthCol = col
		}
		for k, c := range columns {
			if norm(c.header) == h {
				cols[k] = col
			}
		}
	}
	return monthCol
}

// openSheet is the reader and the raw rows of the first worksheet.
func openSheet(ctx context.Context, f *excelize.File) (r sheetReader, grid [][]string, problem string) {
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return r, nil, i18n.Tr(ctx, "File Excel kosong. Pilih file lain.")
	}
	grid, err := f.GetRows(sheets[0], excelize.Options{RawCellValue: true})
	if err != nil {
		return r, nil, i18n.Tr(ctx, msgNotExcel)
	}
	r = sheetReader{f: f, sheet: sheets[0], isDate: map[int]bool{}, merged: mergedRanges(f, sheets[0])}
	if p, err := f.GetWorkbookProps(); err == nil && p.Date1904 != nil {
		r.date1904 = *p.Date1904
	}
	return r, grid, ""
}

const msgNotExcel = "File bukan Excel (.xlsx) yang valid. Simpan ulang sebagai .xlsx lalu coba lagi."

// readSheet is readPlanSheet: the month rows of the first worksheet and the labels of the skipped total rows. problem is
// the message of a file that cannot be used.
func readSheet(ctx context.Context, file []byte) (rows []rawRow, skipped []string, problem string) {
	f, err := xlsx.Open(file)
	if err != nil {
		return nil, nil, i18n.Tr(ctx, msgNotExcel)
	}
	defer func() { _ = f.Close() }()
	r, grid, problem := openSheet(ctx, f)
	if problem != "" {
		return nil, nil, problem
	}
	skipped = []string{}
	monthCol := 0
	var cols [numFigures]int
	for i := range grid {
		if monthCol == 0 {
			monthCol = r.header(grid, i+1, &cols)
			continue
		}
		m := r.at(grid, monthCol, i+1)
		label := jsstr.Trim(m.label)
		if label == "" {
			continue
		}
		if totalRe.MatchString(label) {
			skipped = append(skipped, label)
			continue
		}
		if len(rows) > maxRows { // the file is refused below; do not read the rest of a hostile sheet cell by cell
			break
		}
		row := rawRow{n: i + 1, label: label, month: parseMonth(m)}
		for k, c := range cols {
			row.cells[k] = r.at(grid, c, i+1)
		}
		rows = append(rows, row)
	}
	switch {
	case monthCol == 0 || cols[productionTon] == 0:
		problem = i18n.Tr(ctx, "Kolom Month dan Plan Prod tidak ditemukan. Pakai file plan dengan judul kolom itu.")
	case len(rows) == 0:
		problem = i18n.Tr(ctx, "Belum ada baris bulan di file ini.")
	case len(rows) > maxRows:
		problem = i18n.Tr(ctx, "Maksimal {0} baris per file.", maxRows)
	}
	return rows, skipped, problem
}

// number is toNumber: nil for an empty cell, ok false for a cell that is not a number. Text only counts in the plain form
// 1234.5, so 1.234 is never read wrong.
func (c cell) number() (x *float64, ok bool) {
	switch c.kind {
	case cellEmpty:
		return nil, true
	case cellNumber:
		return &c.num, true
	case cellText:
		s := jsstr.Trim(c.label)
		if s == "" {
			return nil, true
		}
		if v, err := strconv.ParseFloat(s, 64); err == nil && numberRe.MatchString(s) {
			return &v, true
		}
	}
	return nil, false
}

func round(x float64, decimals int) float64 {
	p := math.Pow10(decimals)
	return jsmath.Round(float64(x*p)) / p
}

// same reports whether next changes nothing: an empty actual in the file keeps the stored one.
func (p Plan) same(next Plan) bool {
	for k, v := range next.Figures {
		old := p.Figures[k]
		if k == reportedTon && v == nil {
			continue
		}
		if (old == nil) != (v == nil) || (v != nil && *old != *v) {
			return false
		}
	}
	return true
}

// Row statuses of a preview.
const (
	statusNew     = "new"
	statusReplace = "replace"
	statusSame    = "same"
	statusError   = "error"
)

// PreviewRow is one checked row; Plan is nil when the row has errors.
type PreviewRow struct {
	N                int
	Label            string
	Plan             *Plan
	Status           string
	Errors, Warnings []string
}

// readFigures turns the cells into figures, with one message per wrong cell.
func readFigures(ctx context.Context, r rawRow) (v figures, errs, warnings []string) {
	for k, c := range columns {
		x, ok := r.cells[k].number()
		negative := x != nil && *x < 0
		switch {
		case k == reportedTon && (!ok || negative):
			// the actual is only a note of the client ("-" or a broken formula in the running month): the plan still counts
			warnings = append(warnings, i18n.Tr(ctx, "Kolom {0} bukan angka yang benar, dianggap kosong.", c.header))
			continue
		case !ok:
			errs = append(errs, i18n.Tr(ctx, "Kolom {0} bukan angka.", c.header))
		case negative:
			errs = append(errs, i18n.Tr(ctx, "Kolom {0} tidak boleh minus.", c.header))
		}
		if x != nil {
			y := round(*x, c.decimals)
			v[k] = &y
		}
	}
	return v, errs, warnings
}

// checkRows is checkPlanRows: every row checked and compared with the stored plans.
func checkRows(ctx context.Context, group string, rows []rawRow, stored []Plan) []PreviewRow {
	seen := map[string]int{}
	out := make([]PreviewRow, 0, len(rows))
	for _, r := range rows {
		errs := []string{}
		first, dup := seen[r.month]
		switch {
		case r.month == "":
			errs = append(errs, i18n.Tr(ctx, "Bulan {0} tidak dikenal. Tulis sebagai teks seperti Jan-26.", r.label))
		case dup:
			errs = append(errs, i18n.Tr(ctx, "Bulan ini sudah ada di baris {0}. Sisakan satu.", first))
		default:
			seen[r.month] = r.n
		}
		v, bad, warnings := readFigures(ctx, r)
		errs = append(errs, bad...)
		if v[productionTon] == nil && len(errs) == 0 {
			errs = append(errs, i18n.Tr(ctx, "Kolom {0} kosong.", columns[productionTon].header))
		}
		row := PreviewRow{N: r.n, Label: r.label, Status: statusError, Errors: errs, Warnings: []string{}}
		if len(errs) == 0 {
			p := Plan{Group: group, Month: r.month, Figures: v}
			row.Plan, row.Status = &p, statusNew
			row.Warnings = append(row.Warnings, warnings...)
			if i := slices.IndexFunc(stored, func(s Plan) bool { return s.Group == group && s.Month == p.Month }); i >= 0 {
				row.Status = statusReplace
				if stored[i].same(p) {
					row.Status = statusSame
				}
			}
		}
		out = append(out, row)
	}
	warnFuelRatio(ctx, out)
	return out
}

// warnFuelRatio marks a fuel ratio far from the other months: usually pasted from the file of the other group.
func warnFuelRatio(ctx context.Context, rows []PreviewRow) {
	ratioOf := func(r PreviewRow) float64 {
		if r.Plan == nil || r.Plan.Figures[fuelRatio] == nil {
			return 0
		}
		return *r.Plan.Figures[fuelRatio]
	}
	var all []float64
	for _, r := range rows {
		if x := ratioOf(r); x != 0 {
			all = append(all, x)
		}
	}
	if len(all) == 0 {
		return
	}
	slices.Sort(all)
	typical, l := all[len(all)/2], i18n.LocaleFrom(ctx)
	const decimals = 3
	for i := range rows {
		if x := ratioOf(rows[i]); x != 0 && math.Abs(x-typical)/typical > frTolerance {
			rows[i].Warnings = append(rows[i].Warnings, i18n.Tr(ctx, "Plan FR {0}, bulan lain sekitar {1}. Cek lagi file klien.",
				format.Number(l, x, decimals), format.Number(l, typical, decimals)))
		}
	}
}
