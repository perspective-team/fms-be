package jsjson

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/testvec"
)

func check(t *testing.T, v any, out json.RawMessage) {
	t.Helper()
	var want string
	testvec.Decode(t, out, &want)
	got, err := Marshal(v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestVectors(t *testing.T) {
	testvec.Run(t, "jsjson", map[string]testvec.Handler{
		"num": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ X testvec.Num }
			testvec.Decode(t, in, &v)
			check(t, Num(v.X), out)
		},
		"date": func(t *testing.T, in, out json.RawMessage) {
			var v struct {
				ISO *string  `json:"iso"`
				Ms  *float64 `json:"ms"`
			}
			testvec.Decode(t, in, &v)
			if v.ISO == nil {
				check(t, TimeMs(int64(*v.Ms)), out)
				return
			}
			ts, err := time.Parse(time.RFC3339Nano, *v.ISO)
			if err != nil {
				t.Fatal(err)
			}
			check(t, Time(ts), out)
		},
		"str": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ S string }
			testvec.Decode(t, in, &v)
			check(t, v.S, out)
		},
		"object": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ Entries [][2]json.RawMessage }
			testvec.Decode(t, in, &v)
			var o Object[int]
			for _, e := range v.Entries {
				var k string
				var x int
				testvec.Decode(t, e[0], &k)
				testvec.Decode(t, e[1], &x)
				o.Set(k, x)
			}
			check(t, o, out)
		},
		"undefinedField": func(t *testing.T, in, out json.RawMessage) {
			testvec.Decode(t, in, &struct{}{})
			check(t, struct {
				X *string `json:"x,omitempty"`
				Y *string `json:"y"`
			}{}, out)
		},
		"array": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ Xs []json.RawMessage }
			testvec.Decode(t, in, &v)
			xs := make([]any, len(v.Xs))
			for i, raw := range v.Xs {
				if string(raw) == "null" {
					continue // undefined in the TS array
				}
				var n testvec.Num
				testvec.Decode(t, raw, &n)
				xs[i] = Num(n)
			}
			check(t, xs, out)
		},
	})
}

// Values nested in an Object go through the same encoder: no HTML escaping, raw U+2028.
func TestNestedObject(t *testing.T) {
	var o Object[any]
	o.Set("k", "< &>")
	o.Set("1", Time(time.Date(2026, 11, 5, 2, 30, 0, 123456789, time.FixedZone("WITA", 8*3600))))
	o.Set("k", Num(math.Copysign(0, -1)))
	got, err := Marshal(map[string]Object[any]{"o": o})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"o":{"1":"2026-11-04T18:30:00.123Z","k":0}}`
	if string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if !slices.Equal(o.Keys(), []string{"k", "1"}) {
		t.Errorf("Keys = %v", o.Keys())
	}
	if v, ok := o.Get("k"); !ok || v != Num(0) {
		t.Errorf("Get(k) = %v, %v", v, ok)
	}
	got, err = Marshal([]string{"< &>"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "[\"< &>\"]" {
		t.Errorf("got %q", got)
	}
}
