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
	// column XFD costs 16,384 cells. maxCells is also the limit of the merged area. Far above any
	// client file.
	maxRowNumber = 100_000
	maxCells     = 500_000
	// maxMerged: excelize compares every merged block with every other one.
	maxMerged = 5_000
)

var errTooLarge = errors.New("xlsx: sheet too large")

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
	for _, part := range z.File {
		r, err := part.Open()
		if err != nil {
			return fmt.Errorf("open %s: %w", part.Name, err)
		}
		err = checkPart(r)
		_ = r.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", part.Name, err)
		}
	}
	return nil
}

// sheetSize is what a sheet costs in memory: cells with the empty ones before them, and its merged blocks.
type sheetSize struct {
	row, col, last, cells int
	merged, area          int
}

// checkPart reads one part to its end, or to the point where it is no XML any more (a picture): excelize stops there too.
func checkPart(r io.Reader) error {
	d := xml.NewDecoder(r)
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var s sheetSize
	for {
		t, err := d.RawToken()
		if err != nil {
			return nil //nolint:nilerr // excelize gives the error of a broken sheet
		}
		e, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch e.Name.Local {
		case "row":
			s.row, _ = strconv.Atoi(attr(e, "r"))
			s.col, s.last = 0, 0
			ok = s.row <= maxRowNumber
		case "c":
			ok = s.cell(attr(e, "r"))
		case "mergeCell":
			ok = s.merge(attr(e, "ref"))
		}
		if !ok {
			return errTooLarge
		}
	}
}

// cell adds a cell; false when the sheet is too large, or when the cell names another row than the one it is in.
func (s *sheetSize) cell(ref string) bool {
	s.col++
	if col, row, err := excelize.CellNameToCoordinates(ref); err == nil {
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

func (s *sheetSize) merge(ref string) bool {
	s.merged++
	from, to, _ := strings.Cut(ref, ":")
	c1, r1, err1 := excelize.CellNameToCoordinates(from)
	c2, r2, err2 := excelize.CellNameToCoordinates(to)
	if err1 != nil || err2 != nil {
		return to == "" && s.merged <= maxMerged // a block of one cell; other wrong references never come from Excel
	}
	s.area += (max(r1, r2) - min(r1, r2) + 1) * (max(c1, c2) - min(c1, c2) + 1)
	return s.area <= maxCells && s.merged <= maxMerged
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
