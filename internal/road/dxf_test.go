package road

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

const dxfDataDir = "../../parity/cases/data/"

func readDxf(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(dxfDataDir + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func str(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// dxf-import.test.ts "mini.dxf: 2 rambu + 1 STA, polyline dilewati, teks terdekat <= 10 m".
func TestParseDxfMini(t *testing.T) {
	r, err := ParseDxf(readDxf(t, "mini.dxf"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1 (the LWPOLYLINE)", r.Skipped)
	}
	var signs, stas int
	byBlock := map[string]DxfCandidate{}
	var sta DxfCandidate
	for _, c := range r.Candidates {
		switch c.Kind {
		case DxfKindSign:
			signs++
			byBlock[str(c.Block)] = c
		case DxfKindSta:
			stas++
			sta = c
		}
	}
	if signs != 2 || stas != 1 {
		t.Fatalf("signs %d stas %d, want 2 and 1", signs, stas)
	}
	speed := byBlock["RAMBU_BATAS_KECEPATAN"]
	if speed.X != 500000 || speed.Y != 9930000 || str(speed.Text) != "20" {
		t.Errorf("speed sign = %+v text %s", speed, str(speed.Text))
	}
	if c := byBlock["LOGO_PT"]; c.Text != nil {
		t.Errorf("LOGO_PT text = %q, want none (100 m from the nearest text)", *c.Text)
	}
	// MTEXT {\fArial;Awas\Plongsor} 3 m from the POINT: format code dropped, \P a space
	if str(sta.Text) != "Awas longsor" {
		t.Errorf("STA text = %q", str(sta.Text))
	}
}

// dxf-import.test.ts "bukan DXF: DXF_INVALID; tanpa INSERT/POINT: DXF_EMPTY". An empty file is DXF_INVALID too (the old
// package throws "Empty file").
func TestParseDxfErrors(t *testing.T) {
	onlyLine := "0\nSECTION\n2\nENTITIES\n0\nLINE\n8\n0\n10\n1\n20\n1\n11\n2\n21\n2\n0\nENDSEC\n0\nEOF\n"
	for _, c := range []struct {
		name, text string
		want       error
	}{
		{"not a dxf", "ini bukan file dxf\nsama sekali", ErrDxfInvalid},
		{"empty", "", ErrDxfInvalid},
		{"only a line", onlyLine, ErrDxfEmpty},
		{"no EOF group", "0\nSECTION\n2\nENTITIES\n0\nPOINT\n10\n1\n20\n2\n0\nENDSEC\n", ErrDxfInvalid},
	} {
		if _, err := ParseDxf(c.text); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}

// 500 candidates pass, 501 are too many.
func TestParseDxfLimit(t *testing.T) {
	build := func(n int) string {
		var b strings.Builder
		b.WriteString("0\nSECTION\n2\nENTITIES\n")
		for range n {
			b.WriteString("0\nPOINT\n10\n1\n20\n2\n")
		}
		b.WriteString("0\nENDSEC\n0\nEOF\n")
		return b.String()
	}
	if r, err := ParseDxf(build(dxfMaxCandidates)); err != nil || len(r.Candidates) != dxfMaxCandidates {
		t.Errorf("500: %d candidates, err %v", len(r.Candidates), err)
	}
	if _, err := ParseDxf(build(dxfMaxCandidates + 1)); !errors.Is(err, ErrDxfTooMany) {
		t.Errorf("501: err = %v, want ErrDxfTooMany", err)
	}
}

// The sample of the old repo (trimmed to the entities that matter): 12 signs and 2 STA, the polyline skipped,
// UTM 50S coordinates, speed texts 30 and 20 (dxf-import.test.ts "contoh DXF untuk Abel").
func TestParseDxfSample(t *testing.T) {
	r, err := ParseDxf(readDxf(t, "dxf-near-site.dxf"))
	if err != nil {
		t.Fatal(err)
	}
	var signs, stas int
	var speeds []string
	for _, c := range r.Candidates {
		if c.X <= 400_000 || c.X >= 700_000 || c.Y <= 9_900_000 || c.Y >= 10_000_000 {
			t.Errorf("candidate outside the UTM 50S band: %+v", c)
		}
		if c.Kind == DxfKindSign {
			signs++
		} else {
			stas++
		}
		if str(c.Block) == "RAMBU_BATAS_KECEPATAN" {
			speeds = append(speeds, str(c.Text))
		}
	}
	if signs != 12 || stas != 2 || r.Skipped != 1 {
		t.Errorf("signs %d stas %d skipped %d, want 12 2 1", signs, stas, r.Skipped)
	}
	if len(speeds) != 2 || speeds[0] != "30" || speeds[1] != "20" {
		t.Errorf("speed texts = %v, want [30 20]", speeds)
	}
}

// dxf-import.test.ts "guessSignType dari nama blok".
func TestGuessSignType(t *testing.T) {
	for block, want := range map[string]string{
		"RAMBU_BATAS_KECEPATAN":   "speed_limit",
		"rambu_tikungan":          "sharp_curve",
		"RAMBU_STOP":              "stop",
		"RAMBU_DILARANG_MENYALIP": "no_overtaking",
		"LOGO_PT":                 "",
	} {
		if got, _ := GuessSignType(block); got != want {
			t.Errorf("GuessSignType(%q) = %q, want %q", block, got, want)
		}
	}
}

// ---------------------------------------------------------------- vectors

type vecCandidate struct {
	Kind  string      `json:"kind"`
	Block *string     `json:"block"`
	X     testvec.Num `json:"x"`
	Y     testvec.Num `json:"y"`
	Text  *string     `json:"text"`
}

type vecParsed struct {
	Candidates []vecCandidate `json:"candidates"`
	Skipped    int            `json:"skipped"`
	Error      *struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	} `json:"error"`
}

func samePtr(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// Vectors of the old parseDxf over dxf-parser 1.1.2. Coordinates are compared bit for bit: both sides only read
// numbers and take hypot.
func TestDxfVectors(t *testing.T) {
	testvec.Run(t, "dxf", map[string]testvec.Handler{
		"parseDxfDesign":      vecParseDxfDesign,
		"parseDxfDesignCount": vecParseDxfDesignCount,
		"parseDxf": func(t *testing.T, in, out json.RawMessage) {
			var v struct {
				Text string `json:"text"`
			}
			testvec.Decode(t, in, &v)
			var want vecParsed
			testvec.Decode(t, out, &want)
			got, err := ParseDxf(v.Text)
			if want.Error != nil {
				wantErr := map[string]error{"DXF_INVALID": ErrDxfInvalid, "DXF_EMPTY": ErrDxfEmpty, "DXF_TOO_MANY": ErrDxfTooMany}[want.Error.Code]
				if !errors.Is(err, wantErr) {
					t.Fatalf("err = %v, want %v (%s)", err, wantErr, want.Error.Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if got.Skipped != want.Skipped || len(got.Candidates) != len(want.Candidates) {
				t.Fatalf("skipped %d candidates %d, want %d and %d", got.Skipped, len(got.Candidates), want.Skipped, len(want.Candidates))
			}
			for i, w := range want.Candidates {
				g := got.Candidates[i]
				if g.Kind != w.Kind || !samePtr(g.Block, w.Block) || !samePtr(g.Text, w.Text) {
					t.Errorf("candidate %d = %s %s %s, want %s %s %s", i, g.Kind, str(g.Block), str(g.Text), w.Kind, str(w.Block), str(w.Text))
				}
				testvec.Exact(t, "x", float64(w.X), g.X)
				testvec.Exact(t, "y", float64(w.Y), g.Y)
			}
		},
		"guessSignType": func(t *testing.T, in, out json.RawMessage) {
			var v struct {
				Block string `json:"block"`
			}
			testvec.Decode(t, in, &v)
			var want *string
			testvec.Decode(t, out, &want)
			got, ok := GuessSignType(v.Block)
			if (want != nil) != ok || (ok && got != *want) {
				t.Errorf("GuessSignType(%q) = %q %v, want %s", v.Block, got, ok, str(want))
			}
		},
	})
}
