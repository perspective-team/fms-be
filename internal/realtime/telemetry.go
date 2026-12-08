package realtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// ErrBadMessage marks an inbound message that is not JSON or fails its schema (old zod safeParse
// failure). The worker ACKs such entries as bad and goes on.
var ErrBadMessage = errors.New("realtime: bad message")

// Telemetry is TelemetryV1 (S:telemetry.ts:4-24), fields in schema order.
type Telemetry struct {
	V          int      `json:"v"`
	Source     string   `json:"source"`
	DeviceID   string   `json:"deviceId"`
	UnitID     string   `json:"unitId"`
	TS         string   `json:"ts"`
	Lat        float64  `json:"lat"`
	Lon        float64  `json:"lon"`
	SpeedKmh   float64  `json:"speedKmh"`
	HeadingDeg float64  `json:"headingDeg"`
	GPSFix     string   `json:"gpsFix"`
	Ignition   bool     `json:"ignition"`
	FuelInLph  *float64 `json:"fuelInLph,omitempty"`
	FuelOutLph *float64 `json:"fuelOutLph,omitempty"`
	FuelTotalL *float64 `json:"fuelTotalL,omitempty"`
	// FuelLevelL is the raw tank level sensor reading (L), nil when the device has no sensor.
	FuelLevelL *float64 `json:"fuelLevelL,omitempty"`
	Payload    *float64 `json:"payload,omitempty"`
	HM         *float64 `json:"hm,omitempty"`
	DMS        *string  `json:"dms,omitempty"`
	// TSMs is Date.parse(TS): epoch ms, fraction digits after the third truncated.
	TSMs int64 `json:"-"`
}

const (
	maxSpeedKmh   = 250
	maxHeadingDeg = 360
	maxLat        = 90
	maxLon        = 180
)

var (
	telemetrySources = []string{"sim", "gps", "mdvr", "can"}
	gpsFixes         = []string{"ok", "weak", "none"}
	dmsLevels        = []string{"drowsy", "fatigue"}
)

// ParseTelemetry parses one tlm:raw entry like telemetryV1Schema.safeParse (unknown keys dropped).
func ParseTelemetry(raw []byte) (Telemetry, error) {
	o, err := decodeMsgObject(raw)
	if err != nil {
		return Telemetry{}, err
	}
	inf := math.Inf(1)
	t := Telemetry{V: 1}
	o.num("v", 1, 1)
	t.Source = o.enum("source", telemetrySources)
	t.DeviceID = o.nonEmpty("deviceId")
	t.UnitID = o.nonEmpty("unitId")
	t.TS, t.TSMs = o.ts()
	t.Lat = o.num("lat", -maxLat, maxLat)
	t.Lon = o.num("lon", -maxLon, maxLon)
	t.SpeedKmh = o.num("speedKmh", 0, maxSpeedKmh)
	t.HeadingDeg = o.num("headingDeg", 0, maxHeadingDeg)
	t.GPSFix = o.enum("gpsFix", gpsFixes)
	t.Ignition = o.boolean("ignition")
	t.FuelInLph = o.numPtr("fuelInLph", fieldOptional, 0, inf)
	t.FuelOutLph = o.numPtr("fuelOutLph", fieldOptional, 0, inf)
	t.FuelTotalL = o.numPtr("fuelTotalL", fieldOptional, 0, inf)
	t.FuelLevelL = o.numPtr("fuelLevelL", fieldOptional, 0, inf)
	t.Payload = o.numPtr("payload", fieldOptional, 0, inf)
	t.HM = o.numPtr("hm", fieldOptional, 0, inf)
	t.DMS = o.enumPtr("dms", fieldOptional, dmsLevels)
	if o.err != nil {
		return Telemetry{}, o.err
	}
	return t, nil
}

// presence says how a zod field treats a missing key and null.
type presence int

const (
	fieldRequired presence = iota // z.x(): missing and null fail
	fieldOptional                 // .optional(): missing gives no value, null fails
	fieldNullable                 // .nullable(): missing fails, null gives no value
	fieldNullish                  // .nullable().default(null): missing and null give no value
)

// msgObject reads a decoded JSON object field by field with exact key match (Go's struct decoding
// matches keys case-insensitively, JSON.parse + zod do not). The first failure sticks in err.
type msgObject struct {
	m   map[string]json.RawMessage
	err error
}

func decodeMsgObject(raw []byte) (*msgObject, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadMessage, err)
	}
	if m == nil { // JSON null, also the trimmed stream entry (W:entries.ts parses 'null')
		return nil, fmt.Errorf("%w: not an object", ErrBadMessage)
	}
	return &msgObject{m: m}, nil
}

func (o *msgObject) fail(key, why string) {
	if o.err == nil {
		o.err = fmt.Errorf("%w: %s: %s", ErrBadMessage, key, why)
	}
}

// field returns the raw value of key, or false when there is nothing to decode.
func (o *msgObject) field(key string, p presence) (json.RawMessage, bool) {
	raw, present := o.m[key]
	switch {
	case !present:
		if p == fieldRequired || p == fieldNullable {
			o.fail(key, "missing")
		}
		return nil, false
	case string(raw) == "null":
		if p == fieldRequired || p == fieldOptional {
			o.fail(key, "null")
		}
		return nil, false
	}
	return raw, true
}

