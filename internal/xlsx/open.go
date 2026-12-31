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
	// column XFD costs 16,384 cells. Far above any file a client sends.
	maxRowNumber = 100_000
	maxCells     = 500_000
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

func checkSize(file []byte) error {
	z, err := zip.NewReader(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return fmt.Errorf("open xlsx: %w", err)
	}
	for _, part := range z.File {
		if !strings.HasSuffix(strings.ToLower(part.Name), ".xml") {
			continue
		}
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

// checkPart counts the cells of a sheet as excelize will hold them. Other parts have no `row` or `c` elements that matter.
func checkPart(r io.Reader) error {
	d := xml.NewDecoder(r)
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	cells, col, last := 0, 0, 0
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read xml: %w", err)
		}
		e, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch e.Name.Local {
		case "row":
			col, last = 0, 0
			if n, err := strconv.Atoi(attr(e, "r")); err == nil && n > maxRowNumber {
				return errTooLarge
			}
		case "c":
			col++
			if c, _, err := excelize.CellNameToCoordinates(attr(e, "r")); err == nil {
				col = max(col, c)
			}
			if col > last {
				cells += col - last
				last = col
			}
			if cells > maxCells {
				return errTooLarge
			}
		}
	}
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
