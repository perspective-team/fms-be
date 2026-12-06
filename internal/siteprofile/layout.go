package siteprofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

const (
	typeKey        = "type"
	geometryKey    = "geometry"
	featuresKey    = "features"
	collectionType = "FeatureCollection"
	ringType       = "LinearRing"
	lineType       = "LineString"
	bitSize64      = 64
)

var errNotCollection = errors.New("bukan FeatureCollection")

// decodeValue reads one JSON value keeping the key order of every object (JSON.parse insertion order). Numbers become
// jsjson.Num, so they are written the way JSON.stringify writes them (70.0 is 70).
func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			o := &jsjson.Object[any]{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				o.Set(key.(string), v) //nolint:forcetypeassert // object keys are always strings
			}
			_, err := dec.Token() // the closing brace
			return o, err
		}
		arr := []any{}
		for dec.More() {
			v, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token() // the closing bracket
		return arr, err
	case json.Number:
		f, err := strconv.ParseFloat(t.String(), bitSize64)
		return jsjson.Num(f), err
	default: // string, bool, nil
		return tok, nil
	}
}

// convertLayout is the old layout() plus NextResponse.json: raw site-layout.geojson in, the JSON the route sends out.
// A LinearRing (not standard GeoJSON) becomes a LineString for MapLibre, like sync-assets did. Everything else is kept,
// key order included. The file is zod-checked as a FeatureCollection first (type literal, features array).
func convertLayout(raw []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	fc, ok := v.(*jsjson.Object[any])
	if !ok {
		return nil, errNotCollection
	}
	if t, _ := fc.Get(typeKey); t != collectionType {
		return nil, errNotCollection
	}
	features, ok := mustGet(fc, featuresKey).([]any)
	if !ok {
		return nil, errNotCollection
	}
	for _, f := range features {
		if g := geometryOf(f); g != nil {
			if t, _ := g.Get(typeKey); t == ringType {
				g.Set(typeKey, lineType) // the key keeps its place, like `{ ...geometry, type: 'LineString' }`
			}
		}
	}
	out, err := jsjson.Marshal(fc)
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return out, nil
}

func mustGet(o *jsjson.Object[any], key string) any {
	v, _ := o.Get(key)
	return v
}

// geometryOf is `f.geometry` when f is an object with an object geometry, else nil (`f.geometry?.type` is then not
// LinearRing).
func geometryOf(f any) *jsjson.Object[any] {
	o, ok := f.(*jsjson.Object[any])
	if !ok {
		return nil
	}
	g, _ := mustGet(o, geometryKey).(*jsjson.Object[any])
	return g
}
