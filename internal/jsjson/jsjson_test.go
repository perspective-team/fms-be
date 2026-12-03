package jsjson

import (
	"encoding/json"
	"math"
	"reflect"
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

// nestedEvent mirrors the literal in cases/jsjson.ts "nested object time".
type nestedEvent struct {
	Type string     `json:"type"`
	Data nestedData `json:"data"`
}

type nestedData struct {
	At    Time                `json:"at"`
	Units Object[nestedPoint] `json:"units"`
	Inner Object[int]         `json:"inner"`
	Note  string              `json:"note"`
}

type nestedPoint struct {
	At Time `json:"at"`
	V  Num  `json:"v"`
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
		"nested": func(t *testing.T, in, out json.RawMessage) {
			var v struct{ Ms int64 }
			testvec.Decode(t, in, &v)
			var units Object[nestedPoint]
			units.Set("DT-02", nestedPoint{At: TimeMs(v.Ms + 1000), V: Num(math.Copysign(0, -1))})
			units.Set("7", nestedPoint{At: TimeMs(v.Ms), V: 1.5})
			var inner Object[int]
			inner.Set("b", 2)
			inner.Set("3", 1)
			check(t, nestedEvent{Type: "kpi", Data: nestedData{
				At: TimeMs(v.Ms), Units: units, Inner: inner, Note: "<" + lineSep + ">",
			}}, out)
		},
	})
}

func TestNestedEventTypeIsSafe(t *testing.T) {
	CheckType(t, reflect.TypeFor[nestedEvent]())
}

func TestObjectSetGetKeys(t *testing.T) {
	var o Object[Num]
	o.Set("k", 1)
	o.Set("1", 2)
	o.Set("k", 3) // keeps its first position
	if !slices.Equal(o.Keys(), []string{"k", "1"}) {
		t.Errorf("Keys = %v", o.Keys())
	}
	if v, ok := o.Get("k"); !ok || v != 3 {
		t.Errorf("Get(k) = %v, %v", v, ok)
	}
	if _, ok := o.Get("x"); ok {
		t.Error("Get(x) found a missing key")
	}
	var empty Object[Num]
	got, err := Marshal(empty)
	if err != nil || string(got) != "{}" {
		t.Errorf("empty Object = %s, %v", got, err)
	}
}

// Time from a DB timestamp with microseconds in another zone: UTC, floored to the millisecond.
func TestTimeMicroseconds(t *testing.T) {
	ts := time.Date(2026, 11, 5, 10, 30, 0, 123999999, time.FixedZone("WITA", 8*3600))
	got, err := Marshal(Time(ts))
	if err != nil || string(got) != `"2026-11-05T02:30:00.123Z"` {
		t.Errorf("got %s, %v", got, err)
	}
	if iso := ISO(ts); iso != "2026-11-05T02:30:00.123Z" {
		t.Errorf("ISO = %s", iso)
	}
}

// Object decodes in text order (JSON.parse), so a round trip keeps the bytes; null leaves it empty.
func TestObjectUnmarshalKeepsOrder(t *testing.T) {
	const in = `{"5":1,"fatigue":2,"drowsy":3}`
	var o Object[int]
	if err := json.Unmarshal([]byte(in), &o); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(o.Keys(), []string{"5", "fatigue", "drowsy"}) {
		t.Errorf("Keys = %v", o.Keys())
	}
	if got, err := Marshal(o); err != nil || string(got) != in {
		t.Errorf("round trip = %s, %v", got, err)
	}
	if err := json.Unmarshal([]byte(`null`), &o); err != nil || len(o.Keys()) != 0 {
		t.Errorf("null: %v %v", o.Keys(), err)
	}
	if err := json.Unmarshal([]byte(`[1]`), &o); err == nil {
		t.Error("array accepted")
	}
}
