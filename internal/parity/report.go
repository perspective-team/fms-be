package parity

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	dirPerm  = 0o750
	filePerm = 0o600
)

type recording struct {
	Case   string `json:"case"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	// Statuses lists every response of a repeated case, in order.
	Statuses []int             `json:"statuses"`
	Cookies  string            `json:"cookies"`
	Header   map[string]string `json:"header"`
	Body     string            `json:"body"`
}

// SaveRecording writes one answer to <dir>/<case>.json.
func SaveRecording(dir string, c Case, rs []Response) error {
	r := Last(rs)
	rec := recording{Case: c.Name, Method: c.Method, Path: c.Path, Status: r.Status, Cookies: cookieSummary(r.Header), Header: map[string]string{}, Body: string(r.Body)}
	for _, x := range rs {
		rec.Statuses = append(rec.Statuses, x.Status)
	}
	for _, h := range comparedHeaders {
		rec.Header[h] = headerValue(r.Header, h)
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, c.Name+".json"), append(b, '\n'), filePerm)
}

// FailedCases counts the results that have a diff or an error.
func FailedCases(results []Result) int {
	n := 0
	for _, r := range results {
		if r.Err != nil || len(r.Diffs) > 0 {
			n++
		}
	}
	return n
}

// WriteReport writes the markdown report: a summary table, then the diffs of each failing case.
func WriteReport(w io.Writer, oldBase, newBase string, results []Result, now time.Time) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Laporan parity\n\n- Waktu: %s\n- Lama: %s\n- Baru: %s\n- Case gagal: %d dari %d\n\n",
		now.UTC().Format(time.RFC3339), oldBase, newBase, FailedCases(results), len(results))
	sb.WriteString("| Case | Status lama | Status baru | Beda |\n| --- | --- | --- | --- |\n")
	for _, r := range results {
		fmt.Fprintf(&sb, "| %s | %d | %d | %s |\n", r.Case, Last(r.Old).Status, Last(r.New).Status, summary(r))
	}
	for _, r := range results {
		if r.Err == nil && len(r.Diffs) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "\n## %s\n\n", r.Case)
		if r.Err != nil {
			fmt.Fprintf(&sb, "Error: %s\n", cell(r.Err.Error()))
			continue
		}
		sb.WriteString("| Path | Lama | Baru | Alasan |\n| --- | --- | --- | --- |\n")
		for _, d := range r.Diffs {
			fmt.Fprintf(&sb, "| `%s` | %s | %s | %s |\n", d.Path, cell(d.Old), cell(d.New), d.Reason)
		}
	}
	_, err := io.WriteString(w, sb.String())
	return err
}

func summary(r Result) string {
	switch {
	case r.Err != nil:
		return "error"
	case len(r.Diffs) == 0:
		return "sama"
	}
	return fmt.Sprintf("%d beda", len(r.Diffs))
}

func cell(s string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(s)
}
