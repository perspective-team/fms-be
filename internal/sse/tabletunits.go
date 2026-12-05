package sse

import (
	"bytes"
	"encoding/json"
	"math"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

const (
	// NearM: units this close (metres) are sent every `units` event (S:tablet-units.ts NEAR_M).
	NearM = 500
	// FarEvery: far units are sent every FarEvery-th `units` event (FAR_EVERY).
	FarEvery = 5

	metresPerDeg = 111_320
	halfTurnDeg  = 180
)

// UnitLite is one entry of a `units` event: the fields the tablet filter needs plus the original
// JSON (Raw) so it can be written back unchanged. A missing lat or lon is NaN, like undefined in JS.
type UnitLite struct {
	ID       string
	Lat, Lon float64
	Raw      json.RawMessage
}

// UnmarshalJSON implements json.Unmarshaler.
func (u *UnitLite) UnmarshalJSON(b []byte) error {
	var a struct {
		ID  string   `json:"id"`
		Lat *float64 `json:"lat"`
		Lon *float64 `json:"lon"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	u.ID, u.Lat, u.Lon = a.ID, math.NaN(), math.NaN()
	if a.Lat != nil {
		u.Lat = *a.Lat
	}
	if a.Lon != nil {
		u.Lon = *a.Lon
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil { // JSON.stringify writes no whitespace
		return err
	}
	u.Raw = buf.Bytes()
	return nil
}

// ParseUnits reads the units of a `{"type":"units","data":[...]}` event.
func ParseUnits(raw []byte) ([]UnitLite, error) {
	var ev struct {
		Data []UnitLite `json:"data"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, err
	}
	return ev.Data, nil
}

// EncodeUnits writes `{"type":"units","data":[...]}` like the old JSON.stringify over the parsed
// objects. The input comes from JSON.stringify or jsjson, so its key order, number text and
// escapes are already what JSON.stringify writes again; only whitespace was compacted at decode.
func EncodeUnits(units []UnitLite) []byte {
	b := []byte(`{"type":"units","data":[`)
	for i, u := range units {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, u.Raw...)
	}
	return append(b, "]}"...)
}

// NewTabletUnits is the position picker of one tablet connection (S:tablet-units.ts
// createTabletUnits). `units` events only hold changed units, so far changes are held (latest per
// unit) and sent every FarEvery events; the own unit and units within NearM go out every event.
// initialOwn is the own unit from the snapshot (a parked unit never appears in `units`). A nil
// result means nothing to send. Not safe for concurrent use.
func NewTabletUnits(ownID string, initialOwn *UnitLite) func(units []UnitLite) []UnitLite {
	var order []string // pending ids in Map insertion order
	pending := map[string]UnitLite{}
	var own *UnitLite
	if initialOwn != nil {
		o := *initialOwn
		own = &o
	}
	tick := 0
	return func(units []UnitLite) []UnitLite {
		for _, u := range units {
			if _, ok := pending[u.ID]; !ok {
				order = append(order, u.ID)
			}
			pending[u.ID] = u
			if u.ID == ownID {
				o := u
				own = &o
			}
		}
		all := tick%FarEvery == 0
		tick++
		if !all && own == nil {
			return nil
		}
		var out []UnitLite
		kept := order[:0] // in-place filter: what is not sent stays pending, in order
		for _, id := range order {
			if u := pending[id]; all || isNear(own, u) {
				out = append(out, u)
				delete(pending, id)
			} else {
				kept = append(kept, id)
			}
		}
		order = kept
		return out
	}
}

// isNear is Math.hypot((u.lon - o.lon) * kx, (u.lat - o.lat) * M_PER_DEG) <= NEAR_M.
// float64() on each product stops arm64 fusing it (jsmath rule); NaN compares false.
func isNear(o *UnitLite, u UnitLite) bool {
	kx := float64(metresPerDeg * math.Cos(float64(o.Lat*math.Pi)/halfTurnDeg))
	dx := float64((u.Lon - o.Lon) * kx)
	dy := float64((u.Lat - o.Lat) * metresPerDeg)
	return jsmath.Hypot(dx, dy) <= NearM
}
