package zodx

import (
	"net/url"
	"testing"
)

// The issues themselves are checked against the old zod in internal/cutover (testdata/zod.json).
func TestReaderKeepsTheFirstIssue(t *testing.T) {
	t.Parallel()
	r := ReadBody(t.Context(), []byte(`{"a":5,"note":"  ","n":null}`))
	if r.Note("note", 3) != nil || !r.Null("n") || r.Null("missing") || r.Errs != nil {
		t.Fatalf("errs = %v", r.Errs)
	}
	r.Text("a")
	r.Text("missing")
	if len(r.Errs) != 1 || r.Errs[0].Error() != "Input tidak valid: diharapkan string, diterima number (body.a: <nil>)" {
		t.Errorf("errs = %v", r.Errs)
	}
	if r := ReadBody(t.Context(), []byte(`{`)); len(r.Errs) != 1 {
		t.Errorf("no JSON: %v", r.Errs)
	}
	if q := ReadQuery(t.Context(), url.Values{"d": {"1", "2"}}); q.Text("d") != "2" || q.Errs != nil {
		t.Errorf("repeated key: %v", q.Errs)
	}
}
