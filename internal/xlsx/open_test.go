package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// sheetFile is the smallest workbook with the given sheetData.
func sheetFile(t *testing.T, data string) []byte {
	t.Helper()
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`
	const rel = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, p := range [][2]string{
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + rel + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook ` + ns + ` xmlns:r="` + rel + `"><sheets><sheet name="A" sheetId="1" r:id="r1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + rel + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", `<worksheet ` + ns + `><sheetData>` + data + `</sheetData></worksheet>`},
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
	var wide strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&wide, `<row r="%d"><c r="XFD%d"/></row>`, i, i)
	}
	for name, c := range map[string]struct {
		data string
		ok   bool
	}{
		"normal":         {`<row r="1"><c r="A1"><v>7</v></c><c r="C1"/></row>`, true},
		"one wide row":   {`<row r="1"><c r="XFD1"><v>1</v></c></row>`, true},
		"many wide rows": {wide.String(), false},
		"far row":        {`<row r="1048576"><c r="A1048576"><v>1</v></c></row>`, false},
	} {
		f, err := Open(sheetFile(t, c.data))
		if c.ok {
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			if rows, err := f.GetRows("A"); err != nil || len(rows) != 1 {
				t.Errorf("%s: %v %v", name, rows, err)
			}
			_ = f.Close()
		} else if !errors.Is(err, errTooLarge) {
			t.Errorf("%s: %v, want errTooLarge", name, err)
		}
	}
}
