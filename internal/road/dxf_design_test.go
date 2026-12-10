package road

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

// dxf-design.test.ts "design-sample.dxf: 6 garis, 5 titik, elevasi sesuai skrip".
func TestParseDxfDesignSample(t *testing.T) {
	r, err := ParseDxfDesign(readDxf(t, "overlay-design-sample.dxf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Lines) != 6 || len(r.Points) != 5 {
		t.Fatalf("lines %d points %d, want 6 and 5", len(r.Lines), len(r.Points))
	}
	var elev []string
	var closed []bool
	for _, l := range r.Lines {
		elev = append(elev, fmtElev(l.Elev))
		closed = append(closed, l.Closed)
	}
	if want := []string{"300", "290", "280", "270", "260", "null"}; !slices.Equal(elev, want) {
		t.Errorf("line elev = %v, want %v", elev, want)
	}
	if want := []bool{true, true, true, true, true, false}; !slices.Equal(closed, want) {
		t.Errorf("closed = %v", closed)
	}
	if len(r.Lines[5].Coords) != 2 || r.Lines[0].Layer != "BENCH_300" || r.Points[0].Layer != "SURVEY" {
		t.Errorf("line 5 %d coords, layers %q %q", len(r.Lines[5].Coords), r.Lines[0].Layer, r.Points[0].Layer)
	}
	var pz []string
	for _, p := range r.Points {
		pz = append(pz, fmtElev(p.Elev))
	}
	if want := []string{"305.2", "301.5", "295.75", "288.4", "275"}; !slices.Equal(pz, want) {
		t.Errorf("point elev = %v", pz)
	}
}

func fmtElev(e *float64) string {
	if e == nil {
		return "null"
	}
	return fmt.Sprint(*e)
}

// dxf-design.test.ts: only a TEXT is DXF_EMPTY, random text DXF_INVALID, 100001 vertices DXF_TOO_MANY.
func TestParseDxfDesignErrors(t *testing.T) {
	onlyText := "0\nSECTION\n2\nENTITIES\n0\nTEXT\n8\n0\n10\n1\n20\n1\n40\n2\n1\nhalo\n0\nENDSEC\n0\nEOF\n"
	if _, err := ParseDxfDesign(onlyText); !errors.Is(err, ErrDesignEmpty) {
		t.Errorf("only text: %v", err)
	}
	if _, err := ParseDxfDesign("ini bukan file dxf\nsama sekali"); !errors.Is(err, ErrDxfInvalid) {
		t.Errorf("not a dxf: %v", err)
	}
	if _, err := ParseDxfDesign(designCountText("points", DesignMaxVertices+1)); !errors.Is(err, ErrDesignTooMany) {
		t.Errorf("100001 points: %v", err)
	}
}

// Shapes that made dxf-parser loop for ever end here (see the shortcut in dxf_design.go).
func TestParseDxfDesignNoEndlessLoop(t *testing.T) {
	noSeqEnd := "0\nSECTION\n2\nENTITIES\n0\nPOLYLINE\n70\n1\n0\nVERTEX\n10\n1\n20\n1\n0\nVERTEX\n10\n2\n20\n2\n" +
		"0\nPOINT\n10\n5\n20\n5\n0\nENDSEC\n0\nEOF\n"
	r, err := ParseDxfDesign(noSeqEnd)
	if err != nil || len(r.Lines) != 1 || len(r.Points) != 1 || !r.Lines[0].Closed {
		t.Errorf("polyline without SEQEND: %+v %v", r, err)
	}
	stuck := "0\nSECTION\n2\nENTITIES\n0\nLWPOLYLINE\n90\n2\n10\n1\n8\nL\n0\nENDSEC\n0\nEOF\n"
	if _, err := ParseDxfDesign(stuck); !errors.Is(err, ErrDxfInvalid) {
		t.Errorf("lwpolyline X then a layer: %v", err)
	}
}

// designCountText builds the text of a parseDxfDesignCount vector from its spec (same as tools/vectors/cases/dxf.ts).
func designCountText(kind string, n int) string {
	var b strings.Builder
	b.WriteString("0\nSECTION\n2\nENTITIES\n")
	pts := func(n int) {
		for i := range n {
			fmt.Fprintf(&b, "0\nPOINT\n10\n%d\n20\n0\n", i)
		}
	}
	switch kind {
	case "points":
		pts(n)
	case "lwpolyline":
		fmt.Fprintf(&b, "0\nLWPOLYLINE\n90\n%d\n", n)
		for i := range n {
			fmt.Fprintf(&b, "10\n%d\n20\n1\n", i)
		}
	case "points-and-nan":
		pts(n)
		for range 5 {
			b.WriteString("0\nPOINT\n10\nx\n20\n0\n")
		}
	case "closed-lw-and-points":
		b.WriteString("0\nLWPOLYLINE\n90\n3\n70\n1\n10\n0\n20\n0\n10\n1\n20\n0\n10\n1\n20\n1\n")
		pts(n)
	}
	b.WriteString("0\nENDSEC\n0\nEOF\n")
	return b.String()
}

type vecDesignLine struct {
	Layer  string           `json:"layer"`
	Coords [][2]testvec.Num `json:"coords"`
	Elev   *testvec.Num     `json:"elev"`
	Closed bool             `json:"closed"`
}

type vecDesignPoint struct {
	Layer string       `json:"layer"`
	X     testvec.Num  `json:"x"`
	Y     testvec.Num  `json:"y"`
	Elev  *testvec.Num `json:"elev"`
}

type vecDesignError struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
}

