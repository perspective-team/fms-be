package sse

import (
	"encoding/json"
	"fmt"
	"testing"
)

// u builds a UnitLite from JSON, like the hub does.
func u(t *testing.T, id string, lon, lat float64) UnitLite {
	t.Helper()
	var x UnitLite
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":%q,"lon":%v,"lat":%v}`, id, lon, lat), &x); err != nil {
		t.Fatal(err)
	}
	return x
}

func ids(x []UnitLite) []string {
	if x == nil {
		return nil
	}
	out := make([]string, 0, len(x))
	for _, v := range x {
		out = append(out, v.ID)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) || (got == nil) != (want == nil) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// 0.001 degree of latitude is about 111 m.
func unitList(t *testing.T) []UnitLite {
	return []UnitLite{u(t, "DT-101", 116.85, -0.62), u(t, "DT-102", 116.85, -0.623), u(t, "DT-103", 116.85, -0.63)}
}

func TestTabletUnitsFirstAndEveryFifthEvent(t *testing.T) {
	pick := NewTabletUnits("DT-101", nil)
	eq(t, ids(pick(unitList(t))), []string{"DT-101", "DT-102", "DT-103"})
}

func TestTabletUnitsNearOnlyBetween(t *testing.T) {
	list := unitList(t)
	pick := NewTabletUnits("DT-101", nil)
	pick(list)
	eq(t, ids(pick(list)), []string{"DT-101", "DT-102"})
	// only a near unit changes; DT-103 (far) is still held from the event before
	eq(t, ids(pick([]UnitLite{list[1]})), []string{"DT-102"})
	pick([]UnitLite{})
	pick([]UnitLite{})
	eq(t, ids(pick([]UnitLite{})), []string{"DT-103"})
}

func TestTabletUnitsFarChangeIsNotLost(t *testing.T) {
	list := unitList(t)
	pick := NewTabletUnits("DT-101", nil)
	pick([]UnitLite{list[0]})
	pick([]UnitLite{u(t, "DT-103", 116.85, -0.631)})
	for range 3 {
		pick([]UnitLite{})
	}
	out := pick([]UnitLite{})
	if len(out) != 1 || out[0].Lat != -0.631 {
		t.Fatalf("got %+v, want DT-103 at lat -0.631", out)
	}
}

func TestTabletUnitsOwnPositionUnknown(t *testing.T) {
	pick := NewTabletUnits("DT-999", nil)
	pick([]UnitLite{})
	if out := pick(unitList(t)); out != nil {
		t.Fatalf("got %v, want nil", ids(out))
	}
}

func TestTabletUnitsOwnFromSnapshot(t *testing.T) {
	list := unitList(t)
	own := list[0]
	pick := NewTabletUnits("DT-101", &own)
	pick([]UnitLite{})
	eq(t, ids(pick([]UnitLite{list[1], list[2]})), []string{"DT-102"})
}

func TestTabletUnitsKeepsMapOrder(t *testing.T) {
	// JS Map: setting an existing key keeps its first position
	own := u(t, "DT-101", 116.85, -0.62)
	pick := NewTabletUnits("DT-101", &own)
	pick([]UnitLite{}) // event 0: all
	eq(t, ids(pick([]UnitLite{u(t, "B", 116.85, -0.62), u(t, "A", 116.85, -0.62)})), []string{"B", "A"})
	// hold two far ones, then update the first: it keeps its place
	pick([]UnitLite{u(t, "Z", 117.5, -0.62), u(t, "Y", 117.5, -0.62)})
	pick([]UnitLite{u(t, "Z", 117.6, -0.62)})
	pick([]UnitLite{})
	out := pick([]UnitLite{}) // event 5: all
	eq(t, ids(out), []string{"Z", "Y"})
	if out[0].Lon != 117.6 {
		t.Fatalf("Z kept an old position: %v", out[0].Lon)
	}
}

// The sample is what JSON.stringify(JSON.parse(s)) === s holds for in Node; whitespace is compacted.
const unitsCanonical = `{"type":"units","data":[{"id":"DT-101","lat":-0.6200000000000001,"lon":116.85,"spd":1e-7,"hdg":90,` +
	`"st":"operating","rs":null,"act":"hauling","ld":true,"fl":"F1","loc":"HR-01 KM 3,2 é","lim":40,"ovs":false,"rit":3},` +
	`{"id":"DT-102","lat":0,"lon":1e+21,"spd":0.30000000000000004,"hdg":0,"st":"standby","rs":"S06","act":null,` +
	`"ld":false,"fl":null,"rit":0}]}`

func TestEncodeUnitsRoundTripsBytes(t *testing.T) {
	units, err := ParseUnits([]byte(unitsCanonical))
	if err != nil || len(units) != 2 {
		t.Fatalf("parse: %v %d", err, len(units))
	}
	if got := string(EncodeUnits(units)); got != unitsCanonical {
		t.Fatalf("got  %s\nwant %s", got, unitsCanonical)
	}
	spaced := `{ "type": "units",
 "data": [ {"id":"DT-101", "lat": 1, "lon": 2} ] }`
	units, err = ParseUnits([]byte(spaced))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(EncodeUnits(units)), `{"type":"units","data":[{"id":"DT-101","lat":1,"lon":2}]}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestEncodeUnitsEmpty(t *testing.T) {
	if got := string(EncodeUnits(nil)); got != `{"type":"units","data":[]}` {
		t.Fatal(got)
	}
}
