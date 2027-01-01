// Package ingest receives the GPS webhook of McEasy, one process for every site (port of apps/worker/src/ingest of the
// old repo). Each point goes to tlm:raw in the Redis number of the site that owns the unit, where the worker of that
// site handles it like any other telemetry. Format: docs.mceasy.com/guide/webhook/overview and /events.
package ingest

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	headerSignature = "X-Mceasywebhook-Signature"
	headerTimestamp = "X-Mceasywebhook-Timestamp"
	headerEvent     = "X-Mceasywebhook-Event"
	signaturePrefix = "v1.0:"

	keyEvent = "event"
	keyData  = "data"

	// limits of the location event (locationSchema)
	maxLat        = 90
	maxLon        = 180
	maxSpeedKmh   = 250
	maxHeadingDeg = 360

	locationEventID = 1
	sourceGPS       = "gps"
	fixOK           = "ok"
	fixNone         = "none"
)

// base64Re is a whole base64 text; the caller also checks that its length is a multiple of 4.
var base64Re = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)

// VerifySignature reports whether the request carries a signature made with secret: base64 HMAC-SHA256 of
// `<time>|><event number>|><JSON data>`. The McEasy documentation is not exact about the key, the spaces around the
// separator and what "data" is, so every possible form is tried. All of them need the right secret.
func VerifySignature(h http.Header, rawBody []byte, secret string) bool {
	given, ok := strings.CutPrefix(jsstr.Trim(h.Get(headerSignature)), signaturePrefix)
	if secret == "" || !ok {
		return false
	}
	datas, ok := signedForms(rawBody)
	if !ok {
		return false
	}
	head := []string{jsstr.Trim(h.Get(headerTimestamp)), jsstr.Trim(h.Get(headerEvent))}
	for _, key := range signingKeys(secret) {
		for _, sep := range []string{"|>", " |> "} {
			for _, data := range datas {
				mac := hmac.New(sha256.New, key)
				_, _ = mac.Write([]byte(strings.Join(append(slices.Clone(head), string(data)), sep)))
				if hmac.Equal([]byte(base64.StdEncoding.EncodeToString(mac.Sum(nil))), []byte(given)) {
					return true
				}
			}
		}
	}
	return false
}

// signingKeys is the secret as text and, only when it is whole base64, decoded: any other secret could decode to a short
// key that is easy to guess.
func signingKeys(secret string) [][]byte {
	const group = 4
	keys := [][]byte{[]byte(secret)}
	if len(secret)%group == 0 && base64Re.MatchString(secret) {
		if k, err := base64.StdEncoding.DecodeString(secret); err == nil {
			keys = append(keys, k)
		}
	}
	return keys
}

// signedForms is what McEasy may have signed: the body as sent, then `event` and `event.data` as JSON.stringify writes
// them. ok is false when the body is not JSON.
func signedForms(rawBody []byte) (forms [][]byte, ok bool) {
	if !json.Valid(rawBody) {
		return nil, false
	}
	forms = [][]byte{rawBody}
	event, found := member(rawBody, keyEvent)
	if !found {
		return forms, true
	}
	data, found := member(event, keyData)
	for _, part := range []struct {
		raw   json.RawMessage
		found bool
	}{{event, true}, {data, found}} {
		if !part.found {
			continue
		}
		if b, err := stringify(part.raw); err == nil {
			forms = append(forms, b)
		}
	}
	return forms, true
}

// member is raw[key] with the exact key, found false when raw is not an object or has no such key.
func member(raw json.RawMessage, key string) (value json.RawMessage, found bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	value, found = m[key]
	return value, found
}

// stringify is JSON.stringify(JSON.parse(raw)): no spaces, key order kept, numbers and texts in the JavaScript form.
func stringify(raw json.RawMessage) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errors.New("ingest: empty JSON")
	}
	switch raw[0] {
	case '{':
		var in jsjson.Object[json.RawMessage]
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		var out jsjson.Object[json.RawMessage]
		for _, k := range in.Keys() {
			v, _ := in.Get(k)
			b, err := stringify(v)
			if err != nil {
				return nil, err
			}
			out.Set(k, b)
		}
		return jsjson.Marshal(out)
	case '[':
		var in []json.RawMessage
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		parts := make([][]byte, len(in))
		for i, v := range in {
			b, err := stringify(v)
			if err != nil {
				return nil, err
			}
			parts[i] = b
		}
		return slices.Concat([]byte{'['}, bytes.Join(parts, []byte{','}), []byte{']'}), nil
	case '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return jsjson.Marshal(s)
	case 't', 'f', 'n':
		return raw, nil
	default:
		var f float64
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, err
		}
		return jsjson.Marshal(jsjson.Num(f))
	}
}

