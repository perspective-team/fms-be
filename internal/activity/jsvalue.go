package activity

import (
	"bytes"
	"encoding/json"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// jsValue is a stored JSON value (the `data` of an audit row) read like JSON.parse and written like JSON.stringify:
// objects keep the key order of the text Postgres gives (jsonb: shorter keys first, then by name; integer-like keys
// come first, as in a JS object) and numbers are written by the JS rule, so `108.0` of a numeric column is `108`.
// The old endpoint sent the parsed object, so this is the one place that decides the wire form of `data`.
type jsValue struct{ v any }

// UnmarshalJSON reads any JSON value.
func (j *jsValue) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			var o jsjson.Object[jsValue]
			if err := o.UnmarshalJSON(b); err != nil {
				return err
			}
			j.v = o
			return nil
		}
		var a []jsValue
		if err := json.Unmarshal(b, &a); err != nil {
			return err
		}
		j.v = a
	case float64:
		j.v = jsjson.Num(t)
	default: // string, bool, null
		j.v = tok
	}
	return nil
}

// MarshalJSON writes the value like JSON.stringify.
func (j jsValue) MarshalJSON() ([]byte, error) { return jsjson.Marshal(j.v) }

// field is the value under key when j is an object that has it (JS `d.key`; anything else is undefined).
func (j jsValue) field(key string) (jsValue, bool) {
	o, ok := j.v.(jsjson.Object[jsValue])
	if !ok {
		return jsValue{}, false
	}
	return o.Get(key)
}

// text is the string under key (`typeof d[key] === 'string'`).
func (j jsValue) text(key string) (string, bool) {
	f, ok := j.field(key)
	if !ok {
		return "", false
	}
	s, ok := f.v.(string)
	return s, ok
}

// number is the number under key (`typeof d[key] === 'number'`).
func (j jsValue) number(key string) (float64, bool) {
	f, ok := j.field(key)
	if !ok {
		return 0, false
	}
	n, ok := f.v.(jsjson.Num)
	return float64(n), ok
}

// str is String(d[key]): a text as it is, any other value as JSON.
func (j jsValue) str(key string) string {
	if s, ok := j.text(key); ok {
		return s
	}
	f, _ := j.field(key)
	b, _ := f.MarshalJSON() // read from JSON, so writing cannot fail
	return string(b)
}

// parseData reads the jsonb of a row; no value is `{}` (`x.data ?? {}`).
func parseData(raw []byte) (jsValue, error) {
	if len(raw) == 0 {
		return jsValue{v: jsjson.Object[jsValue]{}}, nil
	}
	var v jsValue
	if err := v.UnmarshalJSON(raw); err != nil {
		return jsValue{}, err
	}
	if v.v == nil {
		return jsValue{v: jsjson.Object[jsValue]{}}, nil
	}
	return v, nil
}