func (o *msgObject) decode(key string, raw json.RawMessage, v any) bool {
	if err := json.Unmarshal(raw, v); err != nil {
		o.fail(key, "wrong type")
		return false
	}
	return true
}

func (o *msgObject) strPtr(key string, p presence) *string {
	raw, ok := o.field(key, p)
	if !ok {
		return nil
	}
	var s string
	if !o.decode(key, raw, &s) {
		return nil
	}
	return &s
}

func (o *msgObject) str(key string) string {
	if s := o.strPtr(key, fieldRequired); s != nil {
		return *s
	}
	return ""
}

// nonEmpty is z.string().min(1).
func (o *msgObject) nonEmpty(key string) string {
	s := o.str(key)
	if s == "" {
		o.fail(key, "empty")
	}
	return s
}

func (o *msgObject) enumPtr(key string, p presence, values []string) *string {
	s := o.strPtr(key, p)
	if s != nil && !slices.Contains(values, *s) {
		o.fail(key, "not one of the allowed values")
	}
	return s
}

func (o *msgObject) enum(key string, values []string) string {
	if s := o.enumPtr(key, fieldRequired, values); s != nil {
		return *s
	}
	return ""
}

// numPtr is z.number().min(lo).max(hi); Go's decoder already rejects what JSON.parse turns into
// Infinity (1e400), which z.number() rejects too.
func (o *msgObject) numPtr(key string, p presence, lo, hi float64) *float64 {
	raw, ok := o.field(key, p)
	if !ok {
		return nil
	}
	var f float64
	if !o.decode(key, raw, &f) {
		return nil
	}
	if f < lo || f > hi {
		o.fail(key, "out of range")
	}
	return &f
}

func (o *msgObject) num(key string, lo, hi float64) float64 {
	if f := o.numPtr(key, fieldRequired, lo, hi); f != nil {
		return *f
	}
	return 0
}

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

// intPtr is z.number().int(): Number.isSafeInteger.
func (o *msgObject) intPtr(key string, p presence) *int64 {
	f := o.numPtr(key, p, -maxSafeInteger, maxSafeInteger)
	if f == nil {
		return nil
	}
	if *f != math.Trunc(*f) {
		o.fail(key, "not an integer")
	}
	n := int64(*f)
	return &n
}

func (o *msgObject) integer(key string) int64 {
	if n := o.intPtr(key, fieldRequired); n != nil {
		return *n
	}
	return 0
}

func (o *msgObject) boolPtr(key string, p presence) *bool {
	raw, ok := o.field(key, p)
	if !ok {
		return nil
	}
	var b bool
	if !o.decode(key, raw, &b) {
		return nil
	}
	return &b
}

func (o *msgObject) boolean(key string) bool {
	if b := o.boolPtr(key, fieldRequired); b != nil {
		return *b
	}
	return false
}

// stringList is z.array(z.string()); never nil on success so it marshals as [] like JS.
func (o *msgObject) stringList(key string) []string {
	raw, ok := o.field(key, fieldRequired)
	if !ok {
		return nil
	}
	var items []json.RawMessage
	if !o.decode(key, raw, &items) {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		var s string
		if string(it) == "null" || !o.decode(key, it, &s) {
			o.fail(key, "item is not a string")
			return nil
		}
		out = append(out, s)
	}
	return out
}

// isoDateTime is zod 4.6.7 z.iso.datetime({ offset: true }) (core/regexes.js datetime), verbatim.
var isoDateTime = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))T(?:(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|([+-](?:[01]\d|2[0-3]):[0-5]\d)))$`)

// ts reads the required "ts" field: an ISO datetime with Z or ±HH:MM, and its Date.parse value.
func (o *msgObject) ts() (string, int64) {
	s := o.str("ts")
	if o.err != nil {
		return "", 0
	}
	if !isoDateTime.MatchString(s) {
		o.fail("ts", "not an ISO datetime with offset")
		return "", 0
	}
	return s, dateParse(s)
}

// isoParts splits a string isoDateTime already accepted.
var isoParts = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d):(\d\d)(?:\.(\d+))?(?:Z|([+-])(\d\d):(\d\d))$`)

// dateParse is V8 Date.parse for a string isoDateTime accepts. Only the first three fraction digits
// count (V8 truncates the rest).
func dateParse(s string) int64 {
	m := isoParts.FindStringSubmatch(s)
	year, month, day, hour, minute, sec, frac, sign, offH, offM := m[1], m[2], m[3], m[4], m[5], m[6], m[7], m[8], m[9], m[10]
	atoi := func(v string) int {
		n, _ := strconv.Atoi(v) // ASCII digits or "" (0): the regex matched
		return n
	}
	t := time.Date(atoi(year), time.Month(atoi(month)), atoi(day), atoi(hour), atoi(minute), atoi(sec), 0, time.UTC)
	const millisDigits = 3
	t = t.Add(time.Duration(atoi((frac + "000")[:millisDigits])) * time.Millisecond)
	offset := time.Duration(atoi(offH))*time.Hour + time.Duration(atoi(offM))*time.Minute
	if sign == "+" {
		offset = -offset
	}
	return t.Add(offset).UnixMilli()
}
