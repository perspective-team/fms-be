// Package jsjson encodes JSON byte-identical to JavaScript JSON.stringify, for every value the
// worker writes to Redis. Go's float64 text already follows the ES number-to-string rule; Num,
// Time and Object cover the cases where encoding/json differs.
//
// Rules for every payload type the worker publishes or stores in Redis:
//   - numbers that can be fractional, -0, NaN or Infinity are Num, instants are Time, objects
//     with runtime keys are Object (never float64, time.Time or a map);
//   - nullable values are pointers (*Num, *Time, *string); the zero Time encodes as
//     "0001-01-01T00:00:00.000Z", not null;
//   - slices are initialised (non-nil), because a nil slice encodes as null where JS has [];
//   - every published type gets a test that calls CheckType.
package jsjson

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"
)

// U+2028 LINE SEPARATOR and U+2029 PARAGRAPH SEPARATOR: encoding/json escapes them, JS does not.
// Written as UTF-8 byte escapes so the source stays ASCII.
const (
	lineSep = "\xe2\x80\xa8"
	paraSep = "\xe2\x80\xa9"
)

// Marshal is json.Marshal without HTML escaping, without the trailing newline, and with
// U+2028/U+2029 written raw like JSON.stringify.
func Marshal(v any) ([]byte, error) {
	b, err := encode(v)
	if err != nil {
		return nil, err
	}
	return unescapeLineSeps(b), nil
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// unescapeLineSeps turns the escapes of U+2028 and U+2029 back into the raw characters. A
// backslash starts an escape only after an even run of backslashes (an odd run means it is
// itself escaped, and the "u2028" after it is literal text).
func unescapeLineSeps(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u202`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	run := 0 // backslashes immediately before b[i]
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == '\\' && run%2 == 0 && i+5 < len(b) && b[i+1] == 'u' && string(b[i+2:i+5]) == "202" &&
			(b[i+5] == '8' || b[i+5] == '9') {
			sep := lineSep
			if b[i+5] == '9' {
				sep = paraSep
			}
			out = append(out, sep...)
			i += 5
			run = 0
			continue
		}
		if c == '\\' {
			run++
		} else {
			run = 0
		}
		out = append(out, c)
	}
	return out
}

// Num is a float64 encoded like JSON.stringify: NaN and ±Infinity give null, -0 gives 0.
type Num float64

// MarshalJSON implements json.Marshaler.
func (n Num) MarshalJSON() ([]byte, error) {
	f := float64(n)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	if f == 0 {
		return []byte("0"), nil // also -0
	}
	return json.Marshal(f)
}

// Time is an instant encoded like Date#toJSON: UTC, millisecond precision (sub-ms floored).
// Use *Time for a nullable instant: the zero Time is year 1, not null.
type Time time.Time

// TimeMs returns the Time for epoch milliseconds.
func TimeMs(ms int64) Time { return Time(time.UnixMilli(ms)) }

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, ISO(time.Time(t))), nil
}

// ISO is JS Date#toISOString: UTC, exactly three millisecond digits, Z.
func ISO(t time.Time) string {
	// UnixMilli floors (the nanosecond part is never negative); equal to JS Date for every instant
	// from 1970 on, the only ones the worker publishes.
	return time.UnixMilli(t.UnixMilli()).UTC().Format("2006-01-02T15:04:05.000Z")
}

// Object is a string-keyed map that encodes its keys in JavaScript property order: canonical
// array indices first, ascending, then the other keys in insertion order.
type Object[V any] struct {
	keys []string
	vals map[string]V
}

// Set stores v under key; a key that is already present keeps its position.
func (o *Object[V]) Set(key string, v V) {
	if o.vals == nil {
		o.vals = map[string]V{}
	}
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

// Get returns the value under key.
func (o *Object[V]) Get(key string) (V, bool) {
	v, ok := o.vals[key]
	return v, ok
}

// Keys returns the keys in plain insertion order, not the JS Object.keys order (integer keys first, ascending) that
// MarshalJSON writes.
func (o *Object[V]) Keys() []string { return slices.Clone(o.keys) }

const maxArrayIndex = 1<<32 - 2

// arrayIndex reports whether key is a canonical array index ("0" to "4294967294", no leading zero).
func arrayIndex(key string) (uint64, bool) {
	if key == "" || (len(key) > 1 && key[0] == '0') {
		return 0, false
	}
	n, err := strconv.ParseUint(key, 10, 64)
	if err != nil || n > maxArrayIndex {
		return 0, false
	}
	return n, true
}

// UnmarshalJSON reads an object keeping the key order of the text (JSON.parse insertion order).
func (o *Object[V]) UnmarshalJSON(b []byte) error {
	*o = Object[V]{}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil { // null
		return nil
	}
	if tok != json.Delim('{') {
		return errors.New("jsjson: Object is not a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		var v V
		if err := dec.Decode(&v); err != nil {
			return err
		}
		o.Set(tok.(string), v) //nolint:forcetypeassert // object keys are always strings
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (o Object[V]) MarshalJSON() ([]byte, error) {
	type idx struct {
		n   uint64
		key string
	}
	var ints []idx
	var rest []string
	for _, k := range o.keys {
		if n, ok := arrayIndex(k); ok {
			ints = append(ints, idx{n, k})
		} else {
			rest = append(rest, k)
		}
	}
	slices.SortFunc(ints, func(a, b idx) int { return cmp.Compare(a.n, b.n) })
	order := make([]string, 0, len(o.keys))
	for _, i := range ints {
		order = append(order, i.key)
	}
	order = append(order, rest...)

	buf := []byte{'{'}
	for i, k := range order {
		if i > 0 {
			buf = append(buf, ',')
		}
		kb, err := encode(k)
		if err != nil {
			return nil, err
		}
		vb, err := encode(o.vals[k])
		if err != nil {
			return nil, err
		}
		buf = append(append(append(buf, kb...), ':'), vb...)
	}
	return append(buf, '}'), nil
}
