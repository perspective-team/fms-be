package realtime

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/testvec"
)

type messageIn struct {
	Raw string `json:"raw"`
}

type messageOut struct {
	OK   bool            `json:"ok"`
	Data json.RawMessage `json:"data"`
	TSMs *testvec.Num    `json:"tsMs"`
}

func TestMessageVectors(t *testing.T) {
	testvec.Run(t, "messages", map[string]func(*testing.T, json.RawMessage, json.RawMessage){
		"telemetry": func(t *testing.T, in, out json.RawMessage) {
			raw, want := decodeMessageCase(t, in, out)
			got, err := ParseTelemetry(raw)
			checkMessage(t, want, err, got, got.TSMs)
		},
		"ops": func(t *testing.T, in, out json.RawMessage) {
			raw, want := decodeMessageCase(t, in, out)
			got, err := ParseOps(raw)
			var ms int64
			if err == nil {
				ms = got.TSMs()
				var typ struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal(want.Data, &typ) // a failed case has no data; checkMessage reports that
				if want.OK && typ.Type != got.OpsType() {
					t.Errorf("OpsType %q, want %q", got.OpsType(), typ.Type)
				}
			}
			checkMessage(t, want, err, got, ms)
		},
		"workerCommand": func(t *testing.T, in, out json.RawMessage) {
			raw, want := decodeMessageCase(t, in, out)
			got, err := ParseWorkerCommand(raw)
			checkMessage(t, want, err, got, 0)
		},
		"simCommand": vecSimCommand,
		"enums": func(t *testing.T, in, out json.RawMessage) {
			testvec.Decode(t, in, &struct{}{})
			var want struct {
				OrderKinds      []string `json:"ORDER_KINDS"`
				UnitAssignKinds []string `json:"UNIT_ASSIGN_KINDS"`
			}
			testvec.Decode(t, out, &want)
			if !slices.Equal(mining.OrderKinds, want.OrderKinds) || !slices.Equal(mining.UnitAssignKinds, want.UnitAssignKinds) {
				t.Errorf("got %v %v, want %v %v", mining.OrderKinds, mining.UnitAssignKinds, want.OrderKinds, want.UnitAssignKinds)
			}
		},
	})
}

// vecSimCommand: the Go command types, filled from the case input and encoded like PublishSim, give the exact text
// of the old sendSim (simCommandSchema.parse + JSON.stringify). Rejected cases are order kinds outside ORDER_KINDS:
// the Go side builds kinds from its own constants, so the check is that the enum agrees.
func vecSimCommand(t *testing.T, in, out json.RawMessage) {
	var i messageIn
	var want struct {
		OK   bool   `json:"ok"`
		JSON string `json:"json"`
	}
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	var head struct {
		Cmd  string `json:"cmd"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(i.Raw), &head); err != nil {
		t.Fatal(err)
	}
	var cmd any
	switch head.Cmd {
	case SimCmdOrder:
		if ok := slices.Contains(mining.OrderKinds, head.Kind); ok != want.OK {
			t.Fatalf("kind %q in OrderKinds = %v, zod ok = %v", head.Kind, ok, want.OK)
		}
		cmd = &SimOrder{}
	case SimCmdCancelOrder:
		cmd = &SimCancelOrder{}
	default:
		t.Fatalf("no Go type for cmd %q", head.Cmd)
	}
	if !want.OK {
		return
	}
	if err := json.Unmarshal([]byte(i.Raw), cmd); err != nil {
		t.Fatal(err)
	}
	got, err := jsjson.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want.JSON {
		t.Errorf("got  %s\nwant %s", got, want.JSON)
	}
}

func decodeMessageCase(t *testing.T, in, out json.RawMessage) ([]byte, messageOut) {
	t.Helper()
	var i messageIn
	var want messageOut
	testvec.Decode(t, in, &i)
	testvec.Decode(t, out, &want)
	return []byte(i.Raw), want
}

// checkMessage compares ok-ness, then the parsed value (json.Marshal of the Go struct against the zod
// output, numbers compared as float64 bits) and Date.parse(ts).
func checkMessage(t *testing.T, want messageOut, err error, got any, tsMs int64) {
	t.Helper()
	if want.OK != (err == nil) {
		t.Fatalf("ok: got err %v, want ok=%v", err, want.OK)
	}
	if !want.OK {
		return
	}
	b, mErr := json.Marshal(got)
	if mErr != nil {
		t.Fatal(mErr)
	}
	if !jsonEqual(t, decodeNumbers(t, want.Data), decodeNumbers(t, b)) {
		t.Errorf("data:\n got %s\nwant %s", b, want.Data)
	}
	if want.TSMs != nil {
		testvec.Exact(t, "tsMs", float64(*want.TSMs), float64(tsMs))
	}
}

func decodeNumbers(t *testing.T, b []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

// jsonEqual is deep equality where numbers compare as float64 bits and the exporter's "-0" string
// stands for the number -0 (JSON cannot carry it).
func jsonEqual(t *testing.T, want, got any) bool {
	t.Helper()
	switch w := want.(type) {
	case json.Number:
		g, ok := got.(json.Number)
		return ok && sameNumber(t, w, g)
	case string:
		if g, ok := got.(json.Number); ok && w == "-0" {
			return sameNumber(t, json.Number("-0"), g)
		}
		g, ok := got.(string)
		return ok && g == w
	case map[string]any:
		g, ok := got.(map[string]any)
		return ok && jsonObjectEqual(t, w, g)
	case []any:
		g, ok := got.([]any)
		return ok && len(g) == len(w) && jsonArrayEqual(t, w, g)
	default:
		return want == got
	}
}

func jsonObjectEqual(t *testing.T, want, got map[string]any) bool {
	t.Helper()
	if len(want) != len(got) {
		return false
	}
	for k, wv := range want {
		gv, has := got[k]
		if !has || !jsonEqual(t, wv, gv) {
			return false
		}
	}
	return true
}

func jsonArrayEqual(t *testing.T, want, got []any) bool {
	t.Helper()
	for i := range want {
		if !jsonEqual(t, want[i], got[i]) {
			return false
		}
	}
	return true
}

func sameNumber(t *testing.T, a, b json.Number) bool {
	t.Helper()
	x, errA := a.Float64()
	y, errB := b.Float64()
	if errA != nil || errB != nil {
		t.Fatalf("numbers %s %s: %v %v", a, b, errA, errB)
	}
	return math.Float64bits(x) == math.Float64bits(y)
}

// Bad input never panics and always returns an error (plan Review Focus).
func TestMessageBadInputNoPanic(t *testing.T) {
	for _, raw := range []string{"", "null", "nul", "[]", "{}", `{"type":"nope","ts":"2026-11-07T02:00:00Z","actor":"a"}`, "\x00", "{\"v\":1e999}"} {
		if _, err := ParseTelemetry([]byte(raw)); err == nil {
			t.Errorf("ParseTelemetry(%q): no error", raw)
		}
		if _, err := ParseOps([]byte(raw)); err == nil {
			t.Errorf("ParseOps(%q): no error", raw)
		}
		if _, err := ParseWorkerCommand([]byte(raw)); err == nil {
			t.Errorf("ParseWorkerCommand(%q): no error", raw)
		}
	}
	if _, err := ParseTelemetry(nil); err == nil {
		t.Error("ParseTelemetry(nil): no error")
	}
}
