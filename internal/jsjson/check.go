package jsjson

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// objectType is implemented by every Object[V]; CheckType uses it to reach V.
type objectType interface{ valueType() reflect.Type }

func (Object[V]) valueType() reflect.Type { return reflect.TypeFor[V]() }

var (
	numType     = reflect.TypeFor[Num]()
	timeType    = reflect.TypeFor[Time]()
	goTimeType  = reflect.TypeFor[time.Time]()
	objectIface = reflect.TypeFor[objectType]()
)

// CheckType fails t when typ, or any type it contains, would not encode like JSON.stringify:
// float32/float64 (use Num), time.Time (use Time or *Time), maps (use Object), []byte, and
// `omitempty` on a non-pointer field. Interface fields (any) cannot be checked statically:
// check the concrete payload types instead. Call it in a test for every published type.
func CheckType(t testing.TB, typ reflect.Type) {
	t.Helper()
	c := checker{t: t, seen: map[reflect.Type]bool{}}
	c.walk(typ, typ.String())
}

type checker struct {
	t    testing.TB
	seen map[reflect.Type]bool
}

func (c *checker) walk(typ reflect.Type, path string) {
	c.t.Helper()
	if c.seen[typ] {
		return
	}
	c.seen[typ] = true
	switch {
	case typ.Kind() == reflect.Pointer: // before Implements: *Object has the method too, but a nil one
		c.walk(typ.Elem(), path)
		return
	case typ == numType || typ == timeType:
		return
	case typ == goTimeType:
		c.t.Errorf("%s: time.Time, use jsjson.Time (or *jsjson.Time when nullable)", path)
		return
	case typ.Implements(objectIface):
		c.walk(reflect.Zero(typ).Interface().(objectType).valueType(), path+"[value]")
		return
	}
	switch typ.Kind() {
	case reflect.Float32, reflect.Float64:
		c.t.Errorf("%s: %s, use jsjson.Num (-0, NaN and Infinity differ from JS)", path, typ)
	case reflect.Map:
		c.t.Errorf("%s: map, use jsjson.Object (JS key order)", path)
	case reflect.Slice, reflect.Array:
		if typ.Elem().Kind() == reflect.Uint8 {
			c.t.Errorf("%s: %s encodes as base64, JS has no such type", path, typ)
			return
		}
		c.walk(typ.Elem(), path+"[]")
	case reflect.Struct:
		for i := range typ.NumField() {
			c.field(typ.Field(i), path)
		}
	default: // bool, ints, string, interface
	}
}

func (c *checker) field(f reflect.StructField, path string) {
	c.t.Helper()
	tag := f.Tag.Get("json")
	if !f.IsExported() || tag == "-" {
		return
	}
	p := path + "." + f.Name
	_, opts, _ := strings.Cut(tag, ",")
	if f.Type.Kind() != reflect.Pointer && hasOpt(opts, "omitempty") {
		c.t.Errorf("%s: omitempty on a non-pointer drops zero values JS keeps, use a pointer", p)
	}
	c.walk(f.Type, p)
}

func hasOpt(opts, name string) bool {
	for o := range strings.SplitSeq(opts, ",") {
		if o == name {
			return true
		}
	}
	return false
}
