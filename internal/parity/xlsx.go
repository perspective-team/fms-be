package parity

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/xuri/excelize/v2"
)

// XLSXContentType is the Content-Type of an Excel workbook. A response with it on both sides is compared by
// CompareXLSX instead of byte by byte.
const XLSXContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

const (
	pathXLSX       = "xlsx"
	kindNumber     = "number"
	kindString     = "string"
	kindBool       = "bool"
	kindDate       = "date"
	kindError      = "error"
	cellOnlyOneMsg = "cell present on one side only"
)

type cellPos struct{ row, col int }

type xlsxCell struct{ value, kind string }

func (c xlsxCell) String() string { return c.value + " (" + c.kind + ")" }

// CompareXLSX compares two workbooks the way parity decision D-P5-3 says: the sheet names and their order, and per
// cell the raw value and its type. Styles, widths, fonts, merges, freeze panes and metadata are not compared. A
// cell with an empty value counts as empty whatever its type. Shortcut: merges are dropped before reading, so a
// merged range reads as separate cells; upgrade if a case needs the merges compared.
func CompareXLSX(oldB, newB []byte) []Diff {
	of, oerr := excelize.OpenReader(bytes.NewReader(oldB))
	nf, nerr := excelize.OpenReader(bytes.NewReader(newB))
	if oerr != nil || nerr != nil {
		return []Diff{{pathXLSX, unreadable(oerr), unreadable(nerr), "not a readable workbook on at least one side"}}
	}
	defer func() { _ = of.Close(); _ = nf.Close() }()
	var diffs []Diff
	oSheets, nSheets := of.GetSheetList(), nf.GetSheetList()
	if !slices.Equal(oSheets, nSheets) {
		diffs = append(diffs, Diff{pathXLSX + ".sheets", show(oSheets), show(nSheets), "sheet names or order differ"})
	}
	for _, sheet := range oSheets {
		if !slices.Contains(nSheets, sheet) {
			continue
		}
		oc, err := readSheet(of, sheet)
		if err != nil {
			return append(diffs, Diff{pathXLSX + "." + sheet, err.Error(), "", "old sheet unreadable"})
		}
		nc, err := readSheet(nf, sheet)
		if err != nil {
			return append(diffs, Diff{pathXLSX + "." + sheet, "", err.Error(), "new sheet unreadable"})
		}
		diffs = append(diffs, compareCells(sheet, oc, nc)...)
	}
	return diffs
}

func unreadable(err error) string {
	if err == nil {
		return "workbook"
	}
	return "unreadable: " + err.Error()
}

func compareCells(sheet string, o, n map[cellPos]xlsxCell) []Diff {
	seen := make(map[cellPos]bool, len(o)+len(n))
	var all []cellPos
	for _, m := range []map[cellPos]xlsxCell{o, n} {
		for p := range m {
			if !seen[p] {
				seen[p] = true
				all = append(all, p)
			}
		}
	}
	slices.SortFunc(all, func(a, b cellPos) int {
		if a.row != b.row {
			return a.row - b.row
		}
		return a.col - b.col
	})
	var diffs []Diff
	for _, p := range all {
		ov, oOK := o[p]
		nv, nOK := n[p]
		ref, _ := excelize.CoordinatesToCellName(p.col, p.row)
		path := pathXLSX + "." + sheet + "!" + ref
		switch {
		case !oOK || !nOK:
			diffs = append(diffs, Diff{path, presentCell(ov, oOK), presentCell(nv, nOK), cellOnlyOneMsg})
		case ov.kind != nv.kind:
			diffs = append(diffs, Diff{path, ov.String(), nv.String(), "cell type differs"})
		case !sameCellValue(ov, nv):
			diffs = append(diffs, Diff{path, ov.String(), nv.String(), "cell value differs"})
		}
	}
	return diffs
}

func presentCell(c xlsxCell, ok bool) string {
	if !ok {
		return missing
	}
	return c.String()
}

// numberTolerance is the relative difference two number cells (and two values under number-close) may have: the old and the new writer can differ in the
// last digits of a date serial.
const numberTolerance = 1e-9

// sameCellValue compares the raw text; numbers by value within numberTolerance, so 1 and 1.0 are equal.
func sameCellValue(a, b xlsxCell) bool {
	if a.value == b.value {
		return true
	}
	if a.kind != kindNumber {
		return false
	}
	return closeNumbers(a.value, b.value)
}

func closeNumbers(a, b string) bool {
	fa, errA := strconv.ParseFloat(a, 64)
	fb, errB := strconv.ParseFloat(b, 64)
	return errA == nil && errB == nil && math.Abs(fa-fb) <= numberTolerance*math.Max(math.Abs(fa), math.Abs(fb))
}

// readSheet returns the non-empty cells of a sheet with the raw value and the type name.
func readSheet(f *excelize.File, sheet string) (map[cellPos]xlsxCell, error) {
	merges, err := f.GetMergeCells(sheet, true)
	if err != nil {
		return nil, err
	}
	for _, m := range merges {
		// excelize reads every cell of a merged range as the top left one; take the merge away to read what is stored.
		if err := f.UnmergeCell(sheet, m.GetStartAxis(), m.GetEndAxis()); err != nil {
			return nil, err
		}
	}
	raw := excelize.Options{RawCellValue: true}
	rows, err := f.GetRows(sheet, raw)
	if err != nil {
		return nil, err
	}
	cells := map[cellPos]xlsxCell{}
	for r, row := range rows {
		for c := range row {
			ref, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				return nil, err
			}
			v, err := f.GetCellValue(sheet, ref, raw)
			if err != nil {
				return nil, err
			}
			if v == "" {
				continue
			}
			t, err := f.GetCellType(sheet, ref)
			if err != nil {
				return nil, err
			}
			cells[cellPos{r + 1, c + 1}] = xlsxCell{v, kindName(t)}
		}
	}
	return cells, nil
}

// kindName maps the excelize cell type to the names of D-P5-3. A cell without a type attribute holds a number.
func kindName(t excelize.CellType) string {
	switch t {
	case excelize.CellTypeBool:
		return kindBool
	case excelize.CellTypeDate:
		return kindDate
	case excelize.CellTypeError:
		return kindError
	case excelize.CellTypeFormula, excelize.CellTypeInlineString, excelize.CellTypeSharedString:
		return kindString
	case excelize.CellTypeNumber, excelize.CellTypeUnset:
		return kindNumber
	}
	return fmt.Sprintf("type%d", t)
}