// Kind says what a webhook body is.
type Kind int

const (
	// KindInvalid is a body that is not JSON or a location event with missing or wrong fields.
	KindInvalid Kind = iota
	// KindIgnored is an event other than a location (e.g. the geofence alarm: FMS finds the geofences itself).
	KindIgnored
	// KindLocation is a location event.
	KindLocation
)

// Point is one GPS point, before its FMS unit is known (Data.UnitID is empty).
type Point struct {
	IMEI string
	// Codes are matched with the unit codes when no unit has the IMEI: the hull number, then the license plate.
	Codes []string
	Data  realtime.Telemetry
}

var locationEvents = []string{"DVC-DU1/L1", "DVC-DU/L1"}

// ParseLocation reads a webhook body (parseLocation, W:ingest/mceasy.ts).
func ParseLocation(rawBody []byte) (Point, Kind) {
	if !json.Valid(rawBody) {
		return Point{}, KindInvalid
	}
	switch bytes.TrimSpace(rawBody)[0] {
	case '{':
	case '[':
		return Point{}, KindIgnored // an object in JavaScript, without an event code
	default:
		return Point{}, KindInvalid
	}
	if !isLocation(rawBody) {
		return Point{}, KindIgnored
	}
	event, _ := member(rawBody, keyEvent)
	data, _ := member(event, keyData)
	p, ok := readLocation(data)
	if !ok {
		return Point{}, KindInvalid
	}
	return p, KindLocation
}

func isLocation(rawBody []byte) bool {
	var code string
	if raw, ok := member(rawBody, "event_code"); ok && json.Unmarshal(raw, &code) == nil && slices.Contains(locationEvents, code) {
		return true
	}
	var id float64
	raw, ok := member(rawBody, "event_id")
	return ok && json.Unmarshal(raw, &id) == nil && id == locationEventID
}

// readLocation is locationSchema.safeParse of event.data, then the telemetry of it.
func readLocation(data json.RawMessage) (Point, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return Point{}, false
	}
	r := reader{m: m, ok: true}
	imei, _ := read[string](&r, "imei", true)
	imei = jsstr.Trim(imei)
	hull, _ := read[string](&r, "hull_no", false)
	plate, _ := read[string](&r, "license_plate", false)
	lat, lon := r.number("latitude", -maxLat, maxLat), r.number("longitude", -maxLon, maxLon)
	speed, heading := r.number("speed", 0, maxSpeedKmh), r.number("direction", 0, maxHeadingDeg)
	ignition, _ := read[bool](&r, "engine_on", true)
	stamp, _ := read[string](&r, "last_packet", true)
	ts, tsOK := parseTime(stamp)
	if !r.ok || imei == "" || !tsOK {
		return Point{}, false
	}
	p := Point{IMEI: imei, Codes: []string{}, Data: realtime.Telemetry{
		V: 1, Source: sourceGPS, DeviceID: imei, TS: jsjson.ISO(ts), TSMs: ts.UnixMilli(),
		// + 0 turns -0 into 0, as JSON.stringify does
		Lat: lat + 0, Lon: lon + 0, SpeedKmh: speed + 0, HeadingDeg: heading + 0, GPSFix: fixOK, Ignition: ignition,
	}}
	// McEasy sends no signal quality; position 0,0 means the device has no GPS fix yet
	if lat == 0 && lon == 0 {
		p.Data.GPSFix = fixNone
	}
	for _, c := range []string{hull, plate} {
		if c = jsstr.Trim(c); c != "" {
			p.Codes = append(p.Codes, strings.ToUpper(c))
		}
	}
	return p, true
}

// reader reads the fields of one object with exact keys; the first wrong field clears ok.
type reader struct {
	m  map[string]json.RawMessage
	ok bool
}

// read decodes r.m[key]. A missing or null field is wrong when required, else it gives the zero value.
func read[T any](r *reader, key string, required bool) (v T, found bool) {
	raw, present := r.m[key]
	if !present || string(raw) == "null" {
		if required {
			r.ok = false
		}
		return v, false
	}
	if json.Unmarshal(raw, &v) != nil {
		r.ok = false
		return v, false
	}
	return v, true
}

func (r *reader) number(key string, lo, hi float64) float64 {
	f, _ := read[float64](r, key, true)
	if f < lo || f > hi {
		r.ok = false
	}
	return f
}

// timeRe is the McEasy form, e.g. "2026-12-22 01:13:12 +0000".
var timeRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}$`)

// parseTime reads a McEasy time. Stricter than the old Date parser, which moved 30 February to 2 March.
func parseTime(s string) (time.Time, bool) {
	if !timeRe.MatchString(s) {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02 15:04:05 -0700", s)
	return t, err == nil
}
