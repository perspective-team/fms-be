// Package testvec runs test vectors exported from the old TypeScript domain
// (tools/vectors/run.sh) against the Go port. Files live in testdata/vectors/<module>.json.
package testvec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Handler checks one case: in is the input object, out the expected output (or {"throws": msg}).
type Handler = func(t *testing.T, in, out json.RawMessage)

type vecCase struct {
	Fn   string          `json:"fn"`
	Name string          `json:"name"`
	In   json.RawMessage `json:"in"`
	Out  json.RawMessage `json:"out"`
}

type vecFile struct {
	Fixtures map[string]json.RawMessage `json:"fixtures"`
	Cases    []vecCase                  `json:"cases"`
}

func load(t testing.TB, module string) vecFile {
	t.Helper()
	_, src, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("testvec: cannot find own source path")
	}
	path := filepath.Join(filepath.Dir(src), "..", "..", "testdata", "vectors", module+".json")
	raw, err := os.ReadFile(path) //nolint:gosec // path is built from the repo layout and a test-supplied module name
	if err != nil {
		t.Fatalf("testvec: %v (export it with tools/vectors/run.sh)", err)
	}
	var f vecFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("testvec: %s: %v", path, err)
	}
	return f
}

// Run runs one subtest <fn>/<name> per case of the module's vector file.
// It fails when the file is missing or has no cases, or when cases and handlers do not match.
func Run(t *testing.T, module string, handlers map[string]Handler) {
	t.Helper()
	f := load(t, module)
	if len(f.Cases) == 0 {
		t.Fatalf("testvec: %s has no cases", module)
	}
	var fns []string
	byFn := map[string][]vecCase{}
	for _, c := range f.Cases {
		if _, seen := byFn[c.Fn]; !seen {
			fns = append(fns, c.Fn)
		}
		byFn[c.Fn] = append(byFn[c.Fn], c)
	}
	if err := checkHandlers(fns, handlers); err != nil {
		t.Fatalf("testvec: %s: %v", module, err)
	}
	for _, fn := range fns {
		t.Run(fn, func(t *testing.T) {
			for _, c := range byFn[fn] {
				t.Run(c.Name, func(t *testing.T) { handlers[fn](t, c.In, c.Out) })
			}
		})
	}
}

// checkHandlers reports every fn without a handler and every handler without a case.
func checkHandlers(fns []string, handlers map[string]Handler) error {
	var errs []error
	seen := map[string]bool{}
	for _, fn := range fns {
		if seen[fn] {
			continue
		}
		seen[fn] = true
		if _, ok := handlers[fn]; !ok {
			errs = append(errs, fmt.Errorf("no handler for fn %q", fn))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(handlers)) {
		if !seen[name] {
			errs = append(errs, fmt.Errorf("handler %q has no case", name))
		}
	}
	return errors.Join(errs...)
}

// Fixture decodes fixtures[name] of the module's vector file into v.
func Fixture(t testing.TB, module, name string, v any) {
	t.Helper()
	raw, ok := load(t, module).Fixtures[name]
	if !ok {
		t.Fatalf("testvec: %s has no fixture %q", module, name)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("testvec: fixture %s/%s: %v", module, name, err)
	}
}

// Decode decodes raw into v and fails the test on any error, including fields v does not have
// (a renamed field in the exporter must not silently decode to a zero value).
func Decode(t testing.TB, raw json.RawMessage, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("testvec: decode %s: %v", raw, err)
	}
}

// Num is a float64 that also decodes the exporter's "NaN", "Infinity", "-Infinity" and "-0".
type Num float64

// UnmarshalJSON implements json.Unmarshaler.
func (n *Num) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		switch s {
		case "NaN":
			*n = Num(math.NaN())
		case "Infinity":
			*n = Num(math.Inf(1))
		case "-Infinity":
			*n = Num(math.Inf(-1))
		case "-0":
			*n = Num(math.Copysign(0, -1))
		default:
			return fmt.Errorf("testvec: %q is not a number", s)
		}
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*n = Num(f)
	return nil
}

func same(want, got float64) bool {
	return math.Float64bits(want) == math.Float64bits(got) || (math.IsNaN(want) && math.IsNaN(got))
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// near is the tolerance check: equal values pass, otherwise both must be finite and within tol.
func near(want, got, tol float64) bool {
	return same(want, got) || (finite(want) && finite(got) && math.Abs(got-want) <= tol)
}

// Exact requires got to be bit-equal to want (NaN equals NaN, -0 differs from 0).
func Exact(t testing.TB, field string, want, got float64) {
	t.Helper()
	if !same(want, got) {
		t.Errorf("%s: got %v (%#x), want %v (%#x)", field, got, math.Float64bits(got), want, math.Float64bits(want))
	}
}

// Rel requires |got-want| <= rel*|want|; equal values (including infinities and NaN) always pass,
// any other NaN or infinity fails.
func Rel(t testing.TB, field string, want, got, rel float64) {
	t.Helper()
	if !near(want, got, rel*math.Abs(want)) {
		t.Errorf("%s: got %v, want %v (rel %g)", field, got, want, rel)
	}
}

// Abs requires |got-want| <= abs; equal values (including infinities and NaN) always pass,
// any other NaN or infinity fails.
func Abs(t testing.TB, field string, want, got, abs float64) {
	t.Helper()
	if !near(want, got, abs) {
		t.Errorf("%s: got %v, want %v (abs %g)", field, got, want, abs)
	}
}

// Throws returns the message when out is {"throws": msg}.
func Throws(out json.RawMessage) (msg string, ok bool) {
	var v struct {
		Throws *string `json:"throws"`
	}
	if json.Unmarshal(out, &v) != nil || v.Throws == nil {
		return "", false
	}
	return *v.Throws, true
}
