// Package live serves the control room SSE stream /api/stream (A:app/api/stream/route.ts) and its first
// snapshot (initialSnapshot of A:server/modules/units/live.service.ts).
package live

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Event types sent by the stream itself.
const (
	typeSnapshot = "snapshot"
	typeClock    = "clock"
)

// snapshotEvent is `{ type: 'snapshot', data: { units, kpi } }` (route.ts:30). units and kpi are the stored JSON
// (JSON.parse then JSON.stringify of what the worker wrote with JSON.stringify: the same text, compacted).
type snapshotEvent struct {
	Type string       `json:"type"`
	Data snapshotData `json:"data"`
}

type snapshotData struct {
	Units json.RawMessage `json:"units"`
	KPI   json.RawMessage `json:"kpi"`
}

// clockEvent is the clock UiEvent of initialSnapshot (live.service.ts:22).
type clockEvent struct {
	Type string    `json:"type"`
	Data clockData `json:"data"`
}

type clockData struct {
	SimTime string     `json:"simTime"`
	Speed   jsjson.Num `json:"speed"`
	Paused  bool       `json:"paused"`
}

var errBadJSON = errors.New("live: snapshot is not valid JSON")

// snapshot is initialSnapshot rendered as the SSE payloads: the snapshot event, then the clock event when
// sim:clock has a simTime. Any Redis error or unparsable value fails the whole snapshot, like the old Promise.all
// with JSON.parse.
func snapshot(ctx context.Context, rdb redis.Cmdable) ([][]byte, error) {
	pipe := rdb.Pipeline()
	unitsCmd := pipe.Get(ctx, realtime.KeyLiveSnapshot)
	kpiCmd := pipe.Get(ctx, realtime.KeyLiveKpiShift)
	clockCmd := pipe.HGetAll(ctx, realtime.KeySimClock)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	units, err := stored(unitsCmd, "[]")
	if err != nil {
		return nil, err
	}
	kpi, err := stored(kpiCmd, "null")
	if err != nil {
		return nil, err
	}
	snap, err := jsjson.Marshal(snapshotEvent{Type: typeSnapshot, Data: snapshotData{Units: units, KPI: kpi}})
	if err != nil {
		return nil, err
	}
	out := [][]byte{snap}
	b, err := ClockEvent(clockCmd.Val())
	if err != nil {
		return nil, err
	}
	if b != nil {
		out = append(out, b)
	}
	return out, nil
}

// ClockEvent is the clock event of the sim:clock hash, nil when it has no simTime (`speed: Number(speed ?? 1)`,
// `paused: paused === '1'`). The tablet stream sends the same event.
func ClockEvent(clock map[string]string) ([]byte, error) {
	simTime := clock["simTime"]
	if simTime == "" {
		return nil, nil
	}
	speed := 1.0
	if s, ok := clock["speed"]; ok {
		speed = jsNumber(s)
	}
	return jsjson.Marshal(clockEvent{Type: typeClock, Data: clockData{SimTime: simTime, Speed: jsjson.Num(speed), Paused: clock["paused"] == "1"}})
}

// stored is a GET value as JSON; empty or missing gives def (the old `units ? JSON.parse(units) : []`).
func stored(cmd *redis.StringCmd, def string) (json.RawMessage, error) {
	v, err := cmd.Result()
	if errors.Is(err, redis.Nil) || (err == nil && v == "") {
		return json.RawMessage(def), nil
	}
	if err != nil {
		return nil, err
	}
	if !json.Valid([]byte(v)) {
		return nil, errBadJSON
	}
	return json.RawMessage(v), nil
}

var decimalRe = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// jsNumber is JS Number(s) for the speed field: trimmed, "" is 0, decimals and Infinity parse, anything else NaN
// (sent as null).
// shortcut: hex, octal and binary literals give NaN here (JS parses them); the simulator writes a plain number.
func jsNumber(s string) float64 {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return 0
	case s == "Infinity" || s == "+Infinity":
		return math.Inf(1)
	case s == "-Infinity":
		return math.Inf(-1)
	case decimalRe.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64) // out of range gives ±Inf, like JS
		return f
	}
	return math.NaN()
}
