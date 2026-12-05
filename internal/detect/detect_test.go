package detect

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// Every float in these vectors is compared bit for bit (testvec.Exact policy): the detectors only add,
// divide and round, in the same order as the TS.
func TestVectors(t *testing.T) {
	var zones map[string]*ZoneRef
	testvec.Fixture(t, "detectors", "zones", &zones)
	var def CycleRules
	testvec.Fixture(t, "detectors", "DEFAULT_CYCLE_RULES", &def)
	if def != DefaultCycleRules {
		t.Errorf("DefaultCycleRules = %+v, want %+v", DefaultCycleRules, def)
	}
	testvec.Run(t, "detectors", map[string]testvec.Handler{
		"overspeed":    vecOverspeed,
		"idle":         vecIdle,
		"cycle":        func(t *testing.T, in, out json.RawMessage) { vecCycle(t, zones, in, out) },
		"cycleRestore": func(t *testing.T, in, out json.RawMessage) { vecCycleRestore(t, zones, in, out) },
	})
}

type speedIn struct {
	TS       int64       `json:"ts"`
	SpeedKmh testvec.Num `json:"speedKmh"`
	LimitKmh testvec.Num `json:"limitKmh"`
	LimitRef *string     `json:"limitRef"`
	Lon      testvec.Num `json:"lon"`
	Lat      testvec.Num `json:"lat"`
}

func vecOverspeed(t *testing.T, in, out json.RawMessage) {
	var v struct {
		Rules *mining.OverspeedRules `json:"rules"`
		Ops   []struct {
			Update *speedIn `json:"update"`
			Close  *int64   `json:"close"`
		} `json:"ops"`
	}
	testvec.Decode(t, in, &v)
	r := mining.DefaultOverspeedRules
	if v.Rules != nil {
		r = *v.Rules
	}
	d := NewOverspeed(r)
	var got []any
	for _, op := range v.Ops {
		var ev *OverspeedEvent
		if op.Close != nil {
			ev = d.Close(*op.Close)
		} else {
			u := op.Update
			ev = d.Update(SpeedSample{
				TS: u.TS, SpeedKmh: float64(u.SpeedKmh), LimitKmh: float64(u.LimitKmh), LimitRef: u.LimitRef,
				Lon: float64(u.Lon), Lat: float64(u.Lat),
			})
		}
		got = append(got, map[string]any{"ret": ev, "active": d.Active()})
	}
	match(t, out, got)
}

func vecIdle(t *testing.T, in, out json.RawMessage) {
	var v struct {
		Rules   *IdleRules `json:"rules"`
		Samples []struct {
			TS       int64       `json:"ts"`
			SpeedKmh testvec.Num `json:"speedKmh"`
			Ignition bool        `json:"ignition"`
			Excluded bool        `json:"excluded"`
		} `json:"samples"`
	}
	testvec.Decode(t, in, &v)
	r := DefaultIdleRules
	if v.Rules != nil {
		r = *v.Rules
	}
	d := NewIdle(r)
	var got []any
	for _, s := range v.Samples {
		sig := d.Update(IdleSample{TS: s.TS, SpeedKmh: float64(s.SpeedKmh), Ignition: s.Ignition, Excluded: s.Excluded})
		got = append(got, map[string]any{"ret": sig, "idleSince": d.IdleSince()})
	}
	match(t, out, got)
}

type cycleIn struct {
	Rules   *CycleRules     `json:"rules"`
	Restore json.RawMessage `json:"restore"`
	At      int             `json:"at"`
	Samples []struct {
		TS            int64        `json:"ts"`
		SpeedKmh      testvec.Num  `json:"speedKmh"`
		StepM         testvec.Num  `json:"stepM"`
		LoadZone      string       `json:"loadZone"`
		DumpZone      string       `json:"dumpZone"`
		LoadQueueZone string       `json:"loadQueueZone"`
		DumpQueueZone string       `json:"dumpQueueZone"`
		AtLoader      bool         `json:"atLoader"`
		AtDumpPoint   bool         `json:"atDumpPoint"`
		Payload       *testvec.Num `json:"payload"`
		OffDuty       bool         `json:"offDuty"`
	} `json:"samples"`
}

func (v cycleIn) rules() CycleRules {
	if v.Rules != nil {
		return *v.Rules
	}
	return DefaultCycleRules
}

func (v cycleIn) samples(zones map[string]*ZoneRef) []CycleSample {
	var list []CycleSample
	for _, s := range v.Samples {
		cs := CycleSample{
			TS: s.TS, SpeedKmh: float64(s.SpeedKmh), StepM: float64(s.StepM),
			LoadZone: zones[s.LoadZone], DumpZone: zones[s.DumpZone],
			LoadQueueZone: zones[s.LoadQueueZone], DumpQueueZone: zones[s.DumpQueueZone],
			AtLoader: s.AtLoader, AtDumpPoint: s.AtDumpPoint, OffDuty: s.OffDuty,
		}
		if s.Payload != nil {
			p := float64(*s.Payload)
			cs.Payload = &p
		}
		list = append(list, cs)
	}
	return list
}

