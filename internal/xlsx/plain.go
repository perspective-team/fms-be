package xlsx

import (
	"github.com/xuri/excelize/v2"
)

// PlainSheet is a worksheet written as it is, without the title, period and note rows of Build: text cells from row 1,
// for a workbook that is read back (the fleet import template). Bold rows get a bold font, Header rows also the header
// fill; both are 1-based row numbers. FreezeTop freezes row 1.
type PlainSheet struct {
	Name         string
	Rows         [][]string
	Widths       []float64
	Bold, Header []int
	FreezeTop    bool
}

// Plain writes the sheets in order. An empty row (no values) stays empty, like ExcelJS addRow([]).
func Plain(sheets []PlainSheet) ([]byte, error) {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	if err := f.SetDocProps(&excelize.DocProperties{Creator: creator, LastModifiedBy: creator}); err != nil {
		return nil, err
	}
	bold, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return nil, err
	}
	header, err := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true},
		Fill: excelize.Fill{Type: "pattern", Pattern: fillSolid, Color: []string{colorHeaderBg}},
	})
	if err != nil {
		return nil, err
	}
	for i, s := range sheets {
		if i == 0 {
			err = f.SetSheetName(f.GetSheetName(0), s.Name)
		} else {
			_, err = f.NewSheet(s.Name)
		}
		if err != nil {
			return nil, err
		}
		if err := plainSheet(f, s, bold, header); err != nil {
			return nil, err
		}
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func plainSheet(f *excelize.File, s PlainSheet, bold, header int) error {
	for ri, r := range s.Rows {
		for ci, v := range r {
			if err := f.SetCellStr(s.Name, cellName(ci+1, ri+1), v); err != nil {
				return err
			}
		}
	}
	styleRows := func(rows []int, style int) error {
		for _, n := range rows {
			if n < 1 || n > len(s.Rows) || len(s.Rows[n-1]) == 0 {
				continue
			}
			if err := f.SetCellStyle(s.Name, cellName(1, n), cellName(len(s.Rows[n-1]), n), style); err != nil {
				return err
			}
		}
		return nil
	}
	if err := styleRows(s.Bold, bold); err != nil {
		return err
	}
	if err := styleRows(s.Header, header); err != nil {
		return err
	}
	for i, w := range s.Widths {
		col, _ := excelize.ColumnNumberToName(i + 1)
		if err := f.SetColWidth(s.Name, col, col, w); err != nil {
			return err
		}
	}
	if !s.FreezeTop {
		return nil
	}
	return f.SetPanes(s.Name, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: panesBelow})
}
