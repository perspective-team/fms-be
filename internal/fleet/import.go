package fleet

// Fleet import from Excel (F-4, M:fleets/fleet-import.ts): the template, reading the sheet, and turning the cells into
// fleet drafts. The business rules (front in use, trucks that fit, routes) stay in CheckImport (bulk.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

const (
	// importMaxRows is IMPORT_MAX_ROWS: the most fleets in one file.
	importMaxRows = 50
	// importSheet is SHEET_NAME.
	importSheet = "Fleet"
	helpSheet   = "Petunjuk"
	// minHeaderHits is how many column headers a row needs to be the header row.
	minHeaderHits = 3
)

// importColumns are the columns of the Fleet sheet (IMPORT_COLUMNS, template order). The headers stay Indonesian in
// every display language.
var importColumns = [...]struct {
	header string
	width  float64
}{
	{"Nama fleet", 24}, {"Front loading", 24}, {"Material", 12}, {"Dumping point", 24}, {"Truk", 40}, {"Aktif", 8},
}

const (
	colDump = 3
	// oldDumpHeader is the header of Dumping point in templates downloaded before 27 Dec 2026.
	oldDumpHeader = "titik buang"
	// colActive is the index of Aktif, the only optional column.
	colActive = 5
)

// rawRow is RawRow: the trimmed text of the six cells of one sheet row, N its Excel row number.
type rawRow struct {
	N                                           int
	Name, Front, Material, Dump, Trucks, Active string
}

func (r *rawRow) cells() [len(importColumns)]*string {
	return [...]*string{&r.Name, &r.Front, &r.Material, &r.Dump, &r.Trucks, &r.Active}
}

// norm is `s.trim().toLowerCase()`.
// shortcut: strings.ToLower/ToUpper miss the few JS special casings (ß, dotted İ); they only matter for such letters
// in a code, which no site uses.
// importUnzipLimit caps the unzipped xlsx: the 2 MiB upload check is on the zip, so a zip bomb could exhaust memory in GetRows.
const importUnzipLimit = 64 << 20

func norm(s string) string { return strings.ToLower(jsstr.Trim(s)) }

// readFleetSheet is readFleetSheet: the "Fleet" sheet (or the first), the header row found by its content, empty rows
// skipped. The second result is the message of a file that cannot be used (empty when the rows are good).
func readFleetSheet(ctx context.Context, file []byte) ([]rawRow, string) {
	notExcel := i18n.Tr(ctx, "File bukan Excel (.xlsx) yang valid. Unduh template lalu isi ulang.")
	f, err := excelize.OpenReader(bytes.NewReader(file), excelize.Options{UnzipSizeLimit: importUnzipLimit})
	if err != nil {
		return nil, notExcel
	}
	defer func() { _ = f.Close() }()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, i18n.Tr(ctx, "File Excel kosong. Unduh template lalu isi ulang.")
	}
	sheet := sheets[0]
	if slices.Contains(sheets, importSheet) {
		sheet = importSheet
	}
	grid, err := f.GetRows(sheet, excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, notExcel
	}
	var cols map[int]int // column index -> 1-based sheet column, nil until the header row is found
	rows := []rawRow{}
	for i, cells := range grid {
		if cols == nil {
			cols = headerRow(cells)
			continue
		}
		r := rawRow{N: i + 1}
		empty := true
		for k, dst := range r.cells() {
			if c := cols[k]; c > 0 && c <= len(cells) {
				*dst = jsstr.Trim(cellText(f, sheet, c, i+1, cells[c-1]))
				empty = empty && *dst == ""
			}
		}
		if !empty {
			rows = append(rows, r)
		}
	}
	return checkSheet(ctx, cols, rows)
}

// headerRow maps the columns of a row whose text matches at least three headers (case and spaces ignored), else nil.
// Header cells are text, so the raw value is their text.
func headerRow(cells []string) map[int]int {
	found := map[int]int{}
	for i, c := range cells {
		for k, col := range importColumns {
			if norm(col.header) == norm(c) || (k == colDump && norm(c) == oldDumpHeader) {
				found[k] = i + 1
			}
		}
	}
	if len(found) < minHeaderHits {
		return nil
	}
	return found
}

func checkSheet(ctx context.Context, cols map[int]int, rows []rawRow) ([]rawRow, string) {
	if cols == nil {
		return nil, i18n.Tr(ctx, "Judul kolom tidak cocok dengan template (Nama fleet, Front loading, Material, ...). Unduh template lalu isi ulang.")
	}
	var missing []string
	for k, c := range importColumns {
		if k != colActive && cols[k] == 0 {
			missing = append(missing, c.header)
		}
	}
	switch {
	case len(missing) > 0:
		return nil, i18n.Tr(ctx, "Kolom {0} tidak ada. Unduh template lalu isi ulang.", strings.Join(missing, ", "))
	case len(rows) == 0:
		return nil, i18n.Tr(ctx, "Belum ada baris fleet di sheet Fleet. Isi mulai baris 2.")
	case len(rows) > importMaxRows:
		return nil, i18n.Tr(ctx, "Maksimal {0} fleet per file. Pecah jadi beberapa file.", importMaxRows)
	}
	return rows, ""
}

