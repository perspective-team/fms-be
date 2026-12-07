package report

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// CSVContentType is the Content-Type of format=csv.
const CSVContentType = "text/csv; charset=utf-8"

// csvBOM (U+FEFF) makes Excel read the file as UTF-8, not ANSI.
const csvBOM = "\xEF\xBB\xBF"

var (
	csvFormulaRe = regexp.MustCompile(`^[=+\-@\t\r]`)
	csvQuoteRe   = regexp.MustCompile(`[",\r\n]`)
)

// csvCell is csvCell of M:reports/csv.ts: numbers raw (JS String), a time as the wall clock of the display zone
// ("2026-11-14 07:30"), text guarded against formulas with a leading quote, then RFC 4180 quoted when needed.
func csvCell(v any, loc *time.Location) string {
	var s string
	switch x := v.(type) {
	case nil:
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return ""
		}
		b, _ := jsjson.Marshal(jsjson.Num(x)) // JSON.stringify of a finite number is its String()
		return string(b)
	case int64:
		return strconv.FormatInt(x, 10)
	case time.Time:
		return xlsx.WallClock(x, loc).Format("2006-01-02 15:04")
	case bool:
		s = strconv.FormatBool(x)
	case string:
		s = x
	}
	if csvFormulaRe.MatchString(s) {
		s = "'" + s
	}
	if csvQuoteRe.MatchString(s) {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

// buildCSV is buildCsv: the same sheets as the workbook, each a block (name, note, header, rows) after an empty line,
// CRLF lines, UTF-8 BOM. In English text values go through the data dictionary.
func buildCSV(ctx context.Context, title, periodLabel, siteName string, sheets []ReportSheetDTO) []byte {
	en := i18n.LocaleFrom(ctx) == i18n.LocaleEN
	loc := sitestate.DisplayLocation(ctx, nil)
	line := func(cells ...any) string {
		out := make([]string, len(cells))
		for i, c := range cells {
			out[i] = csvCell(c, loc)
		}
		return strings.Join(out, ",")
	}
	lines := []string{line(title), line(i18n.Tr(ctx, "{0}, periode {1}", siteName, periodLabel))}
	for _, s := range sheets {
		lines = append(lines, "", line(s.Name))
		if s.Note != "" {
			lines = append(lines, line(s.Note))
		}
		head := make([]any, len(s.Columns))
		for i, c := range s.Columns {
			head[i] = c.Header
		}
		lines = append(lines, line(head...))
		for _, r := range s.Rows {
			m := cells(r)
			vals := make([]any, len(s.Columns))
			for i, c := range s.Columns {
				v := m[c.Key]
				if t, ok := v.(string); ok && en {
					v = i18n.TranslateData(t)
				}
				vals[i] = v
			}
			lines = append(lines, line(vals...))
		}
	}
	return []byte(csvBOM + strings.Join(lines, "\r\n") + "\r\n")
}
