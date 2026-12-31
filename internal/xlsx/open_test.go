package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// sheetFile is the smallest workbook with one sheet in the given part; data closes sheetData.
func sheetFile(t *testing.T, name, data string) []byte {
	t.Helper()
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	const rel = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, p := range [][2]string{
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + rel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook ` + ns + ` xmlns:r="` + rel + `"><sheets><sheet name="A" sheetId="1" r:id="r1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + rel + `/worksheet" Target="worksheets/` + name + `"/></Relationships>`},
		{"xl/worksheets/" + name, `<worksheet ` + ns + `><sheetData>` + data + `</worksheet>`},
	} {
		f, err := w.Create(p[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(p[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A few KB can ask for tens of GB: excelize fills each row up to its last cell, empty cells too.
func TestOpenRefusesHugeSheets(t *testing.T) {
	const end = `</sheetData>`
	var wide, noRow, manyBlocks strings.Builder
	for i := range 5001 {
		fmt.Fprintf(&manyBlocks, `<mergeCell ref="A%d:B%d"/>`, i+1, i+1)
	}
	noRow.WriteString(`<row>`)
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&wide, `<row r="%d"><c r="XFD%d"/></row>`, i, i)
		fmt.Fprintf(&noRow, `<c r="XFD%d"/>`, i)
	}
	noRow.WriteString(`</row>`)
	one := `<row r="1"><c r="A1"><v>7</v></c></row>` + end
	for name, c := range map[string]struct {
		part, data string
		ok         bool
	}{
		"normal":              {"sheet1.xml", `<row r="1"><c r="A1"><v>7</v></c><c r="C1"/></row>` + end + `<mergeCells><mergeCell ref="A1:C1"/></mergeCells>`, true},
		"one wide row":        {"sheet1.xml", `<row r="1"><c r="XFD1"><v>1</v></c></row>` + end, true},
		"many wide rows":      {"sheet1.xml", wide.String() + end, false},
		"another part name":   {"sheet1.bin", wide.String() + end, false},
		"cells of other rows": {"sheet1.xml", noRow.String() + end, false},
		"far row":             {"sheet1.xml", `<row r="1048576"><c r="A1048576"><v>1</v></c></row>` + end, false},
		"far cell":            {"sheet1.xml", `<row><c r="A1048576"><v>1</v></c></row>` + end, false},
		"large merged block":  {"sheet1.xml", one + `<mergeCells><mergeCell ref="A1:XFD1048576"/></mergeCells>`, false},
		"overlapping blocks":  {"sheet1.xml", one + `<mergeCells><mergeCell ref="A1:B2"/><mergeCell ref="B2:C3"/></mergeCells>`, false},
		"row with spaces":     {"sheet1.xml", `<row r=" 1048576 "/>` + end, false},
		"joined blocks":       {"sheet1.xml", one + `<mergeCells><mergeCell ref="A1:A90000"/><mergeCell ref="A90000:XFD90000"/></mergeCells>`, false},
		"reference twice":     {"sheet1.xml", one + `<mergeCells><mergeCell ref="A1:B2" x:ref="A1:XFD9999"/></mergeCells>`, false},
		"rows without number": {"sheet1.xml", strings.Repeat(`<row/>`, 5001) + end, false},
		"many small blocks":   {"sheet1.xml", one + `<mergeCells>` + manyBlocks.String() + `</mergeCells>`, false},
	} {
		f, err := Open(sheetFile(t, c.part, c.data))
		if c.ok {
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if rows, err := f.GetRows("A"); err != nil || len(rows) != 1 {
				t.Errorf("%s: %v %v", name, rows, err)
			}
			_ = f.Close()
		} else if !errors.Is(err, errTooLarge) && !errors.Is(err, errOddXML) {
			t.Errorf("%s: %v, want it refused", name, err)
		}
	}
}

// A part is checked to its end or refused; a picture passes.
func TestCheckPart(t *testing.T) {
	for name, c := range map[string]struct {
		part string
		want error
	}{
		"picture":        {"\x89PNG\r\n\x1a\n\x00\x00", nil},
		"utf-8":          {`<?xml version="1.0" encoding="UTF-8"?><a/>`, nil},
		"other encoding": {`<?xml version="1.0" encoding="windows-1252"?><a/>`, errOddXML},
		"broken":         {`<worksheet><sheetData><row r="1"><c r=A1/>`, errOddXML},
	} {
		if err := checkPart(strings.NewReader(c.part), &sheetSize{}); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// Every sheet of a file counts toward the same limits.
func TestCheckPartsTogether(t *testing.T) {
	var s sheetSize
	const part = `<worksheet><sheetData><row r="1"><c r="A1"/></row></sheetData><mergeCells><mergeCell ref="A1:CV2000"/></mergeCells></worksheet>`
	for i := range 3 {
		if err := checkPart(strings.NewReader(part), &s); (err != nil) != (i == 2) {
			t.Errorf("part %d: %v", i+1, err)
		}
	}
}
