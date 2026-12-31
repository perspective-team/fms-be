package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	// UnzipLimit caps the unzipped file: the 2 MiB upload check is on the zip, so a zip bomb could exhaust memory.
	UnzipLimit = 64 << 20
	// maxRowNumber and maxCells cap a sheet as excelize keeps it: it fills every row up to its last cell, so one cell in
	// column XFD costs 16,384 cells. maxCells also limits the box around all merged blocks, each of whose cells is read.
	// Far above any client file.
	maxRowNumber = 100_000
	maxCells     = 500_000
	// maxMerged: excelize compares every merged block with every other one.
	maxMerged = 5_000
	// maxLoose: a row without its own number makes excelize move all later rows.
	maxLoose = 5_000
)

var (
	errTooLarge = errors.New("xlsx: sheet too large")
	errOddXML   = errors.New("xlsx: part that Excel would not write")
)

// Open opens an uploaded workbook for reading, or fails for one that would take too much memory. The caller closes it.
func Open(file []byte) (*excelize.File, error) {
	f, err := excelize.OpenReader(bytes.NewReader(file), excelize.Options{UnzipSizeLimit: UnzipLimit})
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	if err := checkSize(file); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// checkSize looks at every part: the relations of the workbook, not the file name, say which one is a sheet.
func checkSize(file []byte) error {
	z, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return fmt.Errorf("open xlsx: %w", err)
	}
	var s sheetSize
	for _, part := range z.File {
		r, err := part.Open()
		if err != nil {
			return fmt.Errorf("open %s: %w", part.Name, err)
		}
		err = checkPart(r, &s)
		_ = r.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", part.Name, err)
		}
	}
	return nil
}

// sheetSize is what a file costs in memory and time. The first line counts over all parts, so many sheets share one limit.
type sheetSize struct {
	cells, rows, loose, merged, mergedCells int

	row, col, last, lastRow int
	mergedRow, mergedCol    int
	taken                   map[[2]int]bool // cells of the merged blocks of this part
}

func (s *sheetSize) nextPart() {
	*s = sheetSize{cells: s.cells, rows: s.rows, loose: s.loose, merged: s.merged, mergedCells: s.mergedCells}
}

// checkPart reads one part to its end. A part that is no XML at all (a picture) passes; XML that cannot be read to its end,
// or in another encoding than UTF-8, is refused, because excelize could read more of it than was checked.
func checkPart(r io.Reader, s *sheetSize) error {
	d := xml.NewDecoder(r)
	odd := false
	d.CharsetReader = func(string, io.Reader) (io.Reader, error) { odd = true; return nil, errOddXML }
	s.nextPart()
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) || (err != nil && !odd) {
			return nil
		}
		if err != nil {
			return errOddXML
		}
		e, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		odd = true
		if err := s.add(e); err != nil {
			return err
		}
	}
}

func (s *sheetSize) add(e xml.StartElement) error {
	name := map[string]string{"row": "r", "c": "r", "mergeCell": "ref"}[e.Name.Local]
	if name == "" {
		return nil
	}
	v, ok := attr(e, name)
	if !ok {
		return errOddXML
	}
	switch e.Name.Local {
	case "row":
		ok = s.newRow(v)
	case "c":
		ok = s.cell(v)
	default:
		ok = s.merge(v)
	}
	if !ok {
		return errTooLarge
	}
	return nil
}

func (s *sheetSize) newRow(number string) bool {
	s.row = 0
	if number != "" {
		n, err := strconv.Atoi(number)
		if err != nil || n < 1 {
			return false
		}
		s.row = n
	}
	s.col, s.last = 0, 0
	s.rows++
	if s.row <= s.lastRow { // none, or not above the row before it
		s.loose++
	}
	s.lastRow = max(s.lastRow, s.row)
	return s.row <= maxRowNumber && s.rows <= maxRowNumber && s.loose <= maxLoose
}

// cell adds a cell; false when the sheet is too large, or when the cell names another row than the one it is in.
func (s *sheetSize) cell(ref string) bool {
	s.col++
	if ref != "" {
		col, row, err := excelize.CellNameToCoordinates(ref)
		if err != nil {
			return false
		}
		if s.row == 0 {
			s.row = row
		}
		if row != s.row || row > maxRowNumber {
			return false
		}
		s.col = max(s.col, col)
	}
	if s.col > s.last {
		s.cells += s.col - s.last
		s.last = s.col
	}
	return s.cells <= maxCells
}

// merge adds a merged block. Blocks that overlap are refused: Excel never writes them, and excelize joins them slowly.
func (s *sheetSize) merge(ref string) bool {
	from, to, _ := strings.Cut(ref, ":")
	c1, r1, err1 := excelize.CellNameToCoordinates(from)
	c2, r2, err2 := excelize.CellNameToCoordinates(to)
	if err1 != nil || err2 != nil {
		return false
	}
	s.merged++
	s.mergedRow, s.mergedCol = max(s.mergedRow, r1, r2), max(s.mergedCol, c1, c2)
	s.mergedCells += (max(r1, r2) - min(r1, r2) + 1) * (max(c1, c2) - min(c1, c2) + 1)
	if s.mergedRow*s.mergedCol > maxCells || s.mergedCells > maxCells || s.merged > maxMerged {
		return false
	}
	if s.taken == nil {
		s.taken = map[[2]int]bool{}
	}
	for row := min(r1, r2); row <= max(r1, r2); row++ {
		for col := min(c1, c2); col <= max(c1, c2); col++ {
			if s.taken[[2]int{col, row}] {
				return false
			}
			s.taken[[2]int{col, row}] = true
		}
	}
	return true
}

// attr is the value of an attribute, "" when it is missing; ok is false when it is there twice.
func attr(e xml.StartElement, name string) (v string, ok bool) {
	n := 0
	for _, a := range e.Attr {
		if a.Name.Local == name {
			v = a.Value
			n++
		}
	}
	return v, n <= 1
}
