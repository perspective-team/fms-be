package jsmath

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, "jsmath", map[string]func(*testing.T, json.RawMessage, json.RawMessage){
		"round": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ X testvec.Num }
			var want testvec.Num
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			testvec.Exact(t, "round", float64(want), Round(float64(i.X)))
		},
		// a and b come from the decoded JSON, so the compiler cannot fold the product.
		"roundProduct": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ A, B testvec.Num }
			var want testvec.Num
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			testvec.Exact(t, "roundProduct", float64(want), Round(float64(i.A)*float64(i.B)))
		},
		"toFixed": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				X      testvec.Num
				Digits int
			}
			var want string
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			if got := ToFixed(float64(i.X), i.Digits); got != want {
				t.Errorf("toFixed: got %q, want %q", got, want)
			}
		},
		"hypot": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ A, B testvec.Num }
			var want testvec.Num
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			testvec.Exact(t, "hypot", float64(want), Hypot(float64(i.A), float64(i.B)))
		},
		"exp": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ X testvec.Num }
			var want testvec.Num
			testvec.Decode(t, in, &i)
			testvec.Decode(t, out, &want)
			testvec.Exact(t, "exp", float64(want), Exp(float64(i.X)))
		},
	})
}

func TestToFixedPanicsOutsideRange(t *testing.T) {
	for _, digits := range []int{-1, 101} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("ToFixed(1, %d) did not panic", digits)
				}
			}()
			ToFixed(1, digits)
		}()
	}
	for _, digits := range []int{0, 100} {
		ToFixed(1, digits) // edges are valid in JS
	}
}
