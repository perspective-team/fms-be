package worker

import (
	"reflect"
	"strings"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
)

func lite(mod func(u *UnitLite)) UnitLite {
	u := UnitLite{ID: "ADT 101", Lat: -2.5, Lon: 128.1, Hdg: 90, St: "operating"}
	if mod != nil {
		mod(&u)
	}
	return u
}

// W:live-delta.test.ts
func TestChangedUnits(t *testing.T) {
	t.Run("kirim semua unit pertama kali, lalu cuma yang berubah", func(t *testing.T) {
		sent := map[string]UnitLite{}
		a, b := lite(nil), lite(func(u *UnitLite) { u.ID = "EXC 01" })
		if n := len(ChangedUnits([]UnitLite{a, b}, sent)); n != 2 {
			t.Errorf("first = %d", n)
		}
		if n := len(ChangedUnits([]UnitLite{a, b}, sent)); n != 0 {
			t.Errorf("same = %d", n)
		}
		b2 := b
		b2.St = "breakdown"
		if out := ChangedUnits([]UnitLite{a, b2}, sent); len(out) != 1 || out[0].ID != "EXC 01" {
			t.Errorf("changed = %+v", out)
		}
	})
	t.Run("unit diam: noise GPS kecil tidak dikirim, geser jauh atau mulai jalan dikirim", func(t *testing.T) {
		sent := map[string]UnitLite{}
		ChangedUnits([]UnitLite{lite(nil)}, sent)
		if n := len(ChangedUnits([]UnitLite{lite(func(u *UnitLite) { u.Lat, u.Hdg = -2.50001, 200 })}, sent)); n != 0 {
			t.Errorf("noise = %d", n)
		}
		if n := len(ChangedUnits([]UnitLite{lite(func(u *UnitLite) { u.Lat = -2.5005 })}, sent)); n != 1 {
			t.Errorf("moved = %d", n)
		}
		moving := ChangedUnits([]UnitLite{lite(func(u *UnitLite) { u.Lat, u.Spd = -2.5005, 12 })}, sent)
		if len(moving) != 1 || moving[0].Spd != 12 {
			t.Errorf("moving = %+v", moving)
		}
	})
	t.Run("posisi yang dikirim untuk unit diam tetap posisi lama", func(t *testing.T) {
		sent := map[string]UnitLite{}
		ChangedUnits([]UnitLite{lite(nil)}, sent)
		out := ChangedUnits([]UnitLite{lite(func(u *UnitLite) { u.Lat, u.Rs = -2.50001, ptr("S06") })}, sent)
		if len(out) != 1 || out[0].Lat != -2.5 || deref(out[0].Rs) != "S06" {
			t.Errorf("out = %+v", out)
		}
	})
}

// W:ops-dedupe.test.ts
func TestOpsDedupeExtra(t *testing.T) {
	b := realtime.OpsBase{TS: "2026-11-07T02:00:00.000Z", Actor: "admin"}
	pairs := [][2]realtime.Ops{
		{realtime.OpsWeatherChanged{OpsBase: b, Condition: "hujan_lebat"}, realtime.OpsWeatherChanged{OpsBase: b, Condition: "cerah"}},
		{realtime.OpsFleetAssigned{OpsBase: b, UnitID: "DT-101", FleetID: ptr("F1")}, realtime.OpsFleetAssigned{OpsBase: b, UnitID: "DT-101"}},
		{realtime.OpsSessionHMFilled{OpsBase: b, UnitID: "DT-101", SessionID: 1}, realtime.OpsSessionHMFilled{OpsBase: b, UnitID: "DT-101", SessionID: 2}},
	}
	for _, p := range pairs {
		if OpsDedupeExtra(p[0]) == OpsDedupeExtra(p[1]) {
			t.Errorf("%T: same key %q", p[0], OpsDedupeExtra(p[0]))
		}
	}
	// the JS template text of each member
	cases := map[string]realtime.Ops{
		"standby:null:":    realtime.OpsStatusSet{OpsBase: b, Status: "standby"},
		"standby:S01:a":    realtime.OpsStatusSet{OpsBase: b, Status: "standby", ReasonCode: ptr("S01"), EventID: ptr("a")},
		"null:true:4":      realtime.OpsOperatorSession{OpsBase: b, Hold: ptr(true), SessionID: ptr(int64(4))},
		"OPR-1:false:null": realtime.OpsOperatorSession{OpsBase: b, OperatorID: ptr("OPR-1")},
		"login:OPR-1":      realtime.OpsSimOperatorSession{OpsBase: b, Action: "login", OperatorID: "OPR-1"},
		"F1:false":         realtime.OpsFleetChanged{OpsBase: b, FleetID: "F1"},
		"null":             realtime.OpsFleetAssigned{OpsBase: b},
		"":                 realtime.OpsDemoReset{OpsBase: b},
	}
	for want, e := range cases {
		if got := OpsDedupeExtra(e); got != want {
			t.Errorf("%T: %q, want %q", e, got, want)
		}
	}
}