var designErrs = map[string]error{"DXF_INVALID": ErrDxfInvalid, "DXF_EMPTY": ErrDesignEmpty, "DXF_TOO_MANY": ErrDesignTooMany}

func sameElev(t *testing.T, field string, want *testvec.Num, got *float64) {
	t.Helper()
	if (want == nil) != (got == nil) {
		t.Errorf("%s = %s, want %v", field, fmtElev(got), want)
		return
	}
	if want != nil {
		testvec.Exact(t, field, float64(*want), *got)
	}
}

// vecParseDxfDesign checks one parseDxfDesign vector: lines and points bit for bit, or the error code.
func vecParseDxfDesign(t *testing.T, in, out json.RawMessage) {
	var v struct {
		Text string `json:"text"`
	}
	testvec.Decode(t, in, &v)
	var want struct {
		Lines  []vecDesignLine  `json:"lines"`
		Points []vecDesignPoint `json:"points"`
		Error  *vecDesignError  `json:"error"`
	}
	testvec.Decode(t, out, &want)
	got, err := ParseDxfDesign(v.Text)
	if want.Error != nil {
		if !errors.Is(err, designErrs[want.Error.Code]) {
			t.Fatalf("err = %v, want %s", err, want.Error.Code)
		}
		return
	}
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(got.Lines) != len(want.Lines) || len(got.Points) != len(want.Points) {
		t.Fatalf("lines %d points %d, want %d and %d", len(got.Lines), len(got.Points), len(want.Lines), len(want.Points))
	}
	for i, w := range want.Lines {
		g := got.Lines[i]
		if g.Layer != w.Layer || g.Closed != w.Closed || len(g.Coords) != len(w.Coords) {
			t.Fatalf("line %d = %q closed %v %d coords, want %q %v %d", i, g.Layer, g.Closed, len(g.Coords), w.Layer, w.Closed, len(w.Coords))
		}
		sameElev(t, "elev", w.Elev, g.Elev)
		for j, c := range w.Coords {
			testvec.Exact(t, "x", float64(c[0]), g.Coords[j][0])
			testvec.Exact(t, "y", float64(c[1]), g.Coords[j][1])
		}
	}
	for i, w := range want.Points {
		g := got.Points[i]
		if g.Layer != w.Layer {
			t.Errorf("point %d layer %q, want %q", i, g.Layer, w.Layer)
		}
		testvec.Exact(t, "x", float64(w.X), g.X)
		testvec.Exact(t, "y", float64(w.Y), g.Y)
		sameElev(t, "elev", w.Elev, g.Elev)
	}
}

// vecParseDxfDesignCount checks a vertex limit vector: the counts, or the error code.
func vecParseDxfDesignCount(t *testing.T, in, out json.RawMessage) {
	var v struct {
		Kind string `json:"kind"`
		N    int    `json:"n"`
	}
	testvec.Decode(t, in, &v)
	var want struct {
		Lines  int `json:"lines"`
		Points int `json:"points"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	testvec.Decode(t, out, &want)
	got, err := ParseDxfDesign(designCountText(v.Kind, v.N))
	if want.Error != nil {
		if !errors.Is(err, designErrs[want.Error.Code]) {
			t.Fatalf("err = %v, want %s", err, want.Error.Code)
		}
		return
	}
	if err != nil || len(got.Lines) != want.Lines || len(got.Points) != want.Points {
		t.Fatalf("lines %d points %d err %v, want %d and %d", len(got.Lines), len(got.Points), err, want.Lines, want.Points)
	}
}