// cellText is ExcelJS `cell.text` of a cell whose raw value is v: a number as JS prints it, a boolean as true or false,
// anything else as stored.
// shortcut: ExcelJS turned a number with a date format into a Date (text in the server's Date.toString form) and printed
// a formula whose cached result is 0 or false as empty; both stay the raw value here. Nobody types dates or formulas in
// these columns; port them if a site does.
func cellText(f *excelize.File, sheet string, col, row int, v string) string {
	x, err := strconv.ParseFloat(v, 64)
	if v == "" || err != nil {
		return v
	}
	cell, _ := excelize.CoordinatesToCellName(col, row) // both are positive
	switch typ, _ := f.GetCellType(sheet, cell); typ {
	case excelize.CellTypeBool:
		return strconv.FormatBool(v == "1")
	case excelize.CellTypeUnset, excelize.CellTypeNumber:
		if x == 0 {
			return "0" // also -0
		}
		b, _ := json.Marshal(x) // the ES number-to-string form; finite here
		return string(b)
	}
	return v
}

// The values of the Aktif column (empty is Ya).
var (
	activeYes = []string{"", "ya", "y", "yes", "aktif", "active", "true", "1"}
	activeNo  = []string{"tidak", "t", "no", "n", "nonaktif", "inactive", "false", "0"}
)

// codeOrName is true when the cell is the code (or ID) or the name, case and outer spaces ignored.
func codeOrName(cell, code, name string) bool {
	return norm(code) == norm(cell) || norm(name) == norm(cell)
}

func isTruckSep(r rune) bool { return r == ',' || r == ';' || jsstr.IsSpace(r) }

// truckCodes splits the Truk cell on commas, semicolons and spaces, upper-cases and dedupes the codes, and sorts them
// into known trucks and unknown codes (both in file order, never nil).
func truckCodes(cell string, l ImportLookups) (trucks, unknown []string) {
	trucks, unknown = []string{}, []string{}
	for _, t := range strings.FieldsFunc(cell, isTruckSep) {
		t = strings.ToUpper(t)
		if slices.Contains(trucks, t) || slices.Contains(unknown, t) {
			continue
		}
		if slices.ContainsFunc(l.Trucks, func(x ImportTruck) bool { return x.UnitID == t }) {
			trucks = append(trucks, t)
		} else {
			unknown = append(unknown, t)
		}
	}
	return trucks, unknown
}

// rowToDraft is rowToDraft: the cells as a fleet draft plus one message per wrong cell (empty, unknown code, Aktif not
// Ya/Tidak). Codes may be lower case; front, material and dump may be a code/ID or a name.
func rowToDraft(ctx context.Context, r rawRow, l ImportLookups) ImportRowIn {
	errs := []string{}
	fi := slices.IndexFunc(l.Fronts, func(f ImportFront) bool { return codeOrName(r.Front, f.ID, f.Name) })
	switch {
	case r.Front == "":
		errs = append(errs, i18n.Tr(ctx, "Kolom Front loading kosong. Isi ID atau nama front loading."))
	case fi < 0:
		errs = append(errs, i18n.Tr(ctx, "Front loading {0} tidak dikenal. Pakai ID atau nama dari sheet Petunjuk.", r.Front))
	}

	mi := slices.IndexFunc(l.Materials, func(m ImportMaterial) bool { return codeOrName(r.Material, m.Code, m.Name) })
	switch {
	case r.Material == "":
		errs = append(errs, i18n.Tr(ctx, "Kolom Material kosong. Isi kode material, mis. COAL."))
	case mi < 0:
		errs = append(errs, i18n.Tr(ctx, "Material {0} tidak dikenal. Pakai kode dari sheet Petunjuk.", r.Material))
	}

	di := slices.IndexFunc(l.Dumps, func(d ImportDump) bool { return codeOrName(r.Dump, d.ID, d.Name) })
	switch {
	case r.Dump == "":
		errs = append(errs, i18n.Tr(ctx, "Kolom Dumping point kosong. Isi ID atau nama dumping point."))
	case di < 0:
		errs = append(errs, i18n.Tr(ctx, "Dumping point {0} tidak dikenal. Pakai ID atau nama dari sheet Petunjuk.", r.Dump))
	}

	trucks, unknown := truckCodes(r.Trucks, l)
	if len(unknown) > 0 {
		errs = append(errs, i18n.Tr(ctx, "Truk {0} tidak dikenal. Pakai kode dari sheet Petunjuk.", strings.Join(unknown, ", ")))
	}

	active := norm(r.Active)
	if !slices.Contains(activeYes, active) && !slices.Contains(activeNo, active) {
		errs = append(errs, i18n.Tr(ctx, "Kolom Aktif diisi Ya atau Tidak."))
	}

	out := ImportRowIn{N: r.N, Errors: errs, Draft: mining.FleetDraft{
		Name: jsstr.Trim(r.Name), TruckIDs: trucks, IsActive: !slices.Contains(activeNo, active),
	}}
	if fi >= 0 {
		out.Draft.LoadGeofenceID = &l.Fronts[fi].ID
	}
	if mi >= 0 {
		out.Draft.MaterialCode = &l.Materials[mi].Code
	}
	if di >= 0 {
		out.Draft.DumpGeofenceID, out.DumpName = &l.Dumps[di].ID, &l.Dumps[di].Name
	}
	return out
}

