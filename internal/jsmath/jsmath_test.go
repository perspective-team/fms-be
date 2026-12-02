package jsmath

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func decode(t *testing.T, raw json.RawMessage, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func TestVectors(t *testing.T) {
	testvec.Run(t, "jsmath", map[string]func(*testing.T, json.RawMessage, json.RawMessage){
		"round": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ X testvec.Num }
			var want testvec.Num
			decode(t, in, &i)
			decode(t, out, &want)
			testvec.Exact(t, "round", float64(want), Round(float64(i.X)))
		},
		"toFixed": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				X      testvec.Num
				Digits int
			}
			var want string
			decode(t, in, &i)
			decode(t, out, &want)
			if got := ToFixed(float64(i.X), i.Digits); got != want {
				t.Errorf("toFixed: got %q, want %q", got, want)
			}
		},
		"hypot": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ A, B testvec.Num }
			var want testvec.Num
			decode(t, in, &i)
			decode(t, out, &want)
			testvec.Exact(t, "hypot", float64(want), Hypot(float64(i.A), float64(i.B)))
		},
	})
}
