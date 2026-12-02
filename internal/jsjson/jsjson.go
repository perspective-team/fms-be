// Package jsjson encodes JSON byte-identical to JavaScript JSON.stringify, for every value the
// worker writes to Redis. Go's float64 text already follows the ES number-to-string rule; Num,
// Time and Object cover the cases where encoding/json differs.
package jsjson

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"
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

// unescapeLineSeps turns the escapes   and   back into the raw characters. A match
// counts only when an odd number of backslashes precedes the "u" (an even run is an escaped
// backslash followed by literal text).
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
			sep := " "
			if b[i+5] == '9' {
				sep = " "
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

// Time is an instant encoded like Date#toJSON: UTC, millisecond precision (truncated).
type Time time.Time

// TimeMs returns the Time for epoch milliseconds.
func TimeMs(ms int64) Time { return Time(time.UnixMilli(ms)) }

// MarshalJSON implements json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) {
	ms := time.Time(t).UnixMilli() // truncates toward zero like the JS TimeClip
	return strconv.AppendQuote(nil, time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")), nil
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

// Keys returns the keys in insertion order.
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
