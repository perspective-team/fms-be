package interp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Point is an XY in the snapshot JSON ({x, y}).
type Point struct {
	X jsjson.Num `json:"x"`
	Y jsjson.Num `json:"y"`
}

func pointOf(p geo.XY) Point { return Point{jsjson.Num(p.X), jsjson.Num(p.Y)} }
func (p Point) xy() geo.XY   { return geo.XY{X: float64(p.X), Y: float64(p.Y)} }

// ZoneVisit is the time a zone was entered and the top speed inside it.
type ZoneVisit struct {
	EnteredAt int64      `json:"enteredAt"`
	MaxSpeed  jsjson.Num `json:"maxSpeed"`
}

// ZoneEntry is one zone the unit is in; it marshals as the Map entry [id, {enteredAt, maxSpeed}].
type ZoneEntry struct {
	ID    string
	Visit ZoneVisit
}

// MarshalJSON implements json.Marshaler.
func (z ZoneEntry) MarshalJSON() ([]byte, error) { return jsjson.Marshal([2]any{z.ID, z.Visit}) }

// UnmarshalJSON implements json.Unmarshaler.
func (z *ZoneEntry) UnmarshalJSON(b []byte) error {
	return unmarshalPair(b, &z.ID, &z.Visit)
}

// LoaderPos is an excavator position; it marshals as the Map entry [id, {x, y}].
type LoaderPos struct {
	ID string
	XY geo.XY
}

// MarshalJSON implements json.Marshaler.
func (l LoaderPos) MarshalJSON() ([]byte, error) { return jsjson.Marshal([2]any{l.ID, pointOf(l.XY)}) }

// UnmarshalJSON implements json.Unmarshaler.
func (l *LoaderPos) UnmarshalJSON(b []byte) error {
	var p Point
	if err := unmarshalPair(b, &l.ID, &p); err != nil {
		return err
	}
	l.XY = p.xy()
	return nil
}

// mapEntryLen: a Map entry spreads to [key, value].
const mapEntryLen = 2

func unmarshalPair(b []byte, key *string, val any) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil {
		return err
	}
	if len(pair) != mapEntryLen {
		return fmt.Errorf("interp: map entry has %d elements, want 2", len(pair))
	}
	if err := json.Unmarshal(pair[0], key); err != nil {
		return err
	}
	return json.Unmarshal(pair[1], val)
}

// UnitState is one unit in the snapshot (D:interpreter.ts snapshot()). Overspeed and idle detector
// state is not included, like the TS.
type UnitState struct {
	LastTs     int64             `json:"lastTs"`
	LastXY     *Point            `json:"lastXY"`
	LastTotal  *jsjson.Num       `json:"lastTotal"`
	Zones      []ZoneEntry       `json:"zones"`
	Cycle      detect.CycleState `json:"cycle"`
	InLoadArea bool              `json:"inLoadArea"`
}

// State is the compact state restored after a worker restart (D:interpreter.ts:483).
type State struct {
	Units     jsjson.Object[UnitState] `json:"units"`
	LoaderPos []LoaderPos              `json:"loaderPos"`
}

// UnmarshalJSON reads units in their JSON key order (Object.entries order of the TS restore).
func (s *State) UnmarshalJSON(b []byte) error {
	var raw struct {
		Units     json.RawMessage `json:"units"`
		LoaderPos []LoaderPos     `json:"loaderPos"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*s = State{LoaderPos: raw.LoaderPos}
	if len(raw.Units) == 0 || string(raw.Units) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw.Units))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.Join(errors.New("interp: units is not an object"), err)
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		var u UnitState
		if err := dec.Decode(&u); err != nil {
			return err
		}
		s.Units.Set(tok.(string), u) //nolint:forcetypeassert // object keys are always strings
	}
	return nil
}

// Snapshot returns the state to persist.
func (it *Interpreter) Snapshot() State {
	s := State{LoaderPos: make([]LoaderPos, 0, len(it.loaderOrder))}
	for _, id := range it.unitOrder {
		r := it.units[id]
		u := UnitState{
			LastTs:     r.lastTs,
			Zones:      make([]ZoneEntry, len(r.zones)),
			Cycle:      r.cycle.Snapshot(),
			InLoadArea: r.inLoadArea,
		}
		if r.lastXY != nil {
			u.LastXY = ptr(pointOf(*r.lastXY))
		}
		if r.lastTotal != nil {
			u.LastTotal = ptr(jsjson.Num(*r.lastTotal))
		}
		for i, z := range r.zones {
			u.Zones[i] = ZoneEntry{z.id, ZoneVisit{z.enteredAt, jsjson.Num(z.maxSpeed)}}
		}
		s.Units.Set(id, u)
	}
	for _, id := range it.loaderOrder {
		s.LoaderPos = append(s.LoaderPos, LoaderPos{id, it.loaderPos[id]})
	}
	return s
}

// Restore loads a snapshot, merging into the units and loader positions already known. The cycle
// tracker restores into the unit's tracker, which is fresh after a restart (the only caller).
func (it *Interpreter) Restore(s State) {
	for _, id := range s.Units.Keys() {
		raw, _ := s.Units.Get(id)
		r := it.rt(id)
		r.lastTs = raw.LastTs
		r.lastXY = nil
		if raw.LastXY != nil {
			r.lastXY = ptr(raw.LastXY.xy())
		}
		r.lastTotal = nil
		if raw.LastTotal != nil {
			r.lastTotal = ptr(float64(*raw.LastTotal))
		}
		r.zones = make([]zoneVisit, len(raw.Zones))
		for i, z := range raw.Zones {
			r.zones[i] = zoneVisit{z.ID, z.Visit.EnteredAt, float64(z.Visit.MaxSpeed)}
		}
		r.cycle.Restore(raw.Cycle)
		r.inLoadArea = raw.InLoadArea
	}
	for _, l := range s.LoaderPos {
		it.setLoaderPos(l.ID, l.XY)
	}
}