// Every type published to Redis or stored in worker:state encodes like JSON.stringify.
func TestPublishedTypes(t *testing.T) {
	for _, v := range []any{
		UnitLite{},
		UnitLive{},
		ZoneEvent{},
		CycleEvent{},
		LiveUnit{},
		SimCommandTablet{},
		opsession.OperatorChanged{},
		realtime.Event{},
	} {
		jsjson.CheckType(t, reflect.TypeOf(v))
	}
}

// UnitLive keys: the UnitLite keys (ovs in its place), then the W:processor.ts:1229 literal.
func TestUnitLiveKeyOrder(t *testing.T) {
	b, err := jsjson.Marshal(UnitLive{UnitLite: lite(nil), Zones: []string{}, Since: jsjson.TimeMs(0), TS: jsjson.TimeMs(0)})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"ADT 101","lat":-2.5,"lon":128.1,"spd":0,"hdg":90,"st":"operating","rs":null,"act":null,"ld":false,` +
		`"fl":null,"loc":"","lim":null,"ovs":false,"rit":0,"hm":null,"payload":null,"cls":"","modelId":"","reason":null,"operatorId":null,` +
		`"loggedIn":false,"limit":null,"fuelLph":null,"ign":false,"zones":[],` +
		`"since":"1970-01-01T00:00:00.000Z","ts":"1970-01-01T00:00:00.000Z"}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	// with a tank reading: fuel and fuelL right after rit, before hm (the spread `...(fuel && {...})` of W:processor.ts:1239)
	l := lite(nil)
	l.Fuel, l.FuelL = num(62), num(471)
	b, err = jsjson.Marshal(UnitLive{UnitLite: l, Zones: []string{}, Since: jsjson.TimeMs(0), TS: jsjson.TimeMs(0)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"rit":0,"fuel":62,"fuelL":471,"hm":null,"payload":null,"cls":""`) {
		t.Errorf("with fuel: %s", b)
	}
}

// A fuel change alone is a change (old `same` compares every key, a missing key differs from a present one).
func TestChangedUnitsFuel(t *testing.T) {
	sent := map[string]UnitLite{}
	a := lite(nil)
	ChangedUnits([]UnitLite{a}, sent)
	b := a
	b.Fuel, b.FuelL = num(62), num(471)
	if got := ChangedUnits([]UnitLite{b}, sent); len(got) != 1 {
		t.Fatalf("fuel appearing not sent: %v", got)
	}
	if got := ChangedUnits([]UnitLite{b}, sent); len(got) != 0 {
		t.Fatalf("same fuel sent again: %v", got)
	}
	c := b
	c.FuelL = num(470)
	if got := ChangedUnits([]UnitLite{c}, sent); len(got) != 1 {
		t.Fatalf("fuelL change not sent: %v", got)
	}
}

// A new HM or payload alone is a change too.
func TestChangedUnitsHmPayload(t *testing.T) {
	sent := map[string]UnitLite{}
	ChangedUnits([]UnitLite{lite(nil)}, sent)
	for _, u := range []UnitLite{
		lite(func(u *UnitLite) { u.Hm = num(100.4) }),
		lite(func(u *UnitLite) { u.Hm, u.Payload = num(100.4), num(85) }),
	} {
		if n := len(ChangedUnits([]UnitLite{u}, sent)); n != 1 {
			t.Errorf("hm %v payload %v: sent %d", u.Hm, u.Payload, n)
		}
		if n := len(ChangedUnits([]UnitLite{u}, sent)); n != 0 {
			t.Errorf("same unit sent again: %d", n)
		}
	}
}
