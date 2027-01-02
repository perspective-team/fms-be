package ingest

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, "ingest", map[string]testvec.Handler{
		"verifySignature": vecSignature, "parseLocation": vecLocation, "findUnit": vecFind,
	})
}

func vecSignature(t *testing.T, in, out json.RawMessage) {
	var c struct {
		Raw, Secret string
		Headers     map[string]string
	}
	var want bool
	testvec.Decode(t, in, &c)
	testvec.Decode(t, out, &want)
	h := http.Header{}
	for k, v := range c.Headers {
		h.Set(k, v)
	}
	if got := VerifySignature(h, []byte(c.Raw), c.Secret); got != want {
		t.Errorf("VerifySignature = %v, want %v", got, want)
	}
}

func vecLocation(t *testing.T, in, out json.RawMessage) {
	var c struct{ Raw string }
	var want struct {
		Kind  string
		Point struct {
			IMEI  string
			Codes []string
			Data  struct {
				V                              int
				Source, DeviceID, TS           string
				Lat, Lon, SpeedKmh, HeadingDeg testvec.Num
				GPSFix                         string
				Ignition                       bool
			}
		}
	}
	testvec.Decode(t, in, &c)
	testvec.Decode(t, out, &want)
	got, kind := ParseLocation([]byte(c.Raw))
	if name := map[Kind]string{KindInvalid: "invalid", KindIgnored: "ignored", KindLocation: "location"}[kind]; name != want.Kind {
		t.Fatalf("kind %s, want %s", name, want.Kind)
	}
	if kind != KindLocation {
		return
	}
	w := want.Point.Data
	data := realtime.Telemetry{
		V: w.V, Source: w.Source, DeviceID: w.DeviceID, TS: w.TS, TSMs: got.Data.TSMs, Lat: float64(w.Lat), Lon: float64(w.Lon),
		SpeedKmh: float64(w.SpeedKmh), HeadingDeg: float64(w.HeadingDeg), GPSFix: w.GPSFix, Ignition: w.Ignition,
	}
	if got.IMEI != want.Point.IMEI || !slices.Equal(got.Codes, want.Point.Codes) || got.Data != data {
		t.Errorf("point %+v, want %+v", got, want.Point)
	}
	// what goes to Redis is what the worker reads back
	got.Data.UnitID = "ADT 16"
	b, err := jsjson.Marshal(got.Data)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := realtime.ParseTelemetry(b); err != nil || back != got.Data {
		t.Errorf("the worker reads %s as %+v, %v", b, back, err)
	}
}

func vecFind(t *testing.T, in, out json.RawMessage) {
	type ref struct {
		UnitID, SiteID string
		RedisDB        int
	}
	var c struct {
		Units []struct {
			UnitID, SiteID string
			RedisDB        int
			IMEI           *string
		}
		IMEI  string
		Codes []string
	}
	var want struct {
		Match Match
		Ref   ref
	}
	testvec.Decode(t, in, &c)
	testvec.Decode(t, out, &want)
	units := make([]UnitEntry, len(c.Units))
	for i, u := range c.Units {
		units[i] = UnitEntry{UnitRef: UnitRef{SiteID: u.SiteID, RedisDB: u.RedisDB, UnitID: u.UnitID}}
		if u.IMEI != nil {
			units[i].IMEI = *u.IMEI
		}
	}
	got, match := NewIndex(units).Find(Point{IMEI: c.IMEI, Codes: c.Codes})
	if match != want.Match || got != (UnitRef{SiteID: want.Ref.SiteID, RedisDB: want.Ref.RedisDB, UnitID: want.Ref.UnitID}) {
		t.Errorf("Find = %+v %s, want %+v", got, match, want)
	}
}