func run(c *Cycle, samples []CycleSample) []any {
	var steps []any
	for _, s := range samples {
		o := c.Update(s)
		steps = append(steps, []any{o, c.Activity, c.Loaded})
	}
	return steps
}

func vecCycle(t *testing.T, zones map[string]*ZoneRef, in, out json.RawMessage) {
	var v cycleIn
	testvec.Decode(t, in, &v)
	c := NewCycle(v.rules())
	if len(v.Restore) > 0 && string(v.Restore) != "null" {
		var st CycleState
		if err := json.Unmarshal(v.Restore, &st); err != nil {
			t.Fatalf("restore: %v", err)
		}
		c.Restore(st)
	}
	steps := run(c, v.samples(zones))
	var want struct {
		Steps    json.RawMessage `json:"steps"`
		Snapshot json.RawMessage `json:"snapshot"`
	}
	testvec.Decode(t, out, &want)
	match(t, want.Steps, steps)
	matchState(t, want.Snapshot, c.Snapshot())
}

func vecCycleRestore(t *testing.T, zones map[string]*ZoneRef, in, out json.RawMessage) {
	var v cycleIn
	testvec.Decode(t, in, &v)
	samples := v.samples(zones)
	first := NewCycle(v.rules())
	steps := run(first, samples[:v.At])
	mid := first.Snapshot()
	b, err := json.Marshal(mid)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var st CycleState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	second := NewCycle(v.rules())
	second.Restore(st)
	steps = append(steps, run(second, samples[v.At:])...)
	var want struct {
		Mid      json.RawMessage `json:"mid"`
		Steps    json.RawMessage `json:"steps"`
		Snapshot json.RawMessage `json:"snapshot"`
	}
	testvec.Decode(t, out, &want)
	matchState(t, want.Mid, mid)
	match(t, want.Steps, steps)
	matchState(t, want.Snapshot, second.Snapshot())
}

// matchState compares a snapshot field by field. Zone objects are decoded into ZoneRef on the TS side
// first: TS writes an absent and a null loaderUnitId (or paired false) differently, Go cannot.
// It also checks the key order, which is the order of the TS class fields.
func matchState(t *testing.T, raw json.RawMessage, got CycleState) {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, k := range []string{"inLoad", "inDump", "loadZone"} {
		var z *ZoneRef
		if err := json.Unmarshal(m[k], &z); err != nil {
			t.Fatalf("snapshot %s: %v", k, err)
		}
		m[k] = mustJSON(t, jsv(reflect.ValueOf(z)))
	}
	match(t, mustJSON(t, m), got)
	if want, have := keys(t, raw), tags(reflect.TypeFor[CycleState]()); !slices.Equal(want, have) {
		t.Errorf("snapshot keys\n got  %v\n want %v", have, want)
	}
}

func keys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var ks []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		ks = append(ks, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return ks
}

func tags(rt reflect.Type) []string {
	var ks []string
	for i := range rt.NumField() {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		ks = append(ks, name)
	}
	return ks
}

// match compares got with the exporter's JSON after both are decoded and re-encoded the same way.
func match(t *testing.T, want json.RawMessage, got any) {
	t.Helper()
	if w, g := canon(t, want), canon(t, mustJSON(t, jsv(reflect.ValueOf(got)))); w != g {
		t.Errorf("got  %s\nwant %s", g, w)
	}
}

func canon(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("canon %s: %v", raw, err)
	}
	return string(mustJSON(t, v))
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// jsv turns a Go value into what tools/vectors/export.ts writes: NaN, Infinity and -0 as strings,
// structs as objects keyed by their json tag (omitempty drops zero values).
func jsv(v reflect.Value) any {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return jsv(v.Elem())
	case reflect.Float64:
		return jsnum(v.Float())
	case reflect.Int64, reflect.Int:
		return float64(v.Int())
	case reflect.Slice, reflect.Array:
		l := make([]any, v.Len())
		for i := range l {
			l[i] = jsv(v.Index(i))
		}
		return l
	case reflect.Map:
		m := map[string]any{}
		for it := v.MapRange(); it.Next(); {
			m[it.Key().String()] = jsv(it.Value())
		}
		return m
	case reflect.Struct:
		m := map[string]any{}
		for i := range v.NumField() {
			name, opts, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			if opts == "omitempty" && v.Field(i).IsZero() {
				continue
			}
			m[name] = jsv(v.Field(i))
		}
		return m
	default:
		return v.Interface()
	}
}

func jsnum(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0 && math.Signbit(f):
		return "-0"
	}
	return f
}