// buildTemplate is buildTemplate: the "Fleet" sheet (headers only) and "Petunjuk" (how to fill it in and the codes
// that may be used).
func buildTemplate(ctx context.Context, l ImportLookups) ([]byte, error) {
	fleet := xlsx.PlainSheet{Name: importSheet, Rows: [][]string{{}}, Header: []int{1}, FreezeTop: true}
	for _, c := range importColumns {
		fleet.Rows[0] = append(fleet.Rows[0], c.header)
		fleet.Widths = append(fleet.Widths, c.width)
	}
	tr := func(s string, args ...any) string { return i18n.Tr(ctx, s, args...) }
	help := xlsx.PlainSheet{Name: helpSheet, Widths: []float64{28, 36, 16}}
	for _, line := range []string{
		tr("Isi sheet Fleet mulai baris 2, satu baris satu fleet (maksimal {0}).", importMaxRows),
		tr("Front loading: ID atau nama front loading, mis. GF-LZ-05."),
		tr("Material: kode atau nama material. Dumping point: ID atau nama dumping point."),
		tr("Truk: kode dump truck dipisah koma, boleh kosong. Aktif: Ya atau Tidak (kosong = Ya)."),
		tr("Nama fleet yang sudah ada dilewati, jadi file yang sama aman diimport ulang."),
		tr("Contoh: Fleet EX-05 | GF-LZ-05 | COAL | GF-DZ-ROM | DT-305, DT-306 | Ya"),
	} {
		help.Rows = append(help.Rows, []string{line})
	}
	table := func(title string, head []string, rows [][]string) {
		help.Rows = append(help.Rows, nil, []string{title})
		help.Bold = append(help.Bold, len(help.Rows))
		help.Rows = append(help.Rows, head)
		help.Header = append(help.Header, len(help.Rows))
		help.Rows = append(help.Rows, rows...)
	}
	var fronts, materials, dumps, trucks [][]string
	for _, x := range l.Fronts {
		fronts = append(fronts, []string{x.ID, x.Name})
	}
	for _, m := range l.Materials {
		materials = append(materials, []string{m.Code, m.Name})
	}
	for _, d := range l.Dumps {
		mat := tr("Semua")
		if d.MaterialCode != nil {
			mat = *d.MaterialCode
		}
		dumps = append(dumps, []string{d.ID, d.Name, mat})
	}
	for _, t := range l.Trucks {
		trucks = append(trucks, []string{t.UnitID, t.ModelID})
	}
	table(tr("Front loading"), []string{"ID", tr("Nama")}, fronts)
	table(tr("Material"), []string{tr("Kode"), tr("Nama")}, materials)
	table(tr("Dumping point"), []string{"ID", tr("Nama"), tr("Material")}, dumps)
	table(tr("Truk"), []string{tr("Kode"), tr("Model")}, trucks)
	return xlsx.Plain(ctx, []xlsx.PlainSheet{fleet, help})
}

// ImportTemplate is fleetImportTemplate: the template with the codes of this site.
func (s *Service) ImportTemplate(ctx context.Context) ([]byte, error) {
	c, err := s.ImportContext(ctx)
	if err != nil {
		return nil, err
	}
	return buildTemplate(ctx, c.Lookups())
}

// ImportPreview is FleetImportPreview: the checked rows and how many are new, skipped and wrong.
type ImportPreview struct {
	Rows             []ImportRowOut
	New, Skip, Error int
}

// PreviewImport is previewFleetImport: read the file, check every row. It writes nothing. A file that cannot be used
// is 400 FLEET_IMPORT_FILE (read before the editor data, like the old code).
func (s *Service) PreviewImport(ctx context.Context, file []byte) (ImportPreview, error) {
	sheet, msg := readFleetSheet(ctx, file)
	if msg != "" {
		return ImportPreview{}, apperr.New(apperr.CodeFleetImportFile, msg, nil)
	}
	c, err := s.ImportContext(ctx)
	if err != nil {
		return ImportPreview{}, err
	}
	l := c.Lookups()
	in := make([]ImportRowIn, len(sheet))
	for i, r := range sheet {
		in[i] = rowToDraft(ctx, r, l)
	}
	rows, err := s.CheckImport(ctx, c, in)
	if err != nil {
		return ImportPreview{}, err
	}
	p := ImportPreview{Rows: rows}
	for _, r := range rows {
		switch r.Status {
		case ImportStatusNew:
			p.New++
		case ImportStatusSkip:
			p.Skip++
		default:
			p.Error++
		}
	}
	return p, nil
}
